#!/usr/bin/env bash
# End-to-end check of deploy/install.sh on a stand-in for a clean Linux machine: a docker-in-docker
# container (Alpine, busybox sh) with its own daemon, images, volumes and ports. Nothing is started
# on this machine's own daemon except one machine at a time, a throwaway registry and a private network.
#   A (registry as an internal mirror, own data directory, root):
#     refusals (port taken, damaged package, foreign or writable install directory) -> install with a
#     polluted environment -> again -> status -> apply (a changed value, a mistyped key) -> custom alert rule
#     -> backup --keep -> damaged backup
#     -> upgrade (same version) -> restore -> upgrade to a version with one more migration -> rollback
#     -> stop/start/logs -> uninstall -> install over kept data -> purge
#     -> full restore onto the emptied machine (site catalog entry, custom skill, database)
#   B (no route out): install from the offline bundle, then as an unprivileged member of the docker
#     group without the bundled observability stack
# Limits: nested Docker is not a systemd host; no firewall, SELinux or real disks are involved.
# While it builds the second version it puts one migration into the source tree and removes it again.
# Usage: tools/verify-install.sh        (not part of the gate: it takes a quarter of an hour)
set -euo pipefail
ROOT=$(git rev-parse --show-toplevel); cd "$ROOT"
export MSYS_NO_PATHCONV=1
VERSION=0.0.1-verify
NEXT=0.0.2-verify
ID=picus-verify
REGISTRY_PORT=${VERIFY_REGISTRY_PORT:-5999}
MIGRATION=server/internal/store/migrations/20991231000000_verify_install.sql
VERIFY_WORK=""

cleanup() {
  rm -f "$ROOT/$MIGRATION"
  docker rm -fv $ID-a $ID-b $ID-registry >/dev/null 2>&1 || true
  docker network rm $ID-net $ID-offline >/dev/null 2>&1 || true
  # shellcheck disable=SC2046
  docker rmi $(docker images -q "127.0.0.1:$REGISTRY_PORT/*/*") picus/picus:$VERSION picus/picus:$NEXT >/dev/null 2>&1 || true
  [ -z "$VERIFY_WORK" ] || rm -rf "$VERIFY_WORK"
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM
cleanup
mkdir -p "$ROOT/dist"
VERIFY_WORK=$(mktemp -d "$ROOT/dist/.picus-verify.XXXXXX")
export PICUS_EDGE_RECORD="$VERIFY_WORK/release.json"
export PICUS_EDGE_DIST="$VERIFY_WORK/dist"
cp deploy/edge/release.json "$PICUS_EDGE_RECORD"

say() { printf '\n=== %s ===\n' "$*"; }
in_a() { docker exec $ID-a sh -c "$1"; }
in_b() { docker exec $ID-b sh -c "$1"; }
must_fail() { if "$@"; then echo "expected a failure: $*"; exit 1; fi; }

say "build two release packages (the second has one more migration) and the offline bundle"
# Without path conversion the Windows docker client cannot open the image file release.sh loads.
env -u MSYS_NO_PATHCONV tools/release.sh "$VERSION" --bundle --allow-dirty
printf -- '-- +goose Up\nCREATE TABLE verify_install_next (id INT);\n\n-- +goose Down\nDROP TABLE verify_install_next;\n' > "$MIGRATION"
env -u MSYS_NO_PATHCONV tools/release.sh "$NEXT" --allow-dirty
rm -f "$MIGRATION"
ARCH=$(docker info --format '{{.Architecture}}' | sed 's/x86_64/amd64/; s/aarch64/arm64/')
PKG=/dist/picus-$VERSION-linux-$ARCH
BUNDLE=/dist/picus-$VERSION-images-$ARCH.tar.gz
PKG_NEXT=/dist/picus-$NEXT-linux-$ARCH
test -f "$PICUS_EDGE_DIST/${PKG##*/}/SHA256SUMS"
test -f "$PICUS_EDGE_DIST/${BUNDLE##*/}.sha256"

machine() {  # machine <a|b> <network> [dockerd options]: one machine at a time, each runs a whole stack
  local name=$ID-$1 network=$2; shift 2
  docker run -d --privileged --name "$name" --network "$network" -e DOCKER_TLS_CERTDIR= -v "$PICUS_EDGE_DIST:/dist:ro" \
    docker:27-dind "$@" >/dev/null
  for _ in $(seq 1 60); do docker exec "$name" docker info >/dev/null 2>&1 && break; sleep 1; done
  docker exec "$name" docker info >/dev/null
}

say "start machine A and the registry"
docker network create $ID-net >/dev/null
docker run -d --name $ID-registry --network $ID-net -p "127.0.0.1:$REGISTRY_PORT:5000" registry:2 >/dev/null
machine a $ID-net --insecure-registry $ID-registry:5000

say "fill the registry with the third-party images (stands in for an internal mirror)"
docker exec $ID-a sh -c "cd $PKG && POSTGRES_PASSWORD=x GRAFANA_ADMIN_PASSWORD=x IMAGE_TAG=$VERSION docker compose -f compose.yaml -f compose.release.yaml config --images" |
  tr -d '\r' | grep -v '^picus/picus:' | while read -r image; do
    docker tag "$image" "127.0.0.1:$REGISTRY_PORT/$image"
    docker push -q "127.0.0.1:$REGISTRY_PORT/$image" >/dev/null
  done

OPTIONS="--registry $ID-registry:5000 --data-dir /srv/picus-data --grafana-port 127.0.0.1:5281"
INSTALL="sh $PKG/install.sh install $OPTIONS"
CTL="sh /opt/picus/install.sh"
psql_a() { in_a "docker exec postgres psql -U picus -d picus -Atc \"$1\"" | tr -d '\r'; }

say "A: refusals before anything is touched"
in_a "docker run -d --name squatter -p 5280:80 $ID-registry:5000/alpine:3.21 sleep 600 >/dev/null"
must_fail in_a "$INSTALL"
in_a "docker rm -f squatter >/dev/null"
in_a "cp -R $PKG /tmp/damaged && echo >> /tmp/damaged/compose.yaml"
must_fail in_a "sh /tmp/damaged/install.sh install $OPTIONS"
in_a "mkdir /tmp/foreign && touch /tmp/foreign/somebody-elses-file && mkdir -m 777 /tmp/writable"
must_fail in_a "$INSTALL --dir /tmp/foreign"
must_fail in_a "$INSTALL --dir /tmp/writable"
in_a "test ! -e /opt/picus/application.yaml && test -z \"\$(docker ps -aq)\""

say "A: install; what the caller's shell exports must not override application.yaml"
in_a "POSTGRES_PASSWORD=x GRAFANA_ADMIN_PASSWORD=x IMAGE_TAG=9.9.9 HTTP_PORT=1 COMPOSE_PROJECT_NAME=intruder COMPOSE_FILE=nowhere.yaml $INSTALL"
in_a "test \"\$(stat -c %a /opt/picus/application.yaml)\" = 600 && test \"\$(stat -c %a /srv/picus-data)\" = 700 && ls /srv/picus-data"
in_a "test \"\$(docker inspect -f '{{range .Config.Env}}{{println .}}{{end}}' postgres | sed -n 's/^POSTGRES_PASSWORD=//p')\" = \"\$(sed -n 's/^  password: \"\\(.*\\)\"\$/\\1/p' /opt/picus/application.yaml)\""
# The platform reads its own private copy; no setting reaches it through the environment.
in_a "docker exec picus cat /etc/picus/application.yaml | cmp - /opt/picus/application.yaml"
in_a "test \"\$(docker exec picus stat -c '%U %a' /etc/picus/application.yaml)\" = 'picus 600'"
in_a "! docker inspect -f '{{range .Config.Env}}{{println .}}{{end}}' picus | grep -q '^PICUS_'"
in_a "cp /opt/picus/application.yaml /tmp/config.first"

say "A: install again changes nothing, and keeps an edited config"
in_a "echo '# site edit' >> /opt/picus/config/prometheus.yml"
in_a "$INSTALL"
in_a "cmp /opt/picus/application.yaml /tmp/config.first && grep -q 'site edit' /opt/picus/config/prometheus.yml"

say "A: apply a changed value; a mistyped key is refused and changes nothing"
in_a "sed -i 's/^  site_name: .*/  site_name: verify-site/' /opt/picus/application.yaml && $CTL apply"
in_a "wget -q -O - http://127.0.0.1:5280/api/v1/system/public | grep -q verify-site"
in_a "cp /opt/picus/.compose.env /tmp/compose.env.before && printf 'sever:\\n  site_name: x\\n' >> /opt/picus/application.yaml"
must_fail in_a "$CTL apply"
in_a "cmp /opt/picus/.compose.env /tmp/compose.env.before && cp /tmp/config.first /opt/picus/application.yaml && $CTL apply"

say "A: status and login page"
in_a "$CTL status"
in_a "wget -q -O - http://127.0.0.1:5280/healthz && wget -q -O /dev/null http://127.0.0.1:5280/"
# install.sh waits for the platform; Grafana only has to be running by then, so give it a moment.
in_a "for _ in \$(seq 1 30); do wget -q -O /dev/null http://127.0.0.1:5281/api/health && exit 0; sleep 2; done; exit 1"
in_a "docker port grafana" | grep '127.0.0.1:5281' >/dev/null

say "A: a custom alert rule reaches Prometheus (the platform can write the shared rules directory)"
# A console save writes the rule into catalog.d and answers only after Prometheus has reloaded and
# reports it. The password is the product's documented first-run default, on an instance that exists
# for this check alone.
docker exec -i $ID-a sh -eu <<'EOS'
api=http://127.0.0.1:5280/api/v1
json='Content-Type: application/json'
cookie=$(wget -q -S -O /dev/null --header "$json" --post-data '{"username":"admin","password":"123456"}' "$api/auth/login" 2>&1 |
  sed -n 's/.*Set-Cookie: \(picus_session=[^;]*\).*/\1/p')
test -n "$cookie"
wget -q -O /dev/null --header "$json" --header "Cookie: $cookie" \
  --post-data '{"items":[{"key":"VerifyInstallRule","value":{"name":"VerifyInstallRule","expr":"vector(1) > 2","for":"1m","severity":"warning","summary":"verify"}}],"base_versions":{"VerifyInstallRule":0}}' \
  "$api/catalog/alert-rules/batch"
test -f /opt/picus/catalog.d/alert-rules/ui/VerifyInstallRule.yaml
docker exec prometheus wget -q -O - http://127.0.0.1:9090/api/v1/rules | grep VerifyInstallRule > /dev/null
ls -ln /srv/picus-data/prometheus-rules
EOS

say "A: a site catalog entry and a custom skill, for the full restore at the end"
in_a "printf '%s\n' '- id: zombie_processes' '  enabled: false' > /opt/picus/catalog.d/host-checks/verify.yaml && $CTL catalog-check"
in_a "mkdir -p /srv/picus-data/picus/skills/verify-skill && printf '%s\n' '---' 'name: verify-skill' \
  'description: 服务错误率升高时，确定受影响的接口和起止时间。' '---' '## 步骤' '1. 检查接口错误率' \
  > /srv/picus-data/picus/skills/verify-skill/SKILL.md && chown -R 10001 /srv/picus-data/picus/skills"

say "A: backup keeps the newest ones only"
psql_a "create table verify_marker as select 42 as n"
in_a "$CTL backup --to /srv/backups && sleep 2 && $CTL backup --to /srv/backups --keep 1"
BACKUP=$(in_a "ls -d /srv/backups/picus-backup-*" | tr -d '\r')
test "$(printf '%s\n' "$BACKUP" | wc -l)" -eq 1
in_a "ls -l $BACKUP && test \"\$(stat -c %a $BACKUP/db.dump)\" = 600"
psql_a "update verify_marker set n = 43"

say "A: a damaged backup leaves the database as it is"
in_a "cp -R $BACKUP /tmp/cut && head -c 3000 $BACKUP/db.dump > /tmp/cut/db.dump"
must_fail in_a "$CTL restore /tmp/cut --yes --no-safety-backup"
test "$(psql_a 'select n from verify_marker')" = 43
in_a "wget -q -O /dev/null http://127.0.0.1:5280/healthz"

say "A: upgrade to the same version sets the edited config aside"
in_a "sh $PKG/install.sh upgrade --yes"
in_a "ls /opt/picus/previous /opt/picus/backups && grep -q 'site edit' /opt/picus/config.bak-*/prometheus.yml && ! grep -q 'site edit' /opt/picus/config/prometheus.yml"

say "A: restore asks first, then brings the data back"
must_fail in_a "$CTL restore $BACKUP </dev/null"
in_a "$CTL restore $BACKUP --yes"
test "$(psql_a 'select n from verify_marker')" = 42

say "A: upgrade to the next version, which migrates the database"
in_a "sh $PKG_NEXT/install.sh upgrade --yes"
in_a "$CTL status" | grep "版本：$NEXT" >/dev/null
test "$(psql_a "select to_regclass('public.verify_install_next') is not null")" = t
psql_a "update verify_marker set n = 44"
in_a "cp -R /opt/picus/previous/catalog.d /tmp/catalog.before"
in_a "printf '%s\n' '- id: zombie_processes' '  enabled: true' > /opt/picus/catalog.d/host-checks/verify-after-upgrade.yaml"
must_fail in_a "sh $PKG/install.sh upgrade --yes"

say "A: rollback restores the database from before the upgrade, then starts the old version"
must_fail in_a "$CTL rollback </dev/null"
in_a "$CTL rollback --yes"
in_a "$CTL status" | grep "版本：$VERSION" >/dev/null
test "$(psql_a "select to_regclass('public.verify_install_next') is not null")" = f
test "$(psql_a 'select n from verify_marker')" = 42
in_a "diff -r /tmp/catalog.before /opt/picus/catalog.d && ls /opt/picus/catalog.d.bak-*/host-checks/verify-after-upgrade.yaml"
in_a "test ! -e /opt/picus/previous"
must_fail in_a "$CTL rollback --yes"

say "A: stop, start, logs"
in_a "$CTL stop && $CTL start && $CTL logs picus | tail -3"

say "A: uninstall keeps the data; installing again picks it up"
in_a "$CTL uninstall --yes"
in_a "test -f /opt/picus/application.yaml && test -n \"\$(ls /srv/picus-data/postgres)\""
in_a "$INSTALL"
test "$(psql_a 'select n from verify_marker')" = 42

say "A: deleting data needs its own confirmation"
must_fail in_a "$CTL uninstall --yes --purge </dev/null"
in_a "$CTL uninstall --yes --purge --confirm-purge picus"
in_a "test ! -e /opt/picus/application.yaml && test -z \"\$(ls -A /srv/picus-data 2>/dev/null)\" && test -d /opt/picus/backups && test -z \"\$(docker ps -aq)\""

say "A: full restore onto the emptied machine: the backup's application.yaml, the same version, restore --full"
in_a "install -m 600 $BACKUP/application.yaml /opt/picus/application.yaml && $INSTALL"
in_a "test ! -e /opt/picus/catalog.d/host-checks/verify.yaml && test ! -e /srv/picus-data/picus/skills/verify-skill"
in_a "$CTL restore $BACKUP --full --yes > /tmp/full.out 2>&1 || { cat /tmp/full.out; exit 1; }; cat /tmp/full.out"
test "$(psql_a 'select n from verify_marker')" = 42
in_a "test -f /opt/picus/catalog.d/host-checks/verify.yaml && test -f /srv/picus-data/picus/skills/verify-skill/SKILL.md"
in_a "grep -q '技能：备份里有 1 个自定义技能，平台可用 1 个' /tmp/full.out && grep -q '验证通过' /tmp/full.out"
in_a "grep -q '\[通过\] 通知路由：内置 Alertmanager 运行中的路由与通知策略一致' /tmp/full.out"

say "B: no route out"
docker rm -fv $ID-a $ID-registry >/dev/null
docker network create --internal $ID-offline >/dev/null
machine b $ID-offline
must_fail in_b "wget -q -T 5 -O /dev/null http://registry-1.docker.io/v2/"
must_fail in_b "sh $PKG/install.sh install --skip-checks"

say "B: install from the offline bundle"
in_b "sh $PKG/install.sh install --bundle $BUNDLE --skip-checks"
in_b "$CTL status && wget -q -O - http://127.0.0.1:5280/healthz"
in_b "$CTL uninstall --yes --purge --confirm-purge picus"

say "B: as a member of the docker group, without the bundled observability stack, on another port"
in_b "addgroup docker 2>/dev/null; adduser -D -G docker op && chgrp docker /var/run/docker.sock && chmod 660 /var/run/docker.sock"
OP="sh /home/op/picus/install.sh"
in_b "su op -c 'sh $PKG/install.sh install --dir /home/op/picus --bundle $BUNDLE --no-observability --port 18080 --project picus-lite --skip-checks'"
in_b "su op -c '$OP status' && wget -q -O - http://127.0.0.1:18080/healthz"
test "$(in_b 'docker ps --format "{{.Names}}" | wc -l' | tr -d '\r ')" = 2
say "B: the non-root installer can back up and upgrade with Picus-owned UI files"
docker exec -i $ID-b sh -eu <<'EOS'
api=http://127.0.0.1:18080/api/v1
json='Content-Type: application/json'
cookie=$(wget -q -S -O /dev/null --header "$json" --post-data '{"username":"admin","password":"123456"}' "$api/auth/login" 2>&1 |
  sed -n 's/.*Set-Cookie: \(picus_session=[^;]*\).*/\1/p')
test -n "$cookie"
wget -q -O /dev/null --header "$json" --header "Cookie: $cookie" \
  --post-data '{"items":[{"key":"verify-permissions","value":{"name":"verify-permissions","host_rules":["VerifyPermissions"]}}]}' "$api/catalog/fusion/batch"
catalog=/home/op/picus/catalog.d
test "$(stat -c %U "$catalog/fusion")" = op
test "$(stat -c %u "$catalog/fusion/ui/verify-permissions.yaml")" = 10001
EOS
in_b "su op -c '$OP backup --to /home/op/catalog-backups' && test \"\$(stat -c %U /home/op/picus/application.yaml)\" = op"
in_b "test -f /home/op/catalog-backups/picus-backup-*/catalog.d/fusion/ui/verify-permissions.yaml"
in_b "su op -c 'sh $PKG/install.sh upgrade --dir /home/op/picus --yes'"
in_b "test -f /home/op/picus/backups/picus-backup-*/catalog.d/fusion/ui/verify-permissions.yaml && test \"\$(stat -c %U /home/op/picus/catalog.d/README.md)\" = op"
in_b "su op -c 'test -r /home/op/picus/catalog.d/fusion/ui/verify-permissions.yaml'"
in_b "su op -c '$OP uninstall --yes --purge --confirm-purge picus-lite'"

say "all passed"
