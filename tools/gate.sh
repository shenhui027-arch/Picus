#!/usr/bin/env bash
# The pre-merge gate: secret scan, server vet and tests (against a real PostgreSQL), console type check
# and build, compose config, alert rule tests.
# Go runs in a container, so the host only needs Docker, Node and pnpm.
# Usage: tools/gate.sh
set -u
ROOT=$(git rev-parse --show-toplevel) || exit 2
cd "$ROOT" || exit 2
FAILS=0

step() {  # step <name> <command...>
  local name=$1; shift; local start; start=$(date +%s)
  if "$@" > "/tmp/picus-gate-${name//\//_}.log" 2>&1; then
    echo "PASS $name $(( $(date +%s) - start ))s"
  else
    echo "FAIL $name $(( $(date +%s) - start ))s"; tail -30 "/tmp/picus-gate-${name//\//_}.log"; FAILS=$((FAILS + 1))
  fi
}

# Tests that need a database get a throwaway PostgreSQL on a private network; without the URL they skip.
GATE_NET=picus-gate-$$
GATE_PG=picus-gate-pg-$$
TEST_DB_URL="postgres://picus:gate-only@$GATE_PG:5432/picus?sslmode=disable"
cleanup() { docker rm -f "$GATE_PG" >/dev/null 2>&1; docker network rm "$GATE_NET" >/dev/null 2>&1; }
trap cleanup EXIT
start_test_db() {
  docker network create "$GATE_NET" >/dev/null && docker run -d --name "$GATE_PG" --network "$GATE_NET" -e POSTGRES_USER=picus -e POSTGRES_PASSWORD=gate-only -e POSTGRES_DB=picus pgvector/pgvector:pg17 >/dev/null || return 1
  for _ in $(seq 1 60); do docker exec "$GATE_PG" pg_isready -U picus -d picus >/dev/null 2>&1 && return 0; sleep 1; done; return 1
}

go_in_docker() {
  MSYS_NO_PATHCONV=1 docker run --rm --network "$GATE_NET" -e PICUS_TEST_DATABASE_URL="$TEST_DB_URL" -v "$ROOT/server:/src" -v picus-gomod:/go/pkg/mod -v picus-gocache:/root/.cache/go-build \
    -w /src -e GOPROXY="${GOPROXY:-https://goproxy.cn,direct}" -e GOFLAGS=-buildvcs=false golang:1.24-alpine sh -c "$1"
}

# Scans every commit reachable from HEAD, so run the gate after committing. The scan reads history,
# which lives in the primary checkout: a linked worktree's .git is only a pointer to it.
REPO=$(dirname "$(git rev-parse --path-format=absolute --git-common-dir)")
step secrets env MSYS_NO_PATHCONV=1 docker run --rm -v "$REPO:/repo" -e GIT_CONFIG_COUNT=1 -e GIT_CONFIG_KEY_0=safe.directory \
  -e 'GIT_CONFIG_VALUE_0=*' ghcr.io/gitleaks/gitleaks:v8.24.3 git --no-banner --redact --log-opts="$(git rev-parse HEAD)" /repo
step server/test-db start_test_db
step server/fmt go_in_docker 'test -z "$(gofmt -l .)" || { gofmt -l .; exit 1; }'
step server/vet go_in_docker 'go vet ./...'
# One package at a time: they share the test database.
step server/test go_in_docker 'go test -p 1 ./...'
step web/install bash -c 'cd web && pnpm install --frozen-lockfile --reporter=silent'
step web/build bash -c 'cd web && pnpm build'
# The two required passwords get placeholders here; this only checks that the file is well formed.
step deploy/config env PICUS_DB_PASSWORD=placeholder GRAFANA_ADMIN_PASSWORD=placeholder docker compose -f deploy/compose.yaml config -q

step deploy/rules env MSYS_NO_PATHCONV=1 docker run --rm -v "$ROOT/deploy/config/rules:/rules:ro" -w /rules/tests --entrypoint promtool prom/prometheus:v3.5.0 test rules platform_test.yml

# The image is what actually ships: build it, so a break that only shows inside the container is caught here.
step deploy/image docker build -q -f deploy/Dockerfile -t picus-gate:latest .

echo "gate: $FAILS failing step(s)"
exit $(( FAILS > 0 ))
