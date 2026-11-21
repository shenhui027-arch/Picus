#!/bin/sh
# 用法：sh tools/verify-upgrade-offline.sh
# 只运行安装脚本，所有 Docker 调用均由本地替身处理。
set -eu
repo=$(cd "$(dirname "$0")/.." && pwd -P)
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

fail() {
  printf '失败：%s\n' "$*" >&2
  if [ -f "${output:-}" ]; then cat "$output" >&2; fi
  if [ -f "${VERIFY_LOG:-}" ]; then
    printf '%s\n' 'Docker 调用记录：' >&2
    cat "$VERIFY_LOG" >&2
  fi
  exit 1
}

(
  release_ge_source=$(sed -n '/^release_ge() {/,/^}/p' "$repo/deploy/install.sh")
  [ -n "$release_ge_source" ] || fail '安装脚本缺少 release_ge 函数'
  eval "$release_ge_source"
  while read -r expected a b; do
    actual=0
    release_ge "$a" "$b" || actual=$?
    [ "$actual" -eq "$expected" ] || fail "release_ge $a $b 返回 $actual，预期为 $expected"
  done <<'VERSIONS'
0 0.1.0 0.1.0-rc.1
1 0.1.0-rc.1 0.1.0
0 0.1.0-rc.10 0.1.0-rc.2
1 0.1.0-rc.2 0.1.0-rc.10
0 0.1.0-rc.1 0.1.0-beta
1 0.1.0-1 0.1.0-alpha
0 0.1.1 0.1.0
0 0.1.0-rc.1 0.1.0-rc.1
0 1.0.0 0.9.9
1 0.1.0-rc 0.1.0-rc.1
1 0.1.0-RC 0.1.0-rc
0 0.1.0-rc.1+first 0.1.0-rc.1+second
1 0.1.0-rc.9007199254740992 0.1.0-rc.9007199254740993
VERSIONS
)
printf '%s\n' '通过：发布版本按 SemVer 排序'

old_version=0.1.0
VERIFY_VERSION=0.1.1
VERIFY_REGISTRY=offline.invalid/
case $(uname -m) in
  x86_64 | amd64) VERIFY_ARCH=amd64 ;;
  aarch64 | arm64) VERIFY_ARCH=arm64 ;;
  *) VERIFY_ARCH=$(uname -m) ;;
esac
export VERIFY_VERSION VERIFY_REGISTRY VERIFY_ARCH
setup_package() {
  pkg=$work/picus-$VERIFY_VERSION-linux-$VERIFY_ARCH
  mkdir -p "$pkg/images"
  for file in install.sh application.template.yaml compose.yaml compose.release.yaml compose.external-observability.yaml compose.datadir.yaml; do
    cp "$repo/deploy/$file" "$pkg/"
  done
  cp -R "$repo/deploy/config" "$repo/deploy/catalog.d" "$pkg/"
  rm -rf "$pkg/config/rules/tests" "$pkg/config/rules/pack/src" "$pkg/config/dev"
  printf '%s\n' "$VERIFY_VERSION" > "$pkg/VERSION"
  printf '%s\n' "$VERIFY_VERSION" > "$pkg/EDGE_VERSION"
  printf '假镜像，仅供 docker load 替身读取\n' > "$pkg/images/picus-$VERIFY_VERSION.tar.gz"
  (cd "$pkg" && find . -type f ! -path ./SHA256SUMS -exec sha256sum {} \; > SHA256SUMS)
}
setup_package
mkdir "$work/bin"

cat > "$work/bin/docker" <<'DOCKER'
#!/bin/sh
set -eu
{
  printf 'docker'
  for arg do printf '\t%s' "$arg"; done
  printf '\n'
} >> "$VERIFY_LOG"
fail() { printf '假 Docker：%s\n' "$*" >&2; exit 1; }

case $1 in
  compose)
    shift
    while [ "$#" -gt 0 ]; do
      case $1 in
        --env-file) compose_env=$2; shift 2 ;;
        -p | -f) shift 2 ;;
        *) break ;;
      esac
    done
    case "$1 ${2:-}" in
      'config --services')
        printf '%s\n' picus-config picus postgres prometheus alertmanager-config alertmanager loki tempo-init tempo otel-collector grafana ;;
      'config --images')
        printf '%s\n' "${VERIFY_REGISTRY}picus/picus:$VERIFY_VERSION" "${VERIFY_REGISTRY}alpine:3.21" ;;
      'ps --status')
        printf '%s\n' picus postgres prometheus alertmanager loki tempo otel-collector grafana ;;
      'ps -aq') printf '%s\n' picus-id ;;
      'ps -q') printf '%s\n' postgres-id ;;
      'exec -T')
        case "$3 $4 ${5:-} ${6:-}" in
          'postgres sh -c pg_dump '*)
            printf '%s\n' pg_dump >> "$VERIFY_EVENTS"
            printf '%s\n' 'fake pg_dump' ;;
          'postgres sh -c pg_restore -l')
            cat > /dev/null
            printf '%s\n' 'pg_restore -l' >> "$VERIFY_EVENTS" ;;
          'postgres sh -c pg_restore '*_restore*)
            cat > /dev/null
            printf '%s\n' 'pg_restore picus_restore' >> "$VERIFY_EVENTS" ;;
          'postgres sh -c dropdb '*_restore*) printf '%s\n' 'dropdb picus_restore' >> "$VERIFY_EVENTS" ;;
          'postgres sh -c dropdb '*) printf '%s\n' 'dropdb picus' >> "$VERIFY_EVENTS" ;;
          'postgres sh -c createdb '*_restore*) printf '%s\n' 'createdb picus_restore' >> "$VERIFY_EVENTS" ;;
          'postgres sh -c psql '*'ALTER DATABASE '*) printf '%s\n' 'rename picus_restore picus' >> "$VERIFY_EVENTS" ;;
          'postgres sh -c psql '*)
            case $(cat) in
              *schema_lineage*)
                case $6 in
                  *_restore*)
                    printf '%s\n' 'lineage picus_restore' >> "$VERIFY_EVENTS"
                    printf '%s\n' "${VERIFY_RESTORE_LINEAGE:-ok}" ;;
                  *)
                    printf '%s\n' 'lineage picus' >> "$VERIFY_EVENTS"
                    printf '%s\n' "${VERIFY_LINEAGE:-ok}" ;;
                esac ;;
              *goose_db_version*)
                printf '%s\n' 'count rows' >> "$VERIFY_EVENTS"
                printf '%s\n' 'goose_db_version 1' ;;
              *) fail '未模拟的 psql 查询' ;;
            esac ;;
          'picus tar -C /data') printf '%s\n' 'fake /data tar' ;;
          'picus wget -q -O') ;;
          *) fail "未模拟的 exec：$*" ;;
        esac ;;
      'stop picus') printf '%s\n' 'stop picus' >> "$VERIFY_EVENTS" ;;
      'up --no-start' | 'up -d')
        grep -Fxq "DATA_ROOT='$VERIFY_DATA_ROOT'" "$compose_env" || fail "升级没有使用带数据目录的新配置"
        for dir in picus postgres prometheus prometheus-rules alertmanager-config alertmanager loki tempo grafana; do
          [ -d "$VERIFY_DATA_ROOT/$dir" ] || fail "$1 $2 前缺少数据目录 $VERIFY_DATA_ROOT/$dir"
        done
        printf '%s\n' "$1 $2" >> "$VERIFY_EVENTS" ;;
      *) fail "未模拟的 compose 调用：$*" ;;
    esac ;;
  run)
    shift
    while [ "$#" -gt 0 ]; do
      case $1 in
        --rm) shift ;;
        --network | --user | -v) shift 2 ;;
        *) break ;;
      esac
    done
    [ "$1" = "picus/picus:$VERIFY_VERSION" ] || fail "配置渲染没有使用新版本镜像：$1"
    shift
    case $* in
      "config compose-env --version $VERIFY_VERSION")
        printf '%s\n' 'config compose-env' >> "$VERIFY_EVENTS"
        cat "$VERIFY_NEXT_ENV" ;;
      'config get catalog.dir') printf '%s\n' /etc/picus/catalog.d ;;
      'catalog check') ;;
      *) fail "未模拟的平台命令：$*" ;;
    esac ;;
  image)
    case "$2 ${3:-} ${4:-}" in
      'inspect -f {{.Architecture}}') printf '%s\n' "$VERIFY_ARCH" ;;
      'inspect -f {{.Id}}')
        # The registry-named tag is the package's image once tagged, or an earlier build of the
        # same version left here (VERIFY_STALE_PREFIXED).
        case $5 in
          "${VERIFY_REGISTRY}picus/picus:$VERIFY_VERSION")
            if [ -f "$VERIFY_TAGGED" ]; then printf '%s\n' sha256:package
            elif [ -n "${VERIFY_STALE_PREFIXED:-}" ]; then printf '%s\n' sha256:stale
            else exit 1; fi ;;
          *) printf '%s\n' sha256:package ;;
        esac ;;
      "inspect ${VERIFY_REGISTRY}picus/picus:$VERIFY_VERSION ") [ -f "$VERIFY_TAGGED" ] || [ -n "${VERIFY_STALE_PREFIXED:-}" ] ;;
      'inspect '*) ;;
      *) fail "未模拟的镜像调用：$*" ;;
    esac ;;
  inspect)
    case "$2 $3 $4" in
      '-f {{.MountLabel}} picus-id') printf '%s\n' labels >> "$VERIFY_EVENTS" ;;
      '-f {{.State.Health.Status}} postgres-id') printf '%s\n' healthy ;;
      *) fail "未模拟的 inspect：$*" ;;
    esac ;;
  load)
    [ "$2" = -i ] && [ -s "$3" ] || fail "镜像包不存在：$*"
    printf '%s\n' load >> "$VERIFY_EVENTS" ;;
  tag) [ "$2 $3" = "picus/picus:$VERIFY_VERSION ${VERIFY_REGISTRY}picus/picus:$VERIFY_VERSION" ] &&
    : > "$VERIFY_TAGGED" || fail "镜像标签错误：$*" ;;
  info) printf '%s\n' "$VERIFY_ARCH" ;;
  *) fail "未模拟的 Docker 调用：$*" ;;
esac
DOCKER
chmod 755 "$work/bin/docker"
export PATH="$work/bin:$PATH"

write_env() {
  cat <<EOF
COMPOSE_FILE=compose.yaml:compose.release.yaml:compose.datadir.yaml
COMPOSE_PROJECT_NAME=picus-upgrade-offline
IMAGE_REGISTRY=$VERIFY_REGISTRY
IMAGE_TAG=$1
DATA_ROOT='$VERIFY_DATA_ROOT'
HTTP_PORT=127.0.0.1:5280
POSTGRES_USER=picus
POSTGRES_DB=picus
POSTGRES_PASSWORD=fake-password
EOF
}

setup_install() {  # setup_install <scenario name> <installed version>
  scenario=$work/$1
  install=$scenario/install
  output=$scenario/install.out
  VERIFY_DATA_ROOT=$scenario/data
  VERIFY_LOG=$scenario/docker.log
  VERIFY_EVENTS=$scenario/events
  VERIFY_NEXT_ENV=$scenario/rendered.env
  VERIFY_TAGGED=$scenario/tagged
  export VERIFY_DATA_ROOT VERIFY_LOG VERIFY_EVENTS VERIFY_NEXT_ENV VERIFY_TAGGED
  mkdir "$scenario"
  : > "$VERIFY_LOG"
  : > "$VERIFY_EVENTS"
  mkdir -m 700 "$install" "$VERIFY_DATA_ROOT"
  # Leave a required data directory missing so the upgrade must create it before Compose starts.
  for dir in picus postgres prometheus prometheus-rules alertmanager loki tempo grafana; do
    mkdir "$VERIFY_DATA_ROOT/$dir"
  done
  cp "$pkg/install.sh" "$pkg"/compose*.yaml "$install/"
  cp -R "$pkg/config" "$pkg/catalog.d" "$install/"
  # Make replacement by the package observable even in the same-version reinstall case.
  for file in "$install/install.sh" "$install"/compose*.yaml; do
    printf '\n%s\n' '# Existing installation' >> "$file"
  done
  printf '%s\n' "$2" > "$install/VERSION"
  write_env "$2" > "$install/.compose.env"
  write_env "$VERIFY_VERSION" > "$VERIFY_NEXT_ENV"
  cat > "$install/application.yaml" <<EOF
database:
  password: fake-password
deploy:
  project: picus-upgrade-offline
  registry: "$VERIFY_REGISTRY"
  data_dir: "$VERIFY_DATA_ROOT"
  ports:
    http: "127.0.0.1:5280"
  observability:
    bundled: true
EOF
}

assert_events() {
  events=$(cat "$VERIFY_EVENTS")
  [ "$events" = "$1" ] || fail "Docker 操作顺序不符：$events"
}

assert_unchanged() {
  diff -r "$scenario/before" "$install" >&2 || fail '拒绝后安装目录发生变化'
}

setup_install upgrade "$old_version"
if ! VERIFY_LINEAGE=ok sh "$pkg/install.sh" upgrade --dir "$install" --yes --wait-timeout 1 > "$output" 2>&1; then
  fail '升级失败'
fi
upgrade_events=$(printf '%s\n' 'lineage picus' load 'config compose-env' pg_dump 'up --no-start' labels 'up -d')
assert_events "$upgrade_events"
printf '%s\n' '通过：--data-dir 升级'

# An earlier build of the same version still tagged under the registry's name: the package's image must
# replace it, so the binary that checked the configuration is the one Compose starts.
setup_install upgrade-stale-tag "$old_version"
if ! VERIFY_LINEAGE=ok VERIFY_STALE_PREFIXED=1 sh "$pkg/install.sh" upgrade --dir "$install" --yes --wait-timeout 1 > "$output" 2>&1; then
  fail '本机留有同版本旧镜像标签时升级失败'
fi
[ -f "$VERIFY_TAGGED" ] || fail '升级没有把仓库名标签指向发布包里的镜像'
grep -Fq 'sha256:package' "$output" || fail '升级没有报告所用平台镜像的 ID'
printf '%s\n' '通过：本机同版本旧镜像标签被发布包镜像替换'

reject_upgrade() {  # reject_upgrade <scenario name> <installed version> <description>
  setup_install "$1" "$2"
  cp -R "$install" "$scenario/before"
  if VERIFY_LINEAGE=foreign sh "$pkg/install.sh" upgrade --dir "$install" --yes --wait-timeout 1 > "$output" 2>&1; then
    fail "$3 应拒绝旧开发库"
  fi
  grep -Fq '数据库不是 Picus v0.1.0 基线建立的' "$output" || fail "$3 缺少谱系拒绝说明"
  assert_unchanged
  assert_events 'lineage picus'
  printf '%s\n' "通过：$3 拒绝旧开发库"
}

reject_upgrade upgrade-foreign "$old_version" '升级'
reject_upgrade reinstall-foreign "$VERIFY_VERSION" '同版本重装'

restore_events="$(printf '%s\n' 'pg_restore -l' 'dropdb picus_restore' 'createdb picus_restore' \
  'pg_restore picus_restore' 'lineage picus_restore' 'dropdb picus_restore')"

reject_restore() {  # reject_restore <scenario name> <lineage of the backup> <expected message> <description>
  setup_install "$1" "$VERIFY_VERSION"
  mkdir "$scenario/backup"
  printf '%s\n' 'fake db.dump' > "$scenario/backup/db.dump"
  cp -R "$install" "$scenario/before"
  if VERIFY_RESTORE_LINEAGE=$2 sh "$install/install.sh" restore "$scenario/backup" --no-safety-backup --yes > "$output" 2>&1; then
    fail "恢复应拒绝$4"
  fi
  grep -Fq "$3" "$output" || fail "恢复缺少拒绝说明：$4"
  assert_unchanged
  assert_events "$restore_events"
  printf '%s\n' "通过：恢复拒绝$4并清理临时库"
}

reject_restore restore-foreign foreign '数据库不是 Picus v0.1.0 基线建立的' '旧开发库备份'
reject_restore restore-empty empty '备份里没有已初始化的 Picus 数据库' '空数据库备份'

# A rollback whose backup holds no Picus database is refused before the platform is stopped.
setup_install rollback-empty "$VERIFY_VERSION"
mkdir "$scenario/backup" "$install/previous"
printf '%s\n' 'fake db.dump' > "$scenario/backup/db.dump"
printf '%s\n' "$old_version" > "$scenario/backup/VERSION"
printf '%s\n' "$scenario/backup" > "$install/previous/BACKUP"
printf '%s\n' "$old_version" > "$install/previous/VERSION"
cp "$install/install.sh" "$install/application.yaml" "$install/.compose.env" "$install/previous/"
if VERIFY_RESTORE_LINEAGE=empty sh "$install/install.sh" rollback --yes > "$output" 2>&1; then
  fail '回退应拒绝空数据库备份'
fi
grep -Fq '备份里没有已初始化的 Picus 数据库' "$output" || fail '回退缺少拒绝说明：空数据库备份'
! grep -Fxq 'stop picus' "$VERIFY_EVENTS" || fail "回退在校验备份之前停了平台：$(cat "$VERIFY_EVENTS")"
[ "$(head -n 1 "$install/VERSION")" = "$VERIFY_VERSION" ] || fail '回退拒绝后安装版本发生变化'
printf '%s\n' '通过：回退拒绝空数据库备份且不停平台'

setup_install rollback-version "$VERIFY_VERSION"
backup_version=0.0.9
mkdir "$scenario/backup" "$install/previous"
printf '%s\n' 'fake db.dump' > "$scenario/backup/db.dump"
printf '%s\n' "$backup_version" > "$scenario/backup/VERSION"
printf '%s\n' "$scenario/backup" > "$install/previous/BACKUP"
printf '%s\n' "$old_version" > "$install/previous/VERSION"
cp "$install/install.sh" "$install/application.yaml" "$install/.compose.env" "$install/previous/"
cp -R "$install" "$scenario/before"
if sh "$install/install.sh" rollback --yes > "$output" 2>&1; then
  fail '回退应拒绝版本不符的备份'
fi
grep -F "$backup_version" "$output" | grep -Fq "$old_version" || fail '回退拒绝说明未列出备份和目标版本'
assert_unchanged
assert_events ''
printf '%s\n' '通过：回退拒绝版本不符的备份'

VERIFY_VERSION=0.1.0-rc.1
setup_package
setup_install downgrade-to-rc 0.1.0
printf '%s\n' 0.1.0 > "$install/EDGE_VERSION"
cp -R "$install" "$scenario/before"
cp -R "$VERIFY_DATA_ROOT" "$scenario/data-before"
if sh "$pkg/install.sh" upgrade --dir "$install" --yes --wait-timeout 1 > "$output" 2>&1; then
  fail '正式版升级到预发布版应被拒绝'
fi
grep -Fq 'upgrade 不做降级' "$output" || fail '缺少降级拒绝说明'
assert_unchanged
diff -r "$scenario/data-before" "$VERIFY_DATA_ROOT" >&2 || fail '拒绝降级后数据目录发生变化'
[ ! -s "$VERIFY_LOG" ] || fail '拒绝降级前调用了 Docker'
printf '%s\n' '通过：正式版拒绝降级到预发布版'

VERIFY_VERSION=0.1.0
setup_package
setup_install upgrade-from-rc 0.1.0-rc.1
printf '%s\n' 0.1.0-rc.1 > "$install/EDGE_VERSION"
if ! VERIFY_LINEAGE=ok sh "$pkg/install.sh" upgrade --dir "$install" --yes --wait-timeout 1 > "$output" 2>&1; then
  fail '预发布版升级到正式版失败'
fi
assert_events "$upgrade_events"
[ "$(cat "$install/VERSION")" = "$VERIFY_VERSION" ] || fail '安装版本未更新为正式版'
grep -Fq '本包推荐 Edge 0.1.0，Edge 需单独升级' "$output" || fail '缺少 Edge 正式版升级提示'
printf '%s\n' '通过：预发布版升级到正式版'
