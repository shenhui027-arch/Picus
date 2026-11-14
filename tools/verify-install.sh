#!/usr/bin/env bash
# End-to-end check of deploy/install.sh on a stand-in for a clean Linux machine: a docker-in-docker
# container (Alpine, busybox sh) with its own daemon, images, volumes and ports. Nothing is started
# on this machine's own daemon except the two machines, a throwaway registry and a private network.
#   A (registry, own data directory): install -> again -> status -> backup -> upgrade (same version)
#                                     -> restore -> upgrade (next version) -> roll back -> uninstall
#                                     -> install over kept data -> purge
#   B (no route out, offline bundle): install --bundle, then --no-observability
# Limits: nested Docker is not a systemd host; no firewall, SELinux or real disks are involved.
# Usage: tools/verify-install.sh        (not part of the gate: it takes several minutes)
set -euo pipefail
ROOT=$(git rev-parse --show-toplevel); cd "$ROOT"
export MSYS_NO_PATHCONV=1
VERSION=0.0.1-verify
NEXT=0.0.2-verify
ID=picus-verify
REGISTRY_PORT=${VERIFY_REGISTRY_PORT:-5999}

cleanup() {
  docker rm -fv $ID-a $ID-b $ID-registry >/dev/null 2>&1 || true
  docker network rm $ID-net $ID-offline >/dev/null 2>&1 || true
  # shellcheck disable=SC2046
  docker rmi $(docker images -q "127.0.0.1:$REGISTRY_PORT/*/*") picus/picus:$VERSION picus/picus:$NEXT >/dev/null 2>&1 || true
  rm -rf "$ROOT/dist/picus-$VERSION-"* "$ROOT/dist/picus-$NEXT-"*
}
trap cleanup EXIT
cleanup

say() { printf '\n=== %s ===\n' "$*"; }
in_a() { docker exec $ID-a sh -c "$1"; }
in_b() { docker exec $ID-b sh -c "$1"; }
must_fail() { if "$@"; then echo "expected a failure: $*"; exit 1; fi; }

say "build the release package and the offline bundle"
tools/release.sh "$VERSION" --bundle
tools/release.sh "$NEXT"
ARCH=$(docker info --format '{{.Architecture}}' | sed 's/x86_64/amd64/; s/aarch64/arm64/')
PKG=/dist/picus-$VERSION-linux-$ARCH
BUNDLE=/dist/picus-$VERSION-images-$ARCH.tar.gz
PKG_NEXT=/dist/picus-$NEXT-linux-$ARCH

machine() {  # machine <a|b> <network> [dockerd options]: one machine at a time, each runs a whole stack
  local name=$ID-$1 network=$2; shift 2
  docker run -d --privileged --name "$name" --network "$network" -e DOCKER_TLS_CERTDIR= -v "$ROOT/dist:/dist:ro" \
    docker:27-dind "$@" >/dev/null
  for _ in $(seq 1 60); do docker exec "$name" docker info >/dev/null 2>&1 && break; sleep 1; done
  docker exec "$name" docker info >/dev/null
}

say "start machine A and the registry"
docker network create $ID-net >/dev/null
docker run -d --name $ID-registry --network $ID-net -p "127.0.0.1:$REGISTRY_PORT:5000" registry:2 >/dev/null
machine a $ID-net --insecure-registry $ID-registry:5000

say "fill the registry (stands in for an internal mirror)"
docker load -q -i "$ROOT/dist/picus-$VERSION-linux-$ARCH/images/picus-$VERSION.tar.gz" >/dev/null
docker exec $ID-a sh -c "cd $PKG && PICUS_DB_PASSWORD=x GRAFANA_ADMIN_PASSWORD=x PICUS_VERSION=$VERSION docker compose -f compose.yaml -f compose.release.yaml config --images" |
  tr -d '\r' | while read -r image; do
    docker tag "$image" "127.0.0.1:$REGISTRY_PORT/$image"
    docker push -q "127.0.0.1:$REGISTRY_PORT/$image" >/dev/null
  done
docker tag picus/picus:$NEXT "127.0.0.1:$REGISTRY_PORT/picus/picus:$NEXT"
docker push -q "127.0.0.1:$REGISTRY_PORT/picus/picus:$NEXT" >/dev/null

INSTALL="sh $PKG/install.sh"
CTL="sh /opt/picus/install.sh"
psql_a() { in_a "cd /opt/picus && docker compose exec -T postgres psql -U picus -d picus -Atc \"$1\""; }

say "A: prerequisites say what is wrong (port taken)"
in_a "docker run -d --name squatter -p 5280:80 $ID-registry:5000/alpine:3.21 sleep 600 >/dev/null"
must_fail in_a "$INSTALL install --registry $ID-registry:5000 --data-dir /srv/picus-data --skip-checks"
in_a "docker rm -f squatter >/dev/null"

say "A: install from the registry into a data directory"
in_a "$INSTALL install --registry $ID-registry:5000 --data-dir /srv/picus-data --skip-checks"
in_a "test \"\$(stat -c %a /opt/picus/.env)\" = 600 && ls /srv/picus-data"
in_a "cp /opt/picus/.env /tmp/env.first"

say "A: install again changes nothing"
in_a "$INSTALL install --registry $ID-registry:5000 --data-dir /srv/picus-data --skip-checks"
in_a "cmp /opt/picus/.env /tmp/env.first"

say "A: status and login page"
in_a "$CTL status"
in_a "wget -q -O - http://127.0.0.1:5280/healthz && wget -q -O /dev/null http://127.0.0.1:5280/"
# install.sh waits for the platform; Grafana only has to be running by then, so give it a moment.
in_a "for _ in \$(seq 1 30); do wget -q -O /dev/null http://127.0.0.1:5281/api/health && exit 0; sleep 2; done; exit 1"

say "A: a custom alert rule reaches Prometheus (the platform can write the shared rules directory)"
# The platform answers 201 only after Prometheus has reloaded and reports the rule. The password is
# the product's documented first-run default, on an instance that exists for this check alone.
docker exec -i $ID-a sh -eu <<'EOS'
api=http://127.0.0.1:5280/api/v1
json='Content-Type: application/json'
cookie=$(wget -q -S -O /dev/null --header "$json" --post-data '{"username":"admin","password":"123456"}' "$api/auth/login" 2>&1 |
  sed -n 's/.*Set-Cookie: \(picus_session=[^;]*\).*/\1/p')
test -n "$cookie"
wget -q -O /dev/null --header "$json" --header "Cookie: $cookie" \
  --post-data '{"name":"VerifyInstallRule","expr":"vector(1) > 2","for":"1m","severity":"warning","summary":"verify"}' "$api/alert-rules"
cd /opt/picus
docker compose exec -T prometheus wget -q -O - http://127.0.0.1:9090/api/v1/rules | grep VerifyInstallRule > /dev/null
ls -ln /srv/picus-data/prometheus-rules
EOS

say "A: backup, then lose something, upgrade to the same version, restore"
psql_a "create table verify_marker as select 42 as n"
in_a "$CTL backup --to /srv/backups"
BACKUP=$(in_a "ls -d /srv/backups/picus-backup-*" | tr -d '\r' | head -1)
in_a "ls -l $BACKUP && test \"\$(stat -c %a $BACKUP/db.dump)\" = 600"
psql_a "drop table verify_marker"
in_a "$INSTALL upgrade --yes"
in_a "ls /opt/picus/previous /opt/picus/backups"
must_fail in_a "$CTL restore $BACKUP </dev/null"
in_a "$CTL restore $BACKUP --yes"
test "$(psql_a 'select n from verify_marker' | tr -d '\r')" = 42

say "A: upgrade to the next version, then go back the way a failed upgrade is told to"
in_a "sh $PKG_NEXT/install.sh upgrade --yes"
in_a "$CTL status" | grep "版本：$NEXT" >/dev/null
BEFORE_UPGRADE=$(in_a "ls -d /opt/picus/backups/picus-backup-*" | tr -d '\r' | tail -1)
in_a "sh /opt/picus/previous/install.sh upgrade --dir /opt/picus --yes"
in_a "$CTL restore $BEFORE_UPGRADE --yes"
in_a "$CTL status" | grep "版本：$VERSION" >/dev/null
test "$(psql_a 'select n from verify_marker' | tr -d '\r')" = 42

say "A: stop, start, logs"
in_a "$CTL stop && $CTL start && $CTL logs picus | tail -3"

say "A: uninstall keeps the data; installing again picks it up"
in_a "$CTL uninstall --yes"
in_a "test -f /opt/picus/.env && test -n \"\$(ls /srv/picus-data/postgres)\""
in_a "$INSTALL install --registry $ID-registry:5000 --data-dir /srv/picus-data --skip-checks"
test "$(psql_a 'select n from verify_marker' | tr -d '\r')" = 42

say "A: deleting data needs its own confirmation"
must_fail in_a "$CTL uninstall --yes --purge </dev/null"
in_a "$CTL uninstall --yes --purge --confirm-purge picus"
in_a "test ! -e /opt/picus/.env && test -z \"\$(ls -A /srv/picus-data 2>/dev/null)\" && test -d /opt/picus/backups && test -z \"\$(docker ps -aq)\""

say "B: no route out"
docker rm -fv $ID-a $ID-registry >/dev/null
docker network create --internal $ID-offline >/dev/null
machine b $ID-offline
must_fail in_b "wget -q -T 5 -O /dev/null http://registry-1.docker.io/v2/"
must_fail in_b "$INSTALL install --skip-checks"

say "B: install from the offline bundle"
in_b "$INSTALL install --bundle $BUNDLE --skip-checks"
in_b "$CTL status && wget -q -O - http://127.0.0.1:5280/healthz"
in_b "$CTL uninstall --yes --purge --confirm-purge picus"

say "B: without the bundled observability stack, on other ports"
in_b "$INSTALL install --bundle $BUNDLE --no-observability --port 18080 --project picus-lite --skip-checks"
in_b "$CTL status && wget -q -O - http://127.0.0.1:18080/healthz"
test "$(in_b 'docker ps --format "{{.Names}}" | wc -l' | tr -d '\r ')" = 2
in_b "$CTL uninstall --yes --purge --confirm-purge picus-lite"

say "all passed"
