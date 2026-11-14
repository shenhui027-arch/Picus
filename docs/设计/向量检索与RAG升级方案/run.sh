#!/bin/bash
# acquire heavy lock, run eval in own pg, release
set -u
SP="$(cd "$(dirname "$0")" && pwd)"
REPO="$(cd "$SP/../../.." && pwd)"
mkdir -p /c/rt/locks
LOCK=""
until [ -n "$LOCK" ]; do
  if mkdir /c/rt/locks/heavy-1 2>/dev/null; then LOCK=heavy-1; elif mkdir /c/rt/locks/heavy-2 2>/dev/null; then LOCK=heavy-2; elif mkdir /c/rt/locks/heavy-3 2>/dev/null; then LOCK=heavy-3; else sleep 30; fi
done
echo "LOCK=$LOCK $(date)"
NET=rageval-net; PG=rageval-pg
cleanup() { docker rm -f $PG >/dev/null 2>&1; docker network rm $NET >/dev/null 2>&1; rm -f "$REPO/server/internal/knowledge/zz_rageval_test.go"; rmdir /c/rt/locks/$LOCK; echo "released $LOCK"; }
trap cleanup EXIT
cp "$SP/rageval_test.go.txt" "$REPO/server/internal/knowledge/zz_rageval_test.go"
docker network create $NET >/dev/null && docker run -d --name $PG --network $NET -e POSTGRES_USER=picus -e POSTGRES_PASSWORD=x -e POSTGRES_DB=picus pgvector/pgvector:pg17 >/dev/null || exit 1
for i in $(seq 1 30); do docker exec $PG pg_isready -U picus >/dev/null 2>&1 && break; sleep 2; done
sleep 3
MSYS_NO_PATHCONV=1 timeout 900 docker run --rm --network $NET -e PICUS_TEST_DATABASE_URL="postgres://picus:x@$PG:5432/picus?sslmode=disable" \
  -e RAGEVAL_DOCS=/repo -e RAGEVAL_OUT=/out/rageval-out.json -v "$REPO:/repo" -v "$SP:/out" -v picus-gomod:/go/pkg/mod -v picus-gocache:/root/.cache/go-build \
  -w /repo/server -e GOPROXY=https://goproxy.cn,direct -e GOFLAGS=-buildvcs=false golang:1.24-alpine sh -c "go test -count=1 -run 'TestRAGEval' -v ./internal/knowledge/ 2>&1 | tail -40"
