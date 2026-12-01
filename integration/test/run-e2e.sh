#!/bin/bash
#
# Copyright IBM Corp. All Rights Reserved.
#
# SPDX-License-Identifier: Apache-2.0
#
# =============================================================================
# E2E Integration Test: Arma Orderer + Committer Pipeline + Loadgen + Block Explorer
# =============================================================================
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"
LOGS_DUMPED=0

dump_failure_logs() {
  if [ "${LOGS_DUMPED}" -eq 1 ]; then
    return 0
  fi
  LOGS_DUMPED=1

  echo "=== FAILURE: dumping docker compose logs before cleanup ==="
  if [ -f "${SCRIPT_DIR}/docker-compose.yaml" ]; then
    docker compose -f "${SCRIPT_DIR}/docker-compose.yaml" logs --no-color arma committer loadgen explorer postgres || true
  fi
}

# Runs final cleanup for containers/artifacts on script exit.
# Bound to EXIT trap to handle both success and failure paths.
# On successful test completion, prompts user before cleanup so they can
# view Grafana dashboards. On failure, cleans up immediately.
cleanup() {
  local exit_code=$?
  if [ "${exit_code}" -eq 0 ] && [ "${SKIP_CLEANUP_PROMPT:-}" != "1" ]; then
    echo ""
    echo "============================================================"
    echo "  E2E test PASSED!"
    echo ""
    echo "  Grafana dashboard: http://localhost:3000  (admin/admin)"
    echo "  Prometheus:        http://localhost:9090"
    if [ "${ENABLE_EXPLORER:-true}" = "true" ]; then
      echo "  Block explorer:    http://localhost:8080"
    fi
    echo "============================================================"
    echo ""
    echo "Press ENTER to clean up containers and artifacts, or Ctrl+C to keep them running..."
    read -r
  fi
  "${SCRIPT_DIR}/clean.sh"
}
trap dump_failure_logs ERR
trap cleanup EXIT

# Polls 127.0.0.1 TCP port until reachable or timeout expires.
# Uses 127.0.0.1 (not localhost) to avoid IPv6 resolution on macOS + Podman
# where IPv6 port-forwarding can cause TLS handshake failures.
# Used for deterministic service readiness checks before progressing.
wait_for_port() {
  local port="$1" name="$2"
  echo "Waiting for ${name} (port ${port})..."
  local i
  for ((i = 1; i <= HEALTH_TIMEOUT; i++)); do
    nc -z 127.0.0.1 "${port}" 2>/dev/null && return 0
    sleep 1
  done
  return 1
}

# Polls a gRPC endpoint until an authenticated TLS 1.3 handshake succeeds.
# Use Go instead of host OpenSSL/curl, which may not support ML-DSA.
wait_for_mtls() {
  local port="$1" name="$2" cert="$3" key="$4" ca="$5"
  echo "Waiting for TLS readiness of ${name} (port ${port})..."
  local i output
  for ((i = 1; i <= HEALTH_TIMEOUT; i++)); do
    if output=$(go run "${SCRIPT_DIR}/mtls/main.go" "${ca}" "${cert}" "${key}" "127.0.0.1:${port}" 2>&1); then
      return 0
    fi
    sleep 1
  done
  echo "${output}" >&2
  return 1
}

# ---------------------------------------------------------------------------
# Configuration
# ---------------------------------------------------------------------------
export ARTIFACTS_DIR="/tmp/chaguar-test/artifacts"
export STORAGE_DIR="/tmp/chaguar-test/arma-storage"
DEFAULT_CHAGUAR_BIN="${SCRIPT_DIR}/.build/chaguar/bin"

REFS_CONF="${SCRIPT_DIR}/refs.conf"
if [ ! -f "${REFS_CONF}" ]; then
  echo "ERROR: refs.conf not found at ${REFS_CONF}"
  exit 1
fi
# shellcheck source=refs.conf
source "${REFS_CONF}"

export ORDERER_IMAGE="${ORDERER_IMAGE:-${IMAGE_REGISTRY}/${ORDERER_IMAGE_NAME}:${ORDERER_REF#v}}"
export COMMITTER_IMAGE="${COMMITTER_IMAGE:-${IMAGE_REGISTRY}/${COMMITTER_IMAGE_NAME}:${COMMITTER_REF#v}}"
export LOADGEN_IMAGE="${LOADGEN_IMAGE:-${IMAGE_REGISTRY}/${LOADGEN_IMAGE_NAME}:${COMMITTER_REF#v}}"
export EXPLORER_IMAGE="${EXPLORER_IMAGE:-localhost/${EXPLORER_IMAGE_NAME}:${EXPLORER_REF}}"
CHAGUAR_BIN="${CHAGUAR_BIN:-${DEFAULT_CHAGUAR_BIN}}"

COMPOSE_FILES=("-f" "${SCRIPT_DIR}/docker-compose.yaml" "-f" "${SCRIPT_DIR}/docker-compose.db-tls.yaml")
HEALTH_TIMEOUT="120"
LOADGEN_TIMEOUT="300"
ENABLE_MONITORING="${ENABLE_MONITORING:-true}"
ENABLE_EXPLORER="${ENABLE_EXPLORER:-true}"

# Validates required host binaries and generated Chaguar tools are present.
# Fails fast with clear errors to avoid partial E2E setup.
check_prereqs() {
  for bin in docker nc curl go; do
    command -v "${bin}" >/dev/null 2>&1 || {
      echo "ERROR: '${bin}' is required but not found in PATH"
      exit 1
    }
  done
  for bin in cryptogen configtxgen fxconfig; do
    [ -x "${CHAGUAR_BIN}/${bin}" ] || {
      echo "ERROR: '${CHAGUAR_BIN}/${bin}' not found. Build binaries under ./.build/chaguar/bin first."
      exit 1
    }
  done
}

# Prints resolved image references used by docker compose services.
# Helps debugging by making refs.conf resolution explicit in logs.
print_images() {
  echo "Using images:"
  echo "  orderer:   ${ORDERER_IMAGE}"
  echo "  committer: ${COMMITTER_IMAGE}"
  echo "  loadgen:   ${LOADGEN_IMAGE}"
  echo "  explorer:  ${EXPLORER_IMAGE} (enabled: ${ENABLE_EXPLORER})"
}

# Cleans stale docker resources and prepares runtime artifact/storage directories.
# Removes any leftover artifacts from a previous run before regenerating crypto
# to prevent cryptogen's extend-mode from mixing old and new certificates.
# Normalizes paths and applies macOS-friendly permissions for mounted storage.
step_0_prepare_dirs() {
  echo "=== Step 0: Clean previous run and prepare directories ==="

  "${SCRIPT_DIR}/clean-docker.sh"

  # Remove stale artifacts from previous runs. cryptogen's extend-mode skips
  # existing nodes, so leftover files can produce inconsistent TLS certificates.
  ARTIFACTS_DIR_RESOLVED="${ARTIFACTS_DIR}"
  if [ -d "${ARTIFACTS_DIR_RESOLVED}" ]; then
    ARTIFACTS_DIR_RESOLVED="$(cd "${ARTIFACTS_DIR_RESOLVED}" && pwd -P)"
  fi
  rm -rf "${ARTIFACTS_DIR_RESOLVED}" 2>/dev/null || true

  STORAGE_DIR_RESOLVED="${STORAGE_DIR}"
  if [ -d "${STORAGE_DIR_RESOLVED}" ]; then
    STORAGE_DIR_RESOLVED="$(cd "${STORAGE_DIR_RESOLVED}" && pwd -P)"
  fi
  rm -rf "${STORAGE_DIR_RESOLVED}" 2>/dev/null || true

  mkdir -p "${ARTIFACTS_DIR}"
  ARTIFACTS_DIR="$(cd "${ARTIFACTS_DIR}" && pwd -P)"
  export ARTIFACTS_DIR

  mkdir -p "${STORAGE_DIR}"
  STORAGE_DIR="$(cd "${STORAGE_DIR}" && pwd -P)"
  export STORAGE_DIR

  for i in 1 2 3 4; do
    for role in router assembler batcher consenter; do
      mkdir -p "${STORAGE_DIR}/party${i}/${role}"
      if [ "$(uname)" = "Darwin" ]; then
        chmod 777 "${STORAGE_DIR}/party${i}/${role}"
      fi
    done
  done
}

# Generates PKI material for orderer and peer organizations via cryptogen.
# Writes certificates/keys under the runtime artifacts directory.
step_1_generate_crypto() {
  echo "=== Step 1: Generate crypto material ==="
  "${CHAGUAR_BIN}/cryptogen" generate \
    --config="${SCRIPT_DIR}/networkconfig/crypto-config.yaml" \
    --output="${ARTIFACTS_DIR}"
}

# Renders Arma shared config YAML and compiles it into bootstrap protobuf.
# Executes armageddon inside orderer image with platform-specific user mapping.
step_2_generate_shared_config() {
  echo "=== Step 2: Generate Arma shared config proto ==="

  sed "s|ARTIFACTS_DIR|/artifacts|g" \
    "${SCRIPT_DIR}/networkconfig/arma_config.yaml" >"${ARTIFACTS_DIR}/shared_config.yaml"

  mkdir -p "${ARTIFACTS_DIR}/bootstrap"

  DOCKER_USER_ARGS=()
  if [ "$(uname)" = "Linux" ]; then
    DOCKER_USER_ARGS=("--user" "$(id -u):$(id -g)")
  fi

  docker run --rm --entrypoint armageddon \
    ${DOCKER_USER_ARGS[@]+"${DOCKER_USER_ARGS[@]}"} \
    -v "${ARTIFACTS_DIR}:/artifacts" \
    "${ORDERER_IMAGE}" \
    createSharedConfigProto \
    --sharedConfigYaml="/artifacts/shared_config.yaml" \
    --output="/artifacts/bootstrap"
}

# Builds per-party, per-role orderer local config files from templates.
# Substitutes ports, MSP metadata, paths, and client root CAs via sed.
step_3_generate_local_configs() {
  echo "=== Step 3: Generate local configs ==="

  CONTAINER_ARTIFACTS="/tmp/arma-all-in-one"
  PEER_CA_EXTRA=$(printf '\\\n      - %s\\\n      - %s' \
    "${CONTAINER_ARTIFACTS}/peerOrganizations/peer-org-0/msp/tlscacerts/tlsca.peer-org-0-cert.pem" \
    "${CONTAINER_ARTIFACTS}/peerOrganizations/peer-org-1/msp/tlscacerts/tlsca.peer-org-1-cert.pem")

  for i in 1 2 3 4; do
    PARTY_DIR="${ARTIFACTS_DIR}/config/party${i}"
    mkdir -p "${PARTY_DIR}"

    OFFSET=$(((i - 1) * 100))
    ORG_DOMAIN="orderer-org-${i}"
    PARTY="party${i}"

    for role_tpl in router assembler batcher consenter; do
      case ${role_tpl} in
      router) PORT=$((6022 + OFFSET)) ;;
      assembler) PORT=$((6023 + OFFSET)) ;;
      batcher) PORT=$((6024 + OFFSET)) ;;
      consenter) PORT=$((6025 + OFFSET)) ;;
      esac

      if [ "${role_tpl}" = "batcher" ]; then
        NODE_DIR="batcher1.${ORG_DOMAIN}"
      else
        NODE_DIR="${role_tpl}.${ORG_DOMAIN}"
      fi

      EXTRA_CAS=""
      if [ "${role_tpl}" = "router" ] || [ "${role_tpl}" = "assembler" ]; then
        EXTRA_CAS="${PEER_CA_EXTRA}"
      fi

      cat "${SCRIPT_DIR}/ordererconfig/base.yaml.tpl" \
        "${SCRIPT_DIR}/ordererconfig/role_${role_tpl}.yaml" |
        sed \
          -e "s|ARTIFACTS_DIR|${CONTAINER_ARTIFACTS}|g" \
          -e "s|PORT|${PORT}|g" \
          -e "s|ORG_DOMAIN|${ORG_DOMAIN}|g" \
          -e "s|ORG_MSP_ID|OrdererOrg${i}MSP|g" \
          -e "s|PARTY_ID|${i}|g" \
          -e "s|PARTY|${PARTY}|g" \
          -e "s|NODE_DIR|${NODE_DIR}|g" \
          -e "s|STORAGE_DIR|/storage/party${i}/${role_tpl}|g" \
          -e "s|CLIENT_ROOT_CAS_EXTRA|${EXTRA_CAS}|g" \
          >"${PARTY_DIR}/local_config_${NODE_DIR%%.*}.yaml"

      # Add Operations section for Prometheus metrics endpoint
      OPERATIONS_PORT=$((8000 + OFFSET))
      case ${role_tpl} in
      router) OPERATIONS_PORT=$((OPERATIONS_PORT + 22)) ;;
      assembler) OPERATIONS_PORT=$((OPERATIONS_PORT + 23)) ;;
      batcher) OPERATIONS_PORT=$((OPERATIONS_PORT + 24)) ;;
      consenter) OPERATIONS_PORT=$((OPERATIONS_PORT + 25)) ;;
      esac

      printf '\nOperations:\n  ListenAddress: 0.0.0.0\n  ListenPort: %d\n' "${OPERATIONS_PORT}" \
        >>"${PARTY_DIR}/local_config_${NODE_DIR%%.*}.yaml"
    done
  done
}

# Generates channel configtx input and creates genesis config block.
# Applies read/execute permissions so containers can consume artifacts.
step_4_generate_config_block() {
  echo "=== Step 4: Generate config block ==="

  CONFIGTX_DIR="${ARTIFACTS_DIR}/networkconfig"
  mkdir -p "${CONFIGTX_DIR}"

  sed "s|ARTIFACTS_DIR|${ARTIFACTS_DIR}|g" \
    "${SCRIPT_DIR}/networkconfig/configtx.yaml" >"${CONFIGTX_DIR}/configtx.yaml"

  "${CHAGUAR_BIN}/configtxgen" \
    -profile E2EProfile \
    -channelID mychannel \
    -configPath "${CONFIGTX_DIR}" \
    -outputBlock "${ARTIFACTS_DIR}/config-block.pb.bin"

  find "${ARTIFACTS_DIR}" -type d -exec chmod a+rx {} +
  find "${ARTIFACTS_DIR}" -type f -exec chmod a+r {} +
  chmod 0600 "${ARTIFACTS_DIR}/peerOrganizations/peer-org-0/peers/"{committer-db,explorer-db}.peer-org-0/tls/server.key
}

# Starts Arma and committer services in detached mode using compose.
# Applies Linux-specific read permission for loadgen config bind mount.
step_5_start_services() {
  echo "=== Step 5: Start arma and committer ==="

  if [ "$(uname)" = "Linux" ]; then
    chmod a+r "${SCRIPT_DIR}/loadgen.yaml"
  fi

  docker compose "${COMPOSE_FILES[@]}" up -d arma committer
}

# Starts Prometheus and Grafana monitoring stack.
# Skipped when ENABLE_MONITORING=false. Dashboards auto-provisioned from
# grafana/ directory. Grafana available at http://localhost:3000.
step_5_1_start_monitoring() {
  if [ "${ENABLE_MONITORING}" != "true" ]; then
    echo "=== Step 5.1: Monitoring disabled (ENABLE_MONITORING=${ENABLE_MONITORING}) ==="
    return 0
  fi

  echo "=== Step 5.1: Start monitoring (Prometheus + Grafana) ==="
  docker compose "${COMPOSE_FILES[@]}" up -d prometheus grafana

  echo "  Grafana:  http://localhost:3000  (admin/admin)"
  echo "  Prometheus: http://localhost:9090"
}

# Starts block explorer and its postgres dependency.
# Skipped when ENABLE_EXPLORER=false.
step_5_2_start_explorer() {
  if [ "${ENABLE_EXPLORER}" != "true" ]; then
    echo "=== Step 5.2: Explorer disabled (ENABLE_EXPLORER=${ENABLE_EXPLORER}) ==="
    return 0
  fi

  echo "=== Step 5.2: Start block explorer (postgres + explorer) ==="
  docker compose "${COMPOSE_FILES[@]}" up -d postgres explorer

  echo "  Explorer REST API: http://localhost:8080"
}

# Waits for key Arma/committer/explorer ports to become reachable.
# Verifies TCP port availability and TLS handshake completion.
# TLS readiness check ensures services are fully initialized before
# fxconfig attempts mTLS connections, which can fail if the server's
# TLS stack is not yet ready even though the TCP port is open.
step_6_wait_health() {
  echo "=== Step 6: Wait for health ==="

  wait_for_port 6022 "Arma router" || {
    echo "Arma failed to start"
    docker compose "${COMPOSE_FILES[@]}" logs arma
    exit 1
  }

  wait_for_port 6024 "Arma batcher" || {
    echo "Arma batcher failed to start"
    docker compose "${COMPOSE_FILES[@]}" logs arma
    exit 1
  }

  wait_for_port 4001 "Committer sidecar deliver" || {
    echo "Committer failed to start"
    docker compose "${COMPOSE_FILES[@]}" logs committer
    exit 1
  }

  echo "Waiting for TLS readiness..."
  MTLS_CERT="${ARTIFACTS_DIR}/peerOrganizations/peer-org-0/peers/loadgen.peer-org-0/tls/server.crt"
  MTLS_KEY="${ARTIFACTS_DIR}/peerOrganizations/peer-org-0/peers/loadgen.peer-org-0/tls/server.key"

  wait_for_mtls \
    6022 \
    "Arma router" \
    "${MTLS_CERT}" \
    "${MTLS_KEY}" \
    "${ARTIFACTS_DIR}/ordererOrganizations/orderer-org-1/msp/tlscacerts/tlsca.orderer-org-1-cert.pem" || {
    echo "Arma router TLS not ready"
    docker compose "${COMPOSE_FILES[@]}" logs arma
    exit 1
  }

  wait_for_mtls \
    4001 \
    "Committer sidecar" \
    "${MTLS_CERT}" \
    "${MTLS_KEY}" \
    "${ARTIFACTS_DIR}/peerOrganizations/peer-org-0/msp/tlscacerts/tlsca.peer-org-0-cert.pem" || {
    echo "Committer sidecar TLS not ready"
    docker compose "${COMPOSE_FILES[@]}" logs committer
    exit 1
  }

  if [ "${ENABLE_EXPLORER}" = "true" ]; then
    wait_for_port 8080 "Explorer REST API" || {
      echo "Explorer failed to start"
      docker compose "${COMPOSE_FILES[@]}" logs explorer postgres
      exit 1
    }
  fi
}

# Creates namespace 0 using multi-org endorsement with fxconfig workflow.
# Renders per-org configs, endorses twice, merges, and submits transaction.
step_7_create_namespace() {
  echo "=== Step 7: Create namespace with fxconfig (multi-org) ==="

  FXCONFIG_ORG0="${ARTIFACTS_DIR}/fxconfig-peer-org-0.yaml"
  FXCONFIG_ORG1="${ARTIFACTS_DIR}/fxconfig-peer-org-1.yaml"

  sed "s|ARTIFACTS_DIR|${ARTIFACTS_DIR}|g" \
    "${SCRIPT_DIR}/fxconfig-peer-org-0.yaml" >"${FXCONFIG_ORG0}"
  sed "s|ARTIFACTS_DIR|${ARTIFACTS_DIR}|g" \
    "${SCRIPT_DIR}/fxconfig-peer-org-1.yaml" >"${FXCONFIG_ORG1}"

  FXCONFIG_TX_DIR="${ARTIFACTS_DIR}/fxconfig-tx"
  mkdir -p "${FXCONFIG_TX_DIR}"

  "${CHAGUAR_BIN}/fxconfig" namespace create 0 \
    --config="${FXCONFIG_ORG0}" \
    --policy="AND('peer-org-0.member', 'peer-org-1.member')" \
    --output="${FXCONFIG_TX_DIR}/tx.json"

  "${CHAGUAR_BIN}/fxconfig" tx endorse "${FXCONFIG_TX_DIR}/tx.json" \
    --config="${FXCONFIG_ORG0}" \
    --output="${FXCONFIG_TX_DIR}/tx_org0.json" </dev/null

  "${CHAGUAR_BIN}/fxconfig" tx endorse "${FXCONFIG_TX_DIR}/tx.json" \
    --config="${FXCONFIG_ORG1}" \
    --output="${FXCONFIG_TX_DIR}/tx_org1.json" </dev/null

  "${CHAGUAR_BIN}/fxconfig" tx merge \
    "${FXCONFIG_TX_DIR}/tx_org0.json" \
    "${FXCONFIG_TX_DIR}/tx_org1.json" \
    --output="${FXCONFIG_TX_DIR}/tx_merged.json" </dev/null

  "${CHAGUAR_BIN}/fxconfig" tx submit --wait \
    "${FXCONFIG_TX_DIR}/tx_merged.json" \
    --config="${FXCONFIG_ORG0}" </dev/null

  echo "Namespace 0 created successfully"
}

# Launches loadgen and polls completion, printing progress every ten seconds.
# Polling avoids Podman docker wait/log-follow hangs after the container exits.
# Accepts exit codes 0/1; the subsequent committed-count check verifies success.
step_8_run_loadgen() {
  echo "=== Step 8: Run loadgen ==="
  docker compose "${COMPOSE_FILES[@]}" up -d loadgen

  echo "=== Step 8.1: Wait for loadgen (up to ${LOADGEN_TIMEOUT}s) ==="
  local i
  LOADGEN_STATE=""
  LOADGEN_EXIT_CODE=""
  for ((i = 0; i < LOADGEN_TIMEOUT; i++)); do
    LOADGEN_STATE="$(docker inspect --format '{{.State.Status}}' loadgen)" || {
      echo "FAILURE: Cannot inspect loadgen state"
      exit 1
    }
    if [ "${LOADGEN_STATE}" = "exited" ]; then
      LOADGEN_EXIT_CODE="$(docker inspect --format '{{.State.ExitCode}}' loadgen)" || {
        echo "FAILURE: Cannot inspect loadgen exit code"
        exit 1
      }
      break
    fi
    if [ "${LOADGEN_STATE}" = "dead" ]; then
      echo "FAILURE: loadgen container is dead"
      docker logs loadgen
      exit 1
    fi
    if [ "$((i % 10))" -eq 0 ]; then
      echo "Loadgen state: ${LOADGEN_STATE} (${i}s elapsed)"
      docker logs --tail 5 loadgen
    fi
    sleep 1
  done

  docker logs loadgen
  if [ "${LOADGEN_STATE}" != "exited" ]; then
    echo "FAILURE: loadgen did not finish within ${LOADGEN_TIMEOUT}s"
    exit 1
  fi

  if [ "${LOADGEN_EXIT_CODE}" != "0" ] && [ "${LOADGEN_EXIT_CODE}" != "1" ]; then
    echo "FAILURE: loadgen exited with unexpected code ${LOADGEN_EXIT_CODE}"
    docker compose "${COMPOSE_FILES[@]}" logs loadgen
    exit 1
  fi

  echo "Loadgen exited with code ${LOADGEN_EXIT_CODE} (accepted)"
}

# Queries VC Prometheus metrics over mTLS to read committed tx count.
# Enforces minimum threshold and dumps logs on verification failure.
step_9_verify_results() {
  echo "=== Step 9: Verify results ==="

  COMMITTED_TXS=$(go run "${SCRIPT_DIR}/mtls/main.go" \
    "${ARTIFACTS_DIR}/peerOrganizations/peer-org-0/msp/tlscacerts/tlsca.peer-org-0-cert.pem" \
    "${ARTIFACTS_DIR}/peerOrganizations/peer-org-0/peers/loadgen.peer-org-0/tls/server.crt" \
    "${ARTIFACTS_DIR}/peerOrganizations/peer-org-0/peers/loadgen.peer-org-0/tls/server.key" \
    https://127.0.0.1:2116/metrics | grep '^vcservice_committed_transaction_total' | awk '{print $2}')

  echo "Committed transactions: ${COMMITTED_TXS}"

  if [ "${COMMITTED_TXS:-0}" -ge 10002 ]; then
    echo "SUCCESS: E2E test passed (${COMMITTED_TXS} transactions committed)"
  else
    echo "FAILURE: Expected >= 10002 committed transactions, got ${COMMITTED_TXS:-0}"
    docker compose "${COMPOSE_FILES[@]}" logs
    exit 1
  fi
}

# Check TLS negotiation, trust enforcement, and the actual application sessions.
verify_db_tls() {
  local container="$1" host="$2" port="$3" database="$4"
  local roots=/root/artifacts/peerOrganizations
  local ca="$roots/peer-org-0/msp/tlscacerts/tlsca.peer-org-0-cert.pem"
  local wrong_ca="$roots/peer-org-1/msp/tlscacerts/tlsca.peer-org-1-cert.pem"
  local -a psql=(psql -w -h "$host" -p "$port" -U postgres -d "$database" -tA -v ON_ERROR_STOP=1)
  # libpq also lacks SCRAM channel binding for ML-DSA in some test images.
  local -a db_exec=(docker exec -e PGPASSWORD=postgres -e PGCHANNELBINDING=disable)
  local verified
  verified=$("${db_exec[@]}" -e PGSSLMODE=verify-full -e PGSSLROOTCERT="$ca" \
    "$container" "${psql[@]}" -c "
      SELECT (count(*) FILTER (WHERE ssl.version = 'TLSv1.3') > 0
              AND count(*) FILTER (WHERE NOT ssl.ssl) = 0)::int
      FROM pg_stat_activity AS activity JOIN pg_stat_ssl AS ssl USING (pid)
      WHERE activity.pid <> pg_backend_pid()
        AND activity.datname = current_database() AND activity.client_addr IS NOT NULL;")
  if [ "$verified" != 1 ]; then
    echo "FAILURE: $container application sessions are not using TLS 1.3" >&2
    return 1
  fi
  if "${db_exec[@]}" -e PGSSLMODE=disable "$container" "${psql[@]}" -c 'SELECT 1' >/dev/null 2>&1; then
    echo "FAILURE: $container accepted a plaintext connection" >&2
    return 1
  fi
  if "${db_exec[@]}" -e PGSSLMODE=verify-full -e PGSSLROOTCERT="$wrong_ca" \
    "$container" "${psql[@]}" -c 'SELECT 1' >/dev/null 2>&1; then
    echo "FAILURE: $container accepted an untrusted server certificate" >&2
    return 1
  fi
  echo "SUCCESS: $container uses verified database TLS and rejects plaintext and untrusted certificates"
}

# Waits for the explorer REST API /healthz endpoint to become ready.
# Mirrors the wait_for_port pattern: returns 1 on timeout so callers can
# apply the same "|| { log; exit 1 }" handling used by step_6_wait_health.
wait_for_explorer_health() {
  echo "Waiting for explorer /healthz (up to ${HEALTH_TIMEOUT}s)..."
  local i
  for ((i = 1; i <= HEALTH_TIMEOUT; i++)); do
    if curl -sf http://127.0.0.1:8080/healthz >/dev/null 2>&1; then
      return 0
    fi
    sleep 1
  done
  return 1
}

# Verifies Explorer ingested genesis and all post-genesis transactions:
# 10000 loadgen TXs + 1 namespace TX. Explorer does not count genesis as a TX.
# Skipped when ENABLE_EXPLORER=false.
step_10_verify_explorer() {
  if [ "${ENABLE_EXPLORER}" != "true" ]; then
    echo "=== Step 10: Explorer verification skipped (ENABLE_EXPLORER=${ENABLE_EXPLORER}) ==="
    return 0
  fi

  echo "=== Step 10: Verify block explorer ==="

  wait_for_explorer_health || {
    echo "Explorer failed to become ready within ${HEALTH_TIMEOUT}s"
    docker compose "${COMPOSE_FILES[@]}" logs --no-color --tail=50 explorer postgres
    exit 1
  }
  echo "Explorer /healthz is ready"

  echo "Polling explorer for genesis and >= 10001 post-genesis transactions (up to ${HEALTH_TIMEOUT}s)..."
  local i genesis_found=False tx_total=0
  for ((i = 1; i <= HEALTH_TIMEOUT; i++)); do
    read -r genesis_found tx_total <<< "$(curl -sf "http://127.0.0.1:8080/blocks?limit=10000" 2>/dev/null \
      | python3 -c "
import json, sys
blocks = json.load(sys.stdin)['blocks']
print(any(b['block_num'] == 0 for b in blocks),
      sum(b['tx_count'] for b in blocks if b['block_num'] != 0))
" 2>/dev/null \
      || echo 'False 0')"
    if [ "${genesis_found}" = "True" ] && [ "${tx_total}" -ge 10001 ]; then
      echo "SUCCESS: Explorer ingested genesis and ${tx_total} post-genesis transactions"
      return 0
    fi
    sleep 2
  done

  echo "FAILURE: Explorer did not ingest genesis and >= 10001 post-genesis transactions within ${HEALTH_TIMEOUT}s (genesis: ${genesis_found}, transactions: ${tx_total})"
  docker compose "${COMPOSE_FILES[@]}" logs --no-color --tail=50 explorer postgres
  exit 1
}

# Orchestrates the full E2E lifecycle in deterministic step order.
# Keeps control flow concise and makes each phase easy to locate.
main() {
  check_prereqs
  print_images
  step_0_prepare_dirs
  step_1_generate_crypto
  step_2_generate_shared_config
  step_3_generate_local_configs
  step_4_generate_config_block
  step_5_start_services
  step_5_1_start_monitoring
  step_5_2_start_explorer
  step_6_wait_health
  step_7_create_namespace
  step_8_run_loadgen
  step_9_verify_results
  step_10_verify_explorer
  verify_db_tls committer localhost 5433 postgres
  if [ "${ENABLE_EXPLORER}" = "true" ]; then
    verify_db_tls postgres postgres 5432 explorer
  fi
}

main "$@"
