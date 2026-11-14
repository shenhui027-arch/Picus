#!/usr/bin/env bash
# Retrieval evaluation on the development set (56 queries over docs/样例文档 and the product docs):
# keyword only, hybrid, and hybrid with a reranker when one is given. Results go to rageval-out.md
# and rageval-out.json in the repository root.
#
#   bash tools/rageval.sh                       # deterministic stand-in embeddings: proves the pipeline, says nothing of quality
#   RAGEVAL_EMBED_URL=http://host.docker.internal:11434/v1 RAGEVAL_EMBED_MODEL=bge-m3 bash tools/rageval.sh
#   ... RAGEVAL_RERANK_URL=http://host.docker.internal:11435/v1 RAGEVAL_RERANK_MODEL=bge-reranker-v2-m3 bash tools/rageval.sh
#
# The addresses are seen from inside a container: use host.docker.internal for a service on this
# machine. RAGEVAL_EMBED_KEY / RAGEVAL_RERANK_KEY are passed on when set; nothing else is read.
# Needs Docker; a throwaway pgvector/pgvector:pg17 is started and removed.
set -u
ROOT=$(git rev-parse --show-toplevel) || exit 2
NET=picus-rageval-$$
PG=picus-rageval-pg-$$
cleanup() { docker rm -f "$PG" >/dev/null 2>&1; docker network rm "$NET" >/dev/null 2>&1; }
trap cleanup EXIT
docker network create "$NET" >/dev/null &&
  docker run -d --name "$PG" --network "$NET" -e POSTGRES_USER=picus -e POSTGRES_PASSWORD=rageval -e POSTGRES_DB=picus pgvector/pgvector:pg17 >/dev/null || exit 1
for _ in $(seq 1 60); do docker exec "$PG" pg_isready -U picus -d picus >/dev/null 2>&1 && break; sleep 1; done
MSYS_NO_PATHCONV=1 docker run --rm --network "$NET" --add-host=host.docker.internal:host-gateway \
  -e PICUS_TEST_DATABASE_URL="postgres://picus:rageval@$PG:5432/picus?sslmode=disable" \
  -e RAGEVAL_DOCS=/repo -e RAGEVAL_OUT=/repo/rageval-out \
  -e RAGEVAL_EMBED_URL="${RAGEVAL_EMBED_URL:-}" -e RAGEVAL_EMBED_MODEL="${RAGEVAL_EMBED_MODEL:-}" -e RAGEVAL_EMBED_KEY="${RAGEVAL_EMBED_KEY:-}" \
  -e RAGEVAL_RERANK_URL="${RAGEVAL_RERANK_URL:-}" -e RAGEVAL_RERANK_MODEL="${RAGEVAL_RERANK_MODEL:-}" -e RAGEVAL_RERANK_KEY="${RAGEVAL_RERANK_KEY:-}" \
  -v "$ROOT:/repo" -v picus-gomod:/go/pkg/mod -v picus-gocache:/root/.cache/go-build -w /repo/server \
  -e GOPROXY="${GOPROXY:-https://goproxy.cn,direct}" -e GOFLAGS=-buildvcs=false golang:1.24-alpine \
  go test -count=1 -timeout 3h -run TestRetrievalEval -v ./internal/knowledge/ 2>&1 | grep -v '^=== \|^--- PASS' | tail -100
echo "results: $ROOT/rageval-out.md"
