<!--
SPDX-License-Identifier: Apache-2.0
-->
# E2E Integration Test

End-to-end integration test for the Chaguar transaction pipeline. Exercises the full lifecycle:

```
Loadgen → Arma Routers (BFT broadcast)
    → Arma Batchers (4 parties, 1 shard)
    → Arma Consenters (4 parties, SmartBFT)
    → Arma Assemblers → Committer Sidecar (BFT block delivery)
    → Coordinator → Verifier → Validator-Committer (DB commit)
```

## Prerequisites

- Docker (with compose plugin)
- `cryptogen`, `configtxgen`, and `fxconfig` built from this repo (`make tools` from the repo root)
- Go 1.27.3+, `curl`, and `nc` (netcat) on the host
- Docker images built by `build-e2e.sh`: `orderer-test-node`, `committer-test-node`, `loadgen`, `chaguar-block-explorer`

## Quick Start

```bash
cd integration/test

# Build all component images (orderer, committer, loadgen, explorer) and tools
./build-e2e.sh

# Run the test
./run-e2e.sh
```

## Scripts

### `build-e2e.sh`

Builds all Docker images needed by `run-e2e.sh`: orderer (`orderer-test-node`), committer (`committer-test-node`), loadgen (`loadgen`), and explorer (`chaguar-block-explorer`). Builds host tools (`cryptogen`, `configtxgen`, `fxconfig`) from Chaguar `v1.0.5` by default; use `--chaguar-ref` to build them from another revision.

Image build strategy per component:

1. **Local build** — clones the component repo at the specified ref (or copies from a local path) and builds locally.
2. **Versioned names** — builds Chaguar images under `ghcr.io/chaguar` with refs from `refs.conf` as image tags, dropping the leading `v` from release tags. Git checkout refs keep the `v`.

Refs, registry, and image names default to values in `refs.conf`; refs and repository URLs can be overridden via CLI flags.

The test generates ML-DSA-65 keys for signing and mTLS, including CA, orderer, peer, and user identities. Both PostgreSQL servers use ML-DSA-65 certificates. Database clients verify the CA and hostname (`verify-full`) and still authenticate with passwords; plaintext TCP is rejected. Explorer uses SCRAM-SHA-256 without channel binding because its pgx version cannot hash ML-DSA certificates for SCRAM-SHA-256-PLUS. TLS still verifies the server certificate and hostname. If overriding the tools ref, use a revision that can generate ML-DSA-65 certificates for all of these identities.

```bash
# Build using refs.conf defaults
./build-e2e.sh

# Build committer from a specific tag
./build-e2e.sh --committer-ref=v1.2.3

# Build orderer from a specific commit hash
./build-e2e.sh --orderer-ref=abc123

# Build explorer from a specific tag
./build-e2e.sh --explorer-ref=v0.2.0

# Build both committer and orderer from refs
./build-e2e.sh --orderer-ref=main --committer-ref=my-feature-branch

# Use a custom repo URL for committer (e.g., a fork)
./build-e2e.sh --committer-repo=https://github.com/myorg/committer.git --committer-ref=my-branch

# Use a custom repo URL for explorer (e.g., a fork)
./build-e2e.sh --explorer-repo=https://github.com/myorg/block-explorer.git --explorer-ref=my-branch

# Build explorer from a local working copy
./build-e2e.sh --explorer-local-path=../block-explorer --explorer-ref=dev

# Then run the test
./run-e2e.sh
```

**Options:**

| Flag | Description |
|---|---|
| `--chaguar-ref=REF` | Tag, branch, or commit for Chaguar tools |
| `--committer-ref=REF` | Tag, branch, or commit for Chaguar/committer |
| `--orderer-ref=REF` | Tag, branch, or commit for Chaguar/orderer |
| `--explorer-ref=REF` | Tag, branch, or commit for Chaguar/block-explorer |
| `--chaguar-repo=URL` | Override default chaguar GitHub repo URL |
| `--committer-repo=URL` | Override default committer GitHub repo URL |
| `--orderer-repo=URL` | Override default orderer GitHub repo URL |
| `--explorer-repo=URL` | Override default explorer GitHub repo URL |
| `--chaguar-local-path=PATH` | Build Chaguar tools from local working copy |
| `--committer-local-path=PATH` | Build committer/loadgen from local working copy |
| `--orderer-local-path=PATH` | Build orderer from local working copy |
| `--explorer-local-path=PATH` | Build explorer from local working copy |

On completion, the script prints the resolved image tags used by `run-e2e.sh`. In GitHub Actions, the resolved image names are also written to `GITHUB_OUTPUT`.

### `run-e2e.sh`

Runs the full E2E test. Generates all artifacts on the host, starts containers, runs the loadgen, and verifies that >= 10002 transactions were committed.

```bash
# Use refs and image names from refs.conf (monitoring and explorer enabled by default)
./run-e2e.sh

# Disable monitoring stack
ENABLE_MONITORING=false ./run-e2e.sh

# Disable block explorer
ENABLE_EXPLORER=false ./run-e2e.sh

# Skip the cleanup prompt (e.g., for CI)
SKIP_CLEANUP_PROMPT=1 ./run-e2e.sh
```

**Image/tool resolution:**

| Variable | Default | Description |
|---|---|---|
| `ORDERER_IMAGE` | `${IMAGE_REGISTRY}/${ORDERER_IMAGE_NAME}:${ORDERER_REF#v}` | Resolved from `refs.conf` |
| `COMMITTER_IMAGE` | `${IMAGE_REGISTRY}/${COMMITTER_IMAGE_NAME}:${COMMITTER_REF#v}` | Resolved from `refs.conf` |
| `LOADGEN_IMAGE` | `${IMAGE_REGISTRY}/${LOADGEN_IMAGE_NAME}:${COMMITTER_REF#v}` | Versioned with `COMMITTER_REF` |
| `CHAGUAR_BIN` | `integration/test/.build/chaguar/bin` | Built by `build-e2e.sh` |
| `EXPLORER_IMAGE` | `localhost/chaguar-block-explorer:${EXPLORER_REF}` | Built locally by `build-e2e.sh` |

**Steps performed:**

1. Generate crypto material (`cryptogen`)
2. Generate Arma shared config protobuf (`armageddon`, runs inside orderer image)
3. Generate orderer local configs from templates
4. Generate channel genesis block (`configtxgen`)
5. Start Arma orderer and committer containers
6. Start Prometheus + Grafana monitoring stack (skipped when `ENABLE_MONITORING=false`)
7. Start block explorer + postgres (skipped when `ENABLE_EXPLORER=false`)
8. Wait for health (router port 6022, batcher port 6024, sidecar port 4001, explorer port 8080)
9. Create namespace using `fxconfig` with multi-org endorsement (both peer-org-0 and peer-org-1 sign)
10. Run loadgen (submits ~10,000 TXs); poll completion for up to 300 seconds, printing progress every 10 seconds
11. Verify >= 10002 committed transactions via VC Prometheus metrics
12. Verify block explorer — wait for `/healthz`, then confirm block 0 and >= 10001 post-genesis transactions (skipped when `ENABLE_EXPLORER=false`)
13. Prompt user before cleanup (so they can view Grafana dashboards and block explorer)

### `run-e2e_test.sh`

Checks loadgen completion handling without Docker: already-exited containers, running-to-exited transitions, timeout, dead containers, inspect failures, and accepted/unexpected exit codes.

```bash
bash integration/test/run-e2e_test.sh  # from repository root
```

### `clean.sh`

Removes all containers, volumes, networks, and generated artifacts. Resolves symlinks (e.g., `/tmp` → `/private/tmp` on macOS) to ensure the actual directories are cleaned. Safe to run multiple times.

```bash
./clean.sh
```

### `refs.conf`

Centralized configuration file for default component refs and Docker image names. Sourced by `build-e2e.sh` and the GitHub Actions workflow. All values can be overridden via CLI arguments or environment variables.

## Running `.github/workflows/e2e.yml` manually

You can run the GitHub Actions workflow from github.com or with the GitHub CLI.

### From github.com

1. Open: `https://github.com/Chaguar/chaguar/actions/workflows/e2e.yml`
2. Click **Run workflow**.
3. Select the branch that contains your workflow/code changes.
4. Enter `chaguar-ref`, `orderer-ref`, `committer-ref`, and `explorer-ref` (or leave empty for refs.conf defaults).
5. Click **Run workflow**.

### Workflow inputs

| Input | Meaning |
|---|---|
| `chaguar-ref` | Ref for `chaguar` tools (cryptogen, configtxgen, fxconfig). `""` = `refs.conf` default |
| `orderer-ref` | Ref for `Chaguar/orderer` (`""` = refs.conf default; any ref is built from source) |
| `committer-ref` | Ref for `Chaguar/committer` (`""` = refs.conf default; any ref is built from source) |
| `explorer-ref` | Ref for `Chaguar/block-explorer` (`""` = refs.conf default; any ref is built from source) |

Notes:

- The workflow delegates all image builds and tools build to `integration/test/build-e2e.sh`.
- `build-e2e.sh` writes resolved image names to `GITHUB_OUTPUT` for downstream workflow steps.
- The loadgen image tag matches the committer-ref (explicit or from refs.conf), with the leading `v` removed.
- The Chaguar tools (cryptogen, configtxgen, fxconfig) are built at the specified `chaguar-ref` and placed in `integration/test/.build/chaguar/bin`.

### GitHub CLI examples

```bash
# 1) Default (refs.conf defaults for all components)
gh workflow run e2e.yml

# 2) Build all components from commit hashes
gh workflow run e2e.yml \
  -f chaguar-ref=abc123 \
  -f orderer-ref=f1dfdd7b4e3c5d9ff6c1843da0bf78155262d4f2 \
  -f committer-ref=d35655cc \
  -f explorer-ref=e7a91f2c

# 3) Build all components from release tags
gh workflow run e2e.yml \
  -f chaguar-ref=v1.0.0 \
  -f orderer-ref=v1.2.3 \
  -f committer-ref=v1.2.3 \
  -f explorer-ref=v0.1.0

# 4) Build all components from branch names
gh workflow run e2e.yml \
  -f chaguar-ref=main \
  -f orderer-ref=main \
  -f committer-ref=feature/e2e-fix \
  -f explorer-ref=main

# 5) Mixed: tools from tag, orderer from commit, committer from tag, explorer from branch
gh workflow run e2e.yml \
  -f chaguar-ref=v1.0.0 \
  -f orderer-ref=f1dfdd7b4e3c5d9ff6c1843da0bf78155262d4f2 \
  -f committer-ref=v1.2.3 \
  -f explorer-ref=fix/ingest-bug

# 6) Test with specific Chaguar tools version only
gh workflow run e2e.yml \
  -f chaguar-ref=v1.1.0
```

To inspect runs:

```bash
gh run list --workflow e2e.yml
gh run watch
```

## Monitoring (Prometheus + Grafana)

The E2E test deploys a monitoring stack by default with Prometheus and Grafana containers. Prometheus scrapes metrics from all Chaguar services, and Grafana serves pre-provisioned dashboards.

**Access points (after services are running):**

| Service | URL | Credentials |
|---|---|---|
| Grafana | http://localhost:3000 | admin / admin |
| Prometheus | http://localhost:9090 | — |

**Dashboards:**

- **Committer** — Covers all 152 documented metrics for services deployed by this E2E: loadgen key generation/reuse and target rate, relay/notifier queues, checkpoint feedback, dependency-graph queues/throughput/latencies, gRPC activity/message sizes, MVCC conflicts, and status-separated DB latencies. Snapshot hasher metrics are omitted because this E2E does not deploy that service.
- **Orderer** — Covers all 49 metrics in the pinned orderer monitoring reference: router arrival/forwarding/rejection/throttling and stream/connectivity state, batcher queues/roles/latencies, consensus transaction and byte counts, assembler cache/collation/storage metrics, and Deliver API activity.

Both dashboards use the provisioned Prometheus datasource and its 5-second scrape interval. Rate queries use `$__rate_interval`; latency units distinguish seconds from milliseconds, and gRPC/DB outcome labels remain visible. The E2E loadgen samples 1% of transactions into fixed latency buckets so the valid-transaction p99 panel receives observations without tracking every transaction. Panels for operations not exercised by the workload (for example checkpoints, errors, or completed long-lived streams) can legitimately have no samples.

Validate dashboard contracts after building the E2E components:

```bash
python3 integration/test/grafana/dashboard_test.py

# Optionally validate against the sibling committer reference instead:
COMMITTER_METRICS_DOC=../fabric-x-committer/docs/metrics_reference.md \
  python3 integration/test/grafana/dashboard_test.py
```

**Metrics scrape targets:**

| Target | Port | Protocol |
|---|---|---|
| Committer Sidecar | 2114 | mTLS |
| Committer Verifier | 2115 | mTLS |
| Committer VC | 2116 | mTLS |
| Committer Query | 2117 | mTLS |
| Committer Coordinator | 2119 | mTLS |
| Loadgen | 2118 | mTLS |
| Arma Router (per party) | 8022 / 8122 / 8222 / 8322 | HTTP |
| Arma Assembler (per party) | 8023 / 8123 / 8223 / 8323 | HTTP |
| Arma Batcher (per party) | 8024 / 8124 / 8224 / 8324 | HTTP |
| Arma Consenter (per party) | 8025 / 8125 / 8225 / 8325 | HTTP |

**Environment variables:**

| Variable | Default | Description |
|---|---|---|
| `ENABLE_MONITORING` | `true` | Set to `false` to skip Prometheus + Grafana deployment |
| `ENABLE_EXPLORER` | `true` | Set to `false` to skip block explorer + postgres deployment |
| `SKIP_CLEANUP_PROMPT` | _(unset)_ | Set to `1` to skip the post-test cleanup prompt (e.g., CI) |

**On test success**, the script pauses before cleanup and prints the Grafana/Prometheus/Explorer URLs so you can explore the dashboards and block data. Press ENTER to proceed with cleanup, or Ctrl+C to leave everything running.

## Directory Structure

```
integration/test/
├── run-e2e.sh                  # Main test script
├── build-e2e.sh                # Image build helper
├── clean.sh                    # Cleanup script
├── clean-docker.sh             # Docker-only cleanup (containers + network)
├── refs.conf                   # Default refs and image names
├── docker-compose.yaml         # Container orchestration (arma + committer + loadgen + monitoring)
├── fxconfig-peer-org-0.yaml    # fxconfig config for peer-org-0 (namespace endorsement)
├── fxconfig-peer-org-1.yaml    # fxconfig config for peer-org-1 (namespace endorsement)
├── loadgen.yaml                # Load generator configuration
├── .gitignore                  # Ignores generated directories
├── networkconfig/              # Channel and network definitions
│   ├── configtx.yaml           #   Channel config (orgs, policies, capabilities, consenter mapping)
│   ├── arma_config.yaml        #   Arma topology (parties, roles, endpoints, certs)
│   └── crypto-config.yaml      #   Cryptogen input (org structure, node types)
├── ordererconfig/              # Orderer local config templates
│   ├── base.yaml.tpl           #   Shared config (TLS, MSP, bootstrap, storage)
│   ├── role_router.yaml        #   Router-specific settings
│   ├── role_assembler.yaml     #   Assembler-specific settings
│   ├── role_batcher.yaml       #   Batcher-specific settings
│   └── role_consenter.yaml     #   Consenter-specific settings
├── committerconfig/            # Committer service configs (mounted as-is)
│   ├── sidecar.yaml            #   Block delivery from Arma, BFT verification
│   ├── coordinator.yaml        #   Validation pipeline orchestration
│   ├── verifier.yaml           #   Transaction signature verification
│   ├── vc.yaml                 #   Read-set validation + DB commit
│   └── query.yaml              #   Read-only state access
├── explorerconfig/             # Explorer config files (mounted into explorer container)
│   └── explorer.yaml           #   DB + sidecar + REST server config
├── prometheus/                 # Prometheus configuration
│   └── prometheus.yml          #   Scrape targets for all Chaguar services
└── grafana/                    # Grafana dashboards and provisioning
    ├── committer.json          #   Committer pipeline dashboard
    ├── orderer.json            #   Arma orderer dashboard
    └── provisioning/           #   Auto-provisioning configs
        ├── datasources/        #     Prometheus datasource (UID: PBFA97CFB590B2093)
        │   └── prometheus.yml
        └── dashboards/         #     Dashboard file provider
            └── dashboard.yml
```

### Generated at runtime (git-ignored)

```
/tmp/chaguar-test/
├── artifacts/                  # Crypto material, configs, genesis block
│   ├── ordererOrganizations/   # 4 orderer org certs/keys
│   ├── peerOrganizations/      # 2 peer org certs/keys
│   ├── config/                 # Generated orderer local configs (party1-4)
│   ├── bootstrap/              # Arma shared config protobuf
│   ├── fxconfig-tx/            # fxconfig transaction files (endorsement pipeline)
│   └── config-block.pb.bin     # Channel genesis block
└── arma-storage/               # Orderer ledger data (party1-4 x 4 roles)
```

## Network Topology

The test runs a 4-party Arma orderer with 1 shard. All 16 orderer processes (4 parties x 4 roles) run in a single container.

**Port scheme** (per party, offset = (partyID - 1) * 100):

| Role | Party 1 | Party 2 | Party 3 | Party 4 | Purpose |
|---|---|---|---|---|---|
| Router | 6022 | 6122 | 6222 | 6322 | Client broadcast (loadgen → orderer) |
| Assembler | 6023 | 6123 | 6223 | 6323 | Block delivery (orderer → sidecar) |
| Batcher | 6024 | 6124 | 6224 | 6324 | Internal: TX batching |
| Consenter | 6025 | 6125 | 6225 | 6325 | Internal: SmartBFT consensus |

**Orderer Operations ports** (Prometheus metrics, per party per role):

| Role | Party 1 | Party 2 | Party 3 | Party 4 |
|---|---|---|---|---|
| Router | 8022 | 8122 | 8222 | 8322 |
| Assembler | 8023 | 8123 | 8223 | 8323 |
| Batcher | 8024 | 8124 | 8224 | 8324 |
| Consenter | 8025 | 8125 | 8225 | 8325 |

**Committer ports:**

| Port | Service | Purpose |
|---|---|---|
| 4001 | Sidecar | Block delivery to loadgen |
| 7001 | Coordinator | gRPC API |
| 2114 | Sidecar | Prometheus metrics |
| 2115 | Verifier | Prometheus metrics |
| 2116 | VC | Prometheus metrics (used for verification) |
| 2117 | Query | Prometheus metrics |
| 2119 | Coordinator | Prometheus metrics |

**Loadgen port:**

| Port | Service | Purpose |
|---|---|---|
| 2118 | Loadgen | Prometheus metrics |

**Monitoring ports:**

| Port | Service | Purpose |
|---|---|---|
| 3000 | Grafana | Dashboard UI |
| 9090 | Prometheus | Metrics query UI |

**Block explorer ports:**

| Port | Service | Purpose |
|---|---|---|
| 8080 | Explorer | REST API + `/healthz` + Swagger UI (`/docs`) |
| 5432 | Postgres | Explorer backing store (internal, not exposed to host) |
