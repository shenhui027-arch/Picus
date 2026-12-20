#!/usr/bin/env bash
# Builds the held-out set ($HOLDOUT/set) from what fetch.sh fetched ($HOLDOUT/raw), in a golang
# container (the host needs no Go). Prints counts only.
# Usage: HOLDOUT=/c/rt/corpus/chunking-holdout bash build.sh
set -euo pipefail
HOLDOUT=${HOLDOUT:?set HOLDOUT}
# pwd -W gives the Windows path (C:/...) that Docker Desktop can mount; under %TEMP% Git Bash pwd says /tmp.
here=$(cd "$(dirname "$0")" && (pwd -W 2>/dev/null || pwd))
MSYS_NO_PATHCONV=1 docker run --rm -v "$here/build:/build" -v "$HOLDOUT:/corpus" -v picus-gomod:/go/pkg/mod \
  -w /build -e HOLDOUT=/corpus -e GOFLAGS=-mod=mod -e GOPROXY=https://goproxy.cn,direct golang:1.27-alpine \
  sh -c 'go mod tidy >/dev/null 2>&1; gofmt -l . ; go vet . && go run .'

# The Doris PDF (104 MB) is over what Picus imports (20 MB, 2000 pages): split it into 100-page parts,
# as an admin would before importing, with qpdf from Alpine's packages. Only the chunk integrity
# evaluation reads them (set/pdf/).
if [ -f "$HOLDOUT/raw/doris-pdf/apache-doris-2.1-zh-CN.pdf" ]; then
  MSYS_NO_PATHCONV=1 docker run --rm -v "$HOLDOUT:/corpus" alpine:3.20 sh -c \
    'apk add --no-cache qpdf >/dev/null && rm -rf /corpus/set/pdf && mkdir -p /corpus/set/pdf &&
     qpdf --show-npages /corpus/raw/doris-pdf/apache-doris-2.1-zh-CN.pdf &&
     qpdf --split-pages=100 /corpus/raw/doris-pdf/apache-doris-2.1-zh-CN.pdf /corpus/set/pdf/doris-2.1-zh-%d.pdf &&
     ls /corpus/set/pdf | wc -l'
fi
