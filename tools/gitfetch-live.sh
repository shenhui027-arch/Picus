#!/usr/bin/env bash
# Reads real public repositories on GitHub and gitlab.com through internal/gitfetch: references,
# one release interval, the changed files of a commit and its diff, then the same interval again
# from the cache. Needs the internet; not part of the gate. Rerun it after a go-git upgrade and
# attach the output to the pull request.
#
#   bash tools/gitfetch-live.sh
set -euo pipefail
ROOT=$(cd "$(dirname "$0")/.." && pwd)
MSYS_NO_PATHCONV=1 docker run --rm -v "$ROOT/server:/src" -v picus-gomod:/go/pkg/mod -v picus-gocache:/root/.cache/go-build \
  -w /src -e PICUS_GITFETCH_LIVE=1 -e GOPROXY="${GOPROXY:-https://goproxy.cn,direct}" \
  -e GOFLAGS="-buildvcs=false -tags=$(cat "$ROOT/server/build.tags")" golang:1.24-alpine \
  go test -count=1 -v -run TestLiveServers -timeout 10m ./internal/gitfetch/
