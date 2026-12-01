#!/usr/bin/env python3
# Copyright IBM Corp. All Rights Reserved.
# SPDX-License-Identifier: Apache-2.0
"""Check dashboard queries against the metric contracts used by the E2E images."""

import json
import os
import re
import unittest
from pathlib import Path

ROOT = Path(__file__).resolve().parents[3]
DASHBOARDS = ROOT / "integration/test/grafana"
BUILD = ROOT / "integration/test/.build"
COMMITTER_DOC = Path(os.environ.get(
    "COMMITTER_METRICS_DOC", str(BUILD / "committer/docs/metrics_reference.md")
))
ORDERER_DOC = BUILD / "orderer/docs/monitoring/metrics.md"
METRIC = re.compile(
    r"\b(?:sidecar|coordinator|verifier_server|vcservice|queryservice|loadgen|"
    r"snapshothasher|router|batcher|batch_ledger|assembler|consensus|deliver|arma)_[a-zA-Z0-9_]+"
)
SCRAPE_LABELS = {"job", "instance", "role"}


def committer_contract():
    metrics = {}
    for line in COMMITTER_DOC.read_text().splitlines():
        cells = [v.strip() for v in line.split("|")[1:-1]]
        if len(cells) >= 4 and cells[1] in {"counter", "gauge", "histogram"}:
            metrics[cells[0]] = (cells[1], set(cells[2].split()))
    if not metrics:
        raise ValueError(f"No metric contracts in {COMMITTER_DOC}")
    return metrics


def orderer_contract():
    documented = set()
    namespace = ""
    for line in ORDERER_DOC.read_text().splitlines():
        match = re.search(r'\*\*(Namespace|Name):?\*\*:?\s*"([^"\n]+)"', line)
        if match:
            if match[1] == "Namespace":
                namespace = match[2]
            else:
                documented.add((namespace + "_" if namespace else "") + match[2])
    metrics = {}
    for path in (BUILD / "orderer").rglob("*metrics.go"):
        if "vendor" in path.parts:
            continue
        for kind, body in re.findall(
            r"metrics\.(Counter|Gauge|Histogram)Opts\s*\{(.*?)\n\s*\}",
            path.read_text(), re.S,
        ):
            fields = dict(re.findall(r'(Namespace|Subsystem|Name):\s*"([^"\n]+)"', body))
            if "Name" not in fields:
                continue
            name = "_".join(fields[k] for k in ("Namespace", "Subsystem", "Name") if fields.get(k))
            labels_match = re.search(r"LabelNames:\s*\[\]string\{([^}]+)\}", body)
            labels = set(re.findall(r'"([^"\n]+)"', labels_match[1])) if labels_match else set()
            if name in documented:
                metrics[name] = (kind.lower(), labels)
    if documented - metrics.keys():
        raise ValueError(f"Missing source contracts: {sorted(documented - metrics.keys())}")
    return metrics


def metric_base(name, metrics):
    if name in metrics:
        return name
    base = re.sub(r"_(bucket|sum|count)$", "", name)
    if base in metrics and metrics[base][0] == "histogram":
        return base
    return None


class DashboardContracts(unittest.TestCase):
    def check_queries(self, dashboard, metrics):
        used = set()
        for panel in dashboard["panels"]:
            for target in panel.get("targets", []):
                expr = target["expr"]
                names = set(METRIC.findall(expr))
                self.assertTrue(names, (panel["title"], expr))
                labels = []
                for name in names:
                    base = metric_base(name, metrics)
                    self.assertIsNotNone(base, f"{panel['title']}: unknown metric {name}")
                    used.add(base)
                    labels.append(metrics[base][1] | SCRAPE_LABELS)
                    for selector in re.findall(re.escape(name) + r"\{([^}]+)\}", expr):
                        for label in re.findall(r"(\w+)\s*(?:=~|!~|!=|=)", selector):
                            self.assertIn(label, labels[-1], f"{name}: unknown label {label}")
                for label in re.findall(r"\{\{(\w+)\}\}", target.get("legendFormat", "")):
                    self.assertIn(label, set.intersection(*labels), f"{panel['title']}: invalid legend {label}")
                for name in re.findall(r"(?:rate|increase)\((\w+)", expr):
                    base = metric_base(name, metrics)
                    if base:
                        self.assertNotEqual(metrics[base][0], "gauge", f"rate applied to gauge {name}")
                self.assertFalse(re.search(r"\[(?!\$__rate_interval\])[^]]+\]", expr), expr)
        return used

    def test_committer_metrics_and_coverage(self):
        metrics = committer_contract()
        dashboard = json.loads((DASHBOARDS / "committer.json").read_text())
        used = self.check_queries(dashboard, metrics)
        # These conflict-set gauges are documented but not exported by the coordinator.
        undeployed = {
            "coordinator_global_dependency_graph_active_conflict_sets",
            "coordinator_global_dependency_graph_oldest_active_conflict_set_age_seconds",
        }
        deployed = {name for name in metrics if not name.startswith("snapshothasher_")} - undeployed
        self.assertFalse(deployed - used, f"Unrepresented metrics: {sorted(deployed - used)}")

    def test_orderer_metrics_and_coverage(self):
        metrics = orderer_contract()
        dashboard = json.loads((DASHBOARDS / "orderer.json").read_text())
        used = self.check_queries(dashboard, metrics)
        self.assertFalse(metrics.keys() - used, f"Unrepresented metrics: {sorted(metrics.keys() - used)}")

    def test_histogram_status_legends(self):
        metrics = committer_contract()
        dashboard = json.loads((DASHBOARDS / "committer.json").read_text())
        for panel in dashboard["panels"]:
            for target in panel.get("targets", []):
                for name in METRIC.findall(target["expr"]):
                    base = metric_base(name, metrics)
                    if metrics[base][0] == "histogram" and "status" in metrics[base][1]:
                        self.assertIn("{{status}}", target["legendFormat"], panel["title"])

    def test_layout_and_target_ids(self):
        for name in ("committer", "orderer"):
            panels = json.loads((DASHBOARDS / f"{name}.json").read_text())["panels"]
            for index, panel in enumerate(panels):
                refs = [t["refId"] for t in panel.get("targets", [])]
                self.assertEqual(len(refs), len(set(refs)), panel["title"])
                a = panel["gridPos"]
                self.assertGreater(a["w"], 0)
                self.assertLessEqual(a["x"] + a["w"], 24)
                for other in panels[index + 1:]:
                    b = other["gridPos"]
                    overlap = (a["x"] < b["x"] + b["w"] and b["x"] < a["x"] + a["w"]
                               and a["y"] < b["y"] + b["h"] and b["y"] < a["y"] + a["h"])
                    self.assertFalse(overlap, (panel["title"], other["title"]))

    def test_provisioning_and_panels(self):
        datasource = (DASHBOARDS / "provisioning/datasources/prometheus.yml").read_text()
        uid = re.search(r"^\s+uid:\s*(\S+)", datasource, re.M)[1]
        self.assertRegex(datasource, r"timeInterval:\s*[\"']?5s")
        uids = []
        for name in ("committer", "orderer"):
            dashboard = json.loads((DASHBOARDS / f"{name}.json").read_text())
            self.assertTrue(dashboard.get("uid"))
            uids.append(dashboard["uid"])
            ids = [p["id"] for p in dashboard["panels"]]
            self.assertEqual(len(ids), len(set(ids)))
            for panel in dashboard["panels"]:
                if panel.get("targets"):
                    self.assertEqual(panel["datasource"]["uid"], uid)
                    self.assertTrue(panel["fieldConfig"]["defaults"].get("unit"), panel["title"])
                    for target in panel["targets"]:
                        if "datasource" in target:
                            self.assertEqual(target["datasource"]["uid"], uid)
        self.assertEqual(len(uids), len(set(uids)))


if __name__ == "__main__":
    unittest.main()
