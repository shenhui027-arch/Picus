#!/bin/bash
# usage: VEC_URL=http://host.docker.internal:11434/v1 VEC_MODEL=bge-m3 bash vecrun.sh <仓库根目录> <输出 json>
# 取一把 Docker 锁（三把里任一把）、起临时的 pgvector/pgvector:pg17、在 knowledge 包里跑开发集实验；嵌入服务地址由 VEC_URL 指定，不内置任何密钥
set -u
REPO="$1"; OUT="$2"
SRC="$(cd "$(dirname "$0")" && pwd)"
LOCK=""
until [ -n "$LOCK" ]; do
  if mkdir /c/rt/locks/heavy-1 2>/dev/null; then LOCK=heavy-1; elif mkdir /c/rt/locks/heavy-2 2>/dev/null; then LOCK=heavy-2; elif mkdir /c/rt/locks/heavy-3 2>/dev/null; then LOCK=heavy-3; else sleep 30; fi
done
echo "LOCK=$LOCK $(date)"
NET=ragvec-net-$$; PG=ragvec-pg-$$
cleanup() { docker rm -f $PG >/dev/null 2>&1; docker network rm $NET >/dev/null 2>&1; rm -f "$REPO/server/internal/knowledge/zz_rageval_test.go" "$REPO/server/internal/knowledge/zz_vectoreval_test.go"; rmdir /c/rt/locks/$LOCK; echo "released $LOCK"; }
trap cleanup EXIT
cp "$SRC/../rageval_test.go.txt" "$REPO/server/internal/knowledge/zz_rageval_test.go"
cp "$SRC/zz_vectoreval_test.go.txt" "$REPO/server/internal/knowledge/zz_vectoreval_test.go"
docker network create $NET >/dev/null && docker run -d --name $PG --network $NET -e POSTGRES_USER=picus -e POSTGRES_PASSWORD=x -e POSTGRES_DB=picus pgvector/pgvector:pg17 >/dev/null || exit 1
for i in $(seq 1 30); do docker exec $PG pg_isready -U picus >/dev/null 2>&1 && break; sleep 2; done
sleep 3
OUTDIR="$(dirname "$OUT")"; OUTNAME="$(basename "$OUT")"
MSYS_NO_PATHCONV=1 timeout 3000 docker run --rm --network $NET --add-host=host.docker.internal:host-gateway -e PICUS_TEST_DATABASE_URL="postgres://picus:x@$PG:5432/picus?sslmode=disable" \
  -e RAGEVAL_DOCS=/repo -e RAGEVAL_OUT=/out/$OUTNAME -e VEC_URL="${VEC_URL:-http://host.docker.internal:11434/v1}" -e VEC_MODEL="${VEC_MODEL:-bge-m3}" -v "$REPO:/repo" -v "$OUTDIR:/out" -v picus-gomod:/go/pkg/mod -v picus-gocache:/root/.cache/go-build \
  -w /repo/server -e GOPROXY=https://goproxy.cn,direct -e GOFLAGS=-buildvcs=false golang:1.24-alpine sh -c "go vet ./internal/knowledge/ && go test -count=1 -timeout 45m -run '${RUN_PATTERN:-TestVectorEval}' ./internal/knowledge/ 2>&1 | tail -40"
