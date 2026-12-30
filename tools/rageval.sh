#!/usr/bin/env bash
# Retrieval evaluation on the development set (56 queries over server/internal/knowledge/testdata/samples and the product docs):
# keyword only, hybrid, and hybrid with a reranker when one is given. Results go to rageval-out.md
# and rageval-out.json in the repository root.
#
#   bash tools/rageval.sh                       # deterministic stand-in embeddings: proves the pipeline, says nothing of quality
#   RAGEVAL_EMBED_URL=http://host.docker.internal:11434/v1 RAGEVAL_EMBED_MODEL=bge-m3 bash tools/rageval.sh
#   ... RAGEVAL_RERANK_URL=http://host.docker.internal:11435/v1 RAGEVAL_RERANK_MODEL=bge-reranker-v2-m3 bash tools/rageval.sh
#
# The addresses are seen from inside a container: use host.docker.internal for a service on this
# machine. RAGEVAL_EMBED_KEY / RAGEVAL_RERANK_KEY are passed on when set; nothing else is read.
# The held-out set (tools/eval/rag) instead: RAGEVAL_SET_HOST=<its set/ directory>
# RAGEVAL_SPLIT=dev|sealed (dev: the visible 10%); the sealed split reports totals only and checks the set against snapshot.json. RAGEVAL_BATCH_URL embeds the documents
# (the same model on a GPU), queries still go to RAGEVAL_EMBED_URL.
# RAGEVAL_RESUME_HOST=<a directory outside the repository, one per run> makes a sealed run resumable:
# run the same command again after an interruption and it continues the same run (evalresume_test.go).
#
# Needs Docker and Compose. The database is isolated and removed on exit.
set -euo pipefail
ROOT=$(git rev-parse --show-toplevel) || exit 2
BUILD_TAGS=$(tr -d '\r\n' < "$ROOT/server/build.tags")
TEST=TestRetrievalEval
set_args=()
if [ -n "${RAGEVAL_SET_HOST:-}" ]; then
  TEST=TestRetrievalEvalSet
  set_args=(-v "$RAGEVAL_SET_HOST:/set:ro" -e RAGEVAL_SET=/set -e RAGEVAL_SPLIT="${RAGEVAL_SPLIT:-dev}" -e RAGEVAL_BATCH_URL="${RAGEVAL_BATCH_URL:-}")
  if [ -n "${RAGEVAL_RESUME_HOST:-}" ]; then
    mkdir -p "$RAGEVAL_RESUME_HOST" || exit 2
    run=$(git -C "$ROOT" rev-parse --short=12 HEAD)$(git -C "$ROOT" diff --quiet HEAD -- server || echo -dirty)
    set_args+=(-v "$RAGEVAL_RESUME_HOST:/resume" -e RAGEVAL_RESUME=/resume -e RAGEVAL_RUN="$run")
  fi
fi
NET=picus-rageval-$$
PG=picus-rageval-pg-$$
cleanup() { docker rm -fv "$PG" >/dev/null 2>&1 || true; docker network rm "$NET" >/dev/null 2>&1 || true; }
trap cleanup EXIT
PG_IMAGE=$(sh "$ROOT/tools/test-postgres-image.sh")
docker network create "$NET" >/dev/null &&
  docker run -d --name "$PG" --network "$NET" -e POSTGRES_USER=picus -e POSTGRES_PASSWORD=rageval -e POSTGRES_DB=picus "$PG_IMAGE" >/dev/null || exit 1
for _ in $(seq 1 60); do docker exec "$PG" pg_isready -U picus -d picus >/dev/null 2>&1 && break; sleep 1; done
MSYS_NO_PATHCONV=1 docker run --rm --network "$NET" --add-host=host.docker.internal:host-gateway \
  -e PICUS_TEST_DATABASE_URL="postgres://picus:rageval@$PG:5432/picus?sslmode=disable" \
  -e RAGEVAL_DOCS=/repo -e RAGEVAL_OUT=/repo/rageval-out \
  -e RAGEVAL_EMBED_URL="${RAGEVAL_EMBED_URL:-}" -e RAGEVAL_EMBED_MODEL="${RAGEVAL_EMBED_MODEL:-}" -e RAGEVAL_EMBED_KEY="${RAGEVAL_EMBED_KEY:-}" \
  ${set_args[@]+"${set_args[@]}"} -e RAGEVAL_RERANK_URL="${RAGEVAL_RERANK_URL:-}" -e RAGEVAL_RERANK_MODEL="${RAGEVAL_RERANK_MODEL:-}" -e RAGEVAL_RERANK_KEY="${RAGEVAL_RERANK_KEY:-}" \
  -v "$ROOT:/repo" -v picus-gomod:/go/pkg/mod -v picus-gocache:/root/.cache/go-build -w /repo/server \
  -e GOPROXY="${GOPROXY:-https://goproxy.cn,direct}" -e GOFLAGS=-buildvcs=false golang:1.27-alpine \
  go test -tags "$BUILD_TAGS" -count=1 -timeout 6h -run "^$TEST$" -v ./internal/knowledge/ 2>&1 | grep -v '^=== \|^--- PASS' | tail -100
echo "results: $ROOT/rageval-out.md"
