#!/usr/bin/env bash
# Runs the version tracing evaluation on one split (dev or holdout) against the real repositories
# of cases.json. Needs the internet; not part of the gate. The holdout split is run once, after the
# method is settled.
#
#   bash tools/eval/trace/run.sh dev
set -euo pipefail
SPLIT=${1:?dev or holdout}
MODE=${2:-}   # "far": the version in use is 3 to 4 releases before the fix and the path is a folder (dev only)
HERE=$(cd "$(dirname "$0")" && pwd)
ROOT=$(cd "$HERE/../../.." && pwd)
cp "$HERE/trace_eval_test.go.txt" "$ROOT/server/internal/knowledge/trace_eval_test.go"
cp "$HERE/cases.json" "$ROOT/server/internal/knowledge/trace_eval_cases.json"
trap 'rm -f "$ROOT/server/internal/knowledge/trace_eval_test.go" "$ROOT/server/internal/knowledge/trace_eval_cases.json"' EXIT
MSYS_NO_PATHCONV=1 docker run --rm -v "$ROOT/server:/src" -v picus-gomod:/go/pkg/mod -v picus-gocache:/root/.cache/go-build \
  -w /src -e PICUS_TRACE_EVAL="$SPLIT" -e PICUS_TRACE_EVAL_MODE="$MODE" -e PICUS_TRACE_EVAL_CASES=/src/internal/knowledge/trace_eval_cases.json \
  -e PICUS_TRACE_EVAL_OUT=/src/internal/knowledge/trace_eval_out.json -e GOPROXY="${GOPROXY:-https://goproxy.cn,direct}" \
  -e GOFLAGS="-buildvcs=false -tags=$(cat "$ROOT/server/build.tags")" golang:1.27-alpine \
  go test -count=1 -v -run TestTraceEval -timeout 180m ./internal/knowledge/
mv "$ROOT/server/internal/knowledge/trace_eval_out.json" "$HERE/out-$SPLIT${MODE:+-$MODE}.json"
