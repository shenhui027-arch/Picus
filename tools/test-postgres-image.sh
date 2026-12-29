#!/bin/sh
# Test the same PostgreSQL / extension / OS combination as the bundled site.
set -eu
cd "$(dirname "$0")/.."
image=$(POSTGRES_PASSWORD=test GRAFANA_ADMIN_PASSWORD=test IMAGE_REGISTRY='' \
  docker compose -f deploy/compose.yaml config --images postgres)
case "$image" in
  ''|*[[:space:]]*) echo '无法唯一确定内置 PostgreSQL 镜像' >&2; exit 1 ;;
esac
printf '%s\n' "$image"
