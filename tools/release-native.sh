#!/bin/sh
# Release hosts only. Installation needs neither Python nor a Docker daemon.
set -eu
[ "$#" -eq 1 ] || { echo "用法：$0 dist/picus-<版本>-linux-<架构>" >&2; exit 2; }
exec python3 "$(dirname "$0")/../deploy/native/package.py" "$1"
