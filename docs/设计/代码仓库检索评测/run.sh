#!/bin/bash
# Runs the code search evaluation on one query set: takes a Docker lock, starts a throwaway
# PostgreSQL, copies codeeval_test.go.txt into the knowledge package, runs it and cleans up.
#   bash run.sh <clones dir> dev|holdout
set -u
SP="$(cd "$(dirname "$0")" && pwd)"
REPO="$(cd "$SP/../../.." && pwd)"
CLONES="$(cd "$1" && pwd)"
SET="$2"
mkdir -p /c/rt/locks
LOCK=""
until [ -n "$LOCK" ]; do
  for i in 1 2 3 4 5; do mkdir /c/rt/locks/heavy-$i 2>/dev/null && { LOCK=heavy-$i; break; }; done
  [ -n "$LOCK" ] || sleep 30
done
echo "LOCK=$LOCK $(date)"
NET=codeeval-net; PG=codeeval-pg
cleanup() { docker rm -f $PG >/dev/null 2>&1; docker network rm $NET >/dev/null 2>&1; rm -f "$REPO/server/internal/knowledge/zz_codeeval_test.go"; rmdir /c/rt/locks/$LOCK; echo "released $LOCK"; }
trap cleanup EXIT
cp "$SP/codeeval_test.go.txt" "$REPO/server/internal/knowledge/zz_codeeval_test.go"
docker network create $NET >/dev/null && docker run -d --name $PG --network $NET -e POSTGRES_USER=picus -e POSTGRES_PASSWORD=x -e POSTGRES_DB=picus pgvector/pgvector:pg17 >/dev/null || exit 1
for _ in $(seq 1 30); do docker exec $PG pg_isready -U picus >/dev/null 2>&1 && break; sleep 2; done
sleep 3
MSYS_NO_PATHCONV=1 timeout 1800 docker run --rm --network $NET -e PICUS_TEST_DATABASE_URL="postgres://picus:x@$PG:5432/picus?sslmode=disable" \
  -e CODEEVAL_CLONES=/clones -e CODEEVAL_SET="$SET" -e CODEEVAL_QUERIES=/eval/queries.json -e CODEEVAL_TRUTH=/eval/truth/symbol-truth.json -e CODEEVAL_OUT="/eval/out-$SET.json" \
  -v "$REPO:/repo" -v "$CLONES:/clones:ro" -v "$SP:/eval" -v picus-gomod:/go/pkg/mod -v picus-gocache:/root/.cache/go-build \
  -w /repo/server -e GOPROXY=https://goproxy.cn,direct -e GOFLAGS="-buildvcs=false -tags=$(cat "$REPO/server/build.tags")" golang:1.24-alpine \
  sh -c "go test -count=1 -timeout 25m -run 'TestCodeEval' ./internal/knowledge/ 2>&1 | tail -40"
