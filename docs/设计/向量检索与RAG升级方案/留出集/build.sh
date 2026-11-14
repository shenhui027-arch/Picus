#!/usr/bin/env bash
# Builds the held-out set ($HOLDOUT/set) from what fetch.sh fetched ($HOLDOUT/raw), in a golang
# container (the host needs no Go). Prints counts only.
# Usage: HOLDOUT=/c/rt/corpus/chunking-holdout bash build.sh
set -euo pipefail
HOLDOUT=${HOLDOUT:?set HOLDOUT}
# pwd -W gives the Windows path (C:/...) that Docker Desktop can mount; under %TEMP% Git Bash pwd says /tmp.
here=$(cd "$(dirname "$0")" && (pwd -W 2>/dev/null || pwd))
MSYS_NO_PATHCONV=1 docker run --rm -v "$here/build:/build" -v "$HOLDOUT:/corpus" -v picus-gomod:/go/pkg/mod \
  -w /build -e HOLDOUT=/corpus -e GOFLAGS=-mod=mod -e GOPROXY=https://goproxy.cn,direct golang:1.24-alpine \
  sh -c 'go mod tidy >/dev/null 2>&1; gofmt -l . ; go vet . && go run .'
