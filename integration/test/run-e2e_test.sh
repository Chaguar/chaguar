#!/bin/bash
#
# Copyright IBM Corp. All Rights Reserved.
#
# SPDX-License-Identifier: Apache-2.0
#
# Regression checks for loadgen completion and Explorer verification without containers.
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"
TEST_DIR="$(mktemp -d)"
trap 'rm -rf "${TEST_DIR}"' EXIT

# Load only the function under test; sourcing run-e2e.sh starts the real network.
eval "$(awk '/^step_8_run_loadgen\(\) \{/ {copy=1} copy {print} copy && /^}/ {exit}' "${SCRIPT_DIR}/run-e2e.sh")"

# These globals are consumed by the dynamically loaded function.
# shellcheck disable=SC2034
COMPOSE_FILES=("-f" "test-compose.yaml")
# shellcheck disable=SC2034
LOADGEN_TIMEOUT=2

sleep() { :; }
docker() {
  echo "$*" >>"${TEST_DIR}/commands"
  case "$1" in
  inspect)
    if [ "${CASE_STATES}" = "inspect-error" ]; then
      return 1
    fi
    if [ "$3" = '{{.State.ExitCode}}' ]; then
      echo "${CASE_EXIT}"
    else
      local n
      n=$(<"${TEST_DIR}/counter")
      local states
      read -r -a states <<<"${CASE_STATES}"
      if [ "${n}" -ge "${#states[@]}" ]; then
        n=$((${#states[@]} - 1))
      fi
      echo "${states[$n]}"
      echo "$((n + 1))" >"${TEST_DIR}/counter"
    fi
    ;;
  compose | logs) ;;
  wait)
    echo "FAIL: docker wait must not be used" >&2
    return 99
    ;;
  *) return 99 ;;
  esac
}

run_case() {
  local name="$1" expected="$4" status
  CASE_STATES="$2"
  CASE_EXIT="$3"
  echo 0 >"${TEST_DIR}/counter"
  : >"${TEST_DIR}/commands"
  set +e
  (set -e; step_8_run_loadgen) >"${TEST_DIR}/${name}.log" 2>&1
  status=$?
  set -e
  if grep -q '^wait ' "${TEST_DIR}/commands"; then
    echo "FAIL: ${name}: used docker wait" >&2
    exit 1
  fi
  if [ "${status}" != "${expected}" ]; then
    echo "FAIL: ${name}: expected exit ${expected}, got ${status}" >&2
    printf '%s\n' "$(<"${TEST_DIR}/${name}.log")" >&2
    exit 1
  fi
  echo "PASS: ${name}"
}

run_case already-exited "exited" 0 0
run_case running-then-exited "running exited" 0 0
run_case accepted-exit-one "exited" 1 0
run_case unexpected-exit "exited" 2 1
run_case timeout "running" 0 1
run_case dead-container "dead" 0 1
run_case inspect-failure "inspect-error" 0 1

# shellcheck disable=SC2034
HEALTH_TIMEOUT=1
# shellcheck disable=SC2034
ENABLE_EXPLORER=true
for fn in wait_for_explorer_health step_10_verify_explorer; do
  eval "$(awk -v fn="${fn}" 'index($0, fn "() {") == 1 {copy=1} copy {print} copy && /^}/ {exit}' "${SCRIPT_DIR}/run-e2e.sh")"
done

curl() {
  case "$2" in
    */healthz) ;;
    */blocks?*) printf '%s\n' "${EXPLORER_BLOCKS}" ;;
    *) return 99 ;;
  esac
}

run_explorer_case() {
  local name="$1" expected="$3" status
  EXPLORER_BLOCKS="$2"
  set +e
  (set -e; step_10_verify_explorer) >"${TEST_DIR}/${name}.log" 2>&1
  status=$?
  set -e
  if [ "${status}" != "${expected}" ]; then
    echo "FAIL: ${name}: expected exit ${expected}, got ${status}" >&2
    printf '%s\n' "$(<"${TEST_DIR}/${name}.log")" >&2
    exit 1
  fi
  echo "PASS: ${name}"
}

run_explorer_case explorer-genesis-not-counted '{"blocks":[{"block_num":0,"tx_count":0},{"block_num":1,"tx_count":10001}]}' 0
run_explorer_case explorer-missing-genesis '{"blocks":[{"block_num":1,"tx_count":10002}]}' 1
run_explorer_case explorer-insufficient-post-genesis '{"blocks":[{"block_num":0,"tx_count":2},{"block_num":1,"tx_count":10000}]}' 1
