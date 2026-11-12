#!/usr/bin/env bash
# The pre-merge gate: secret scan, server vet and tests, console type check and build, compose config.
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

go_in_docker() {
  MSYS_NO_PATHCONV=1 docker run --rm -v "$ROOT/server:/src" -v picus-gomod:/go/pkg/mod -v picus-gocache:/root/.cache/go-build \
    -w /src -e GOPROXY="${GOPROXY:-https://goproxy.cn,direct}" -e GOFLAGS=-buildvcs=false golang:1.24-alpine sh -c "$1"
}

# Scans every commit reachable from HEAD, so run the gate after committing. The scan reads history,
# which lives in the primary checkout: a linked worktree's .git is only a pointer to it.
REPO=$(dirname "$(git rev-parse --path-format=absolute --git-common-dir)")
step secrets env MSYS_NO_PATHCONV=1 docker run --rm -v "$REPO:/repo" -e GIT_CONFIG_COUNT=1 -e GIT_CONFIG_KEY_0=safe.directory \
  -e 'GIT_CONFIG_VALUE_0=*' ghcr.io/gitleaks/gitleaks:v8.24.3 git --no-banner --redact --log-opts="$(git rev-parse HEAD)" /repo
step server/fmt go_in_docker 'test -z "$(gofmt -l .)" || { gofmt -l .; exit 1; }'
step server/vet go_in_docker 'go vet ./...'
step server/test go_in_docker 'go test ./...'
step web/install bash -c 'cd web && pnpm install --frozen-lockfile --reporter=silent'
step web/build bash -c 'cd web && pnpm build'
# The two required passwords get placeholders here; this only checks that the file is well formed.
step deploy/config env PICUS_DB_PASSWORD=placeholder GRAFANA_ADMIN_PASSWORD=placeholder docker compose -f deploy/compose.yaml config -q

echo "gate: $FAILS failing step(s)"
exit $(( FAILS > 0 ))
