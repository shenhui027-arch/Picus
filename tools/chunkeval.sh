#!/usr/bin/env bash
# Chunk integrity (docs/设计/向量检索与RAG升级方案/评测.md, section 4) on the development corpus
# and the repository's code, and optionally on the held-out corpus (totals only). The JSON goes to
# the repository root as chunkeval-out.json; compare two runs with tools/chunkeval-diff.mjs.
#
#   bash tools/chunkeval.sh
#   CHUNKEVAL_TOKENIZE=http://host.docker.internal:11435 bash tools/chunkeval.sh      # real token counts (llama.cpp /tokenize)
#   CHUNKEVAL_HOLDOUT_HOST=/c/rt/corpus/chunking-holdout bash tools/chunkeval.sh      # add the held-out corpus
#   CHUNKEVAL_DUMP=1 bash tools/chunkeval.sh                                          # also write the development chunks to chunkeval-dump.jsonl (for tools/chunkcalib.mjs)
#
# Needs Docker (Go runs in a container); no database.
set -euo pipefail
ROOT=$(git rev-parse --show-toplevel) || exit 2
BUILD_TAGS=$(tr -d '\r\n' < "$ROOT/server/build.tags")
holdout=()
if [ -n "${CHUNKEVAL_HOLDOUT_HOST:-}" ]; then
  holdout=(-v "$CHUNKEVAL_HOLDOUT_HOST:/holdout:ro" -e CHUNKEVAL_HOLDOUT=/holdout)
fi
MSYS_NO_PATHCONV=1 docker run --rm --add-host=host.docker.internal:host-gateway \
  -e CHUNKEVAL_DOCS=/repo -e CHUNKEVAL_OUT=/repo/chunkeval-out.json -e CHUNKEVAL_DUMP="${CHUNKEVAL_DUMP:+/repo/chunkeval-dump.jsonl}" -e CHUNKEVAL_TOKENIZE="${CHUNKEVAL_TOKENIZE:-}" ${holdout[@]+"${holdout[@]}"} \
  -v "$ROOT:/repo" -v picus-gomod:/go/pkg/mod -v picus-gocache:/root/.cache/go-build -w /repo/server \
  -e GOPROXY="${GOPROXY:-https://goproxy.cn,direct}" -e GOFLAGS=-buildvcs=false golang:1.27-alpine \
  go test -tags "$BUILD_TAGS" -count=1 -timeout 1h -run TestChunkIntegrity ./internal/knowledge/ 2>&1 | grep -v '^\s*chunkeval_test.go:[0-9]*: {' | tail -5
echo "results: $ROOT/chunkeval-out.json"
