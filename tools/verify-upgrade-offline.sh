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
# Images: $VERIFY_IMAGES/ids lists the image IDs present, tags/<name> holds the ID a tag points to and
# container the ID the picus container was created from (no file: no container).
tag_file() { printf '%s/tags/%s' "$VERIFY_IMAGES" "$(printf '%s' "$1" | tr '/:' '__')"; }
resolve() {
  case $1 in
    sha256:*) grep -Fxq "$1" "$VERIFY_IMAGES/ids" && printf '%s\n' "$1" ;;
    *) [ -f "$(tag_file "$1")" ] && cat "$(tag_file "$1")" ;;
  esac
}
set_tag() { printf '%s\n' "$2" > "$(tag_file "$1")"; grep -Fxq "$2" "$VERIFY_IMAGES/ids" || printf '%s\n' "$2" >> "$VERIFY_IMAGES/ids"; }
env_value() { sed -n "s/^$1=//p" "$compose_env" | tail -n 1 | tr -d "'\""; }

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
      'version --short') printf '%s\n' 2.30.0 ;;
      'config --services')
        printf '%s\n' picus-config picus postgres prometheus alertmanager-config alertmanager loki tempo-init tempo otel-collector grafana ;;
      'config --images')
        printf '%s\n' "${VERIFY_REGISTRY}picus/picus:$VERIFY_VERSION" "${VERIFY_REGISTRY}alpine:3.21" ;;
      'ps --status')
        printf '%s\n' picus postgres prometheus alertmanager loki tempo otel-collector grafana ;;
      'ps -aq') [ ! -f "$VERIFY_IMAGES/container" ] || printf '%s\n' picus-id ;;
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
      'run --rm')
        case $* in
          *'--entrypoint tar picus -C /data -xf -')
            cat > /dev/null
            printf '%s\n' 'restore /data' >> "$VERIFY_EVENTS" ;;
          *) fail "未模拟的 compose run：$*" ;;
        esac ;;
      'up --no-start' | 'up -d')
        grep -Fxq "DATA_ROOT='$VERIFY_DATA_ROOT'" "$compose_env" || fail "升级没有使用带数据目录的新配置"
        for dir in picus postgres prometheus prometheus-rules alertmanager-config alertmanager loki tempo grafana; do
          [ -d "$VERIFY_DATA_ROOT/$dir" ] || fail "$1 $2 前缺少数据目录 $VERIFY_DATA_ROOT/$dir"
        done
        printf '%s\n' "$1 $2" >> "$VERIFY_EVENTS"
        if [ "$2" = -d ] && [ -n "${VERIFY_LOKI_AT_START:-}" ]; then
          cp "${compose_env%/*}/config/loki.yaml" "$VERIFY_LOKI_AT_START"
        fi
        # Compose creates the picus container from the image its tag names, unless the test makes it keep
        # the running one.
        if [ "$2" = -d ] && [ -z "${VERIFY_KEEP_CONTAINER:-}" ]; then
          ref="$(env_value IMAGE_REGISTRY)picus/picus:$(env_value IMAGE_TAG)"
          resolve "$ref" > "$VERIFY_IMAGES/container" || fail "compose 要启动的镜像 $ref 不存在"
        fi ;;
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
      'inspect -f {{.Id}}') resolve "$5" ;;
      'inspect '*)
        # Platform images are looked up in the store; every other image is present.
        case $3 in
          sha256:* | picus/picus:* | */picus/picus:*) resolve "$3" > /dev/null ;;
        esac ;;
      *) fail "未模拟的镜像调用：$*" ;;
    esac ;;
  inspect)
    case "$2 $3 $4" in
      '-f {{.MountLabel}} picus-id') printf '%s\n' labels >> "$VERIFY_EVENTS" ;;
      '-f {{.Image}} picus-id') cat "$VERIFY_IMAGES/container" ;;
      '-f {{.State.Health.Status}} postgres-id') printf '%s\n' healthy ;;
      *) fail "未模拟的 inspect：$*" ;;
    esac ;;
  load)
    [ "$2" = -i ] && [ -s "$3" ] || fail "镜像包不存在：$*"
    set_tag "picus/picus:$VERIFY_VERSION" "${VERIFY_PACKAGE_ID:-sha256:package}"
    printf '%s\n' load >> "$VERIFY_EVENTS" ;;
  tag)
    [ "$#" -eq 3 ] || fail "镜像标签参数错误：$*"
    id=$(resolve "$2") || fail "要打标签的镜像不存在：$2"
    set_tag "$3" "$id" ;;
  info)
    case $* in
      *ServerVersion*) printf '%s\n' '27.3.1 /var/lib/docker' ;;
      *) printf '%s\n' "$VERIFY_ARCH" ;;
    esac ;;
  ps) ;;
  volume)
    [ "$2" = inspect ] || fail "未模拟的卷调用：$*"
    printf '%s\n' "${VERIFY_VOLUMES:-}" | grep -Fxq "$3" ;;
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
  VERIFY_IMAGES=$scenario/images
  export VERIFY_DATA_ROOT VERIFY_LOG VERIFY_EVENTS VERIFY_NEXT_ENV VERIFY_IMAGES
  mkdir "$scenario"
  # The installed version runs from its own build, tagged under both names.
  mkdir -p "$VERIFY_IMAGES/tags"
  printf '%s\n' sha256:installed > "$VERIFY_IMAGES/ids"
  printf '%s\n' sha256:installed > "$VERIFY_IMAGES/container"
  printf '%s\n' sha256:installed > "$VERIFY_IMAGES/tags/picus_picus_$2"
  printf '%s\n' sha256:installed > "$VERIFY_IMAGES/tags/$(printf '%s' "$VERIFY_REGISTRY" | tr '/:' '__')picus_picus_$2"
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

tag_id() {  # tag_id <tag>: the image ID the fake store has for it
  cat "$VERIFY_IMAGES/tags/$(printf '%s' "$1" | tr '/:' '__')" 2> /dev/null || true
}

assert_tags() {  # assert_tags <version> <image ID>: both names of the version point at that image
  for t in "picus/picus:$1" "${VERIFY_REGISTRY}picus/picus:$1"; do
    [ "$(tag_id "$t")" = "$2" ] || fail "标签 $t 指向 $(tag_id "$t")，预期为 $2"
  done
}

setup_install upgrade "$old_version"
sed -e 's/retention_period: 168h/retention_period: "720h" # Site retention/' \
  -e 's/retention_enabled: true/retention_enabled: false/' \
  -e 's|working_directory: /loki/compactor|working_directory: /loki/site-compactor|' \
  "$pkg/config/loki.yaml" > "$install/config/loki.yaml"
if ! VERIFY_LINEAGE=ok VERIFY_LOKI_AT_START="$scenario/loki-at-start.yaml" \
  sh "$pkg/install.sh" upgrade --dir "$install" --yes --wait-timeout 1 > "$output" 2>&1; then
  fail '升级失败'
fi
upgrade_events=$(printf '%s\n' 'lineage picus' load 'config compose-env' pg_dump 'up --no-start' labels 'up -d')
assert_events "$upgrade_events"
sed -e 's/retention_period: 168h/retention_period: 720h/' -e 's/retention_enabled: true/retention_enabled: false/' \
  "$pkg/config/loki.yaml" > "$scenario/loki-expected.yaml"
diff -u "$scenario/loki-expected.yaml" "$scenario/loki-at-start.yaml" || fail '启动前应只迁移 Loki 的 720h 保留期和清理开关'
diff -u "$scenario/loki-expected.yaml" "$install/config/loki.yaml" || fail '升级后 Loki 配置与启动时不一致'
printf '%s\n' '通过：--data-dir 升级在启动前保留 Loki 的 720h 保留期和清理开关'

setup_install upgrade-retention-only "$old_version"
sed 's/retention_period: 168h/retention_period: 720h/' "$pkg/config/loki.yaml" > "$install/config/loki.yaml"
if ! VERIFY_LINEAGE=ok sh "$pkg/install.sh" upgrade --dir "$install" --yes --wait-timeout 1 > "$output" 2>&1; then
  fail '只调整 Loki 保留期时升级失败'
fi
grep -Fxq '  retention_period: 720h' "$install/config/loki.yaml" || fail '升级后应保留 Loki 的 720h 保留期'
for backup in "$install"/config.bak-*; do
  [ ! -e "$backup" ] || fail '只调整 Loki 保留期时不应另存 config.bak-*'
done
! grep -Fq '对照副本重新应用' "$output" || fail '只调整 Loki 保留期时不应提示重新应用配置'
printf '%s\n' '通过：只调整 Loki 保留期时升级无需另存配置副本'

setup_install upgrade-partial-loki "$old_version"
sed -e '/^  retention_period:/d' -e 's/retention_enabled: true/retention_enabled: false/' \
  "$pkg/config/loki.yaml" > "$install/config/loki.yaml"
if ! VERIFY_LINEAGE=ok VERIFY_LOKI_AT_START="$scenario/loki-at-start.yaml" \
  sh "$pkg/install.sh" upgrade --dir "$install" --yes --wait-timeout 1 > "$output" 2>&1; then
  fail '旧配置缺少 Loki 保留期时升级失败'
fi
sed 's/retention_enabled: true/retention_enabled: false/' "$pkg/config/loki.yaml" > "$scenario/loki-expected.yaml"
diff -u "$scenario/loki-expected.yaml" "$scenario/loki-at-start.yaml" || fail '缺少 Loki 保留期时应使用包内取值并保留清理开关'
grep -Fq '未能迁移 Loki 的 limits_config.retention_period，' "$output" || fail '升级结尾缺少保留期迁移提示'
printf '%s\n' '通过：缺失的 Loki 保留期沿用包内取值，其余设置照常迁移'

setup_install upgrade-no-loki "$old_version"
rm "$install/config/loki.yaml"
if ! VERIFY_LINEAGE=ok VERIFY_LOKI_AT_START="$scenario/loki-at-start.yaml" \
  sh "$pkg/install.sh" upgrade --dir "$install" --yes --wait-timeout 1 > "$output" 2>&1; then
  fail '旧安装没有 loki.yaml 时升级失败'
fi
grep -Fq 'Loki 将启用 7 天日志保留，更早的日志会在首次清理时删除；如需更长，先修改安装包里的 config/loki.yaml 再执行升级' "$output" ||
  fail '旧安装没有 loki.yaml 时 --yes 升级仍应提示默认保留规则'
diff -u "$pkg/config/loki.yaml" "$scenario/loki-at-start.yaml" || fail '旧安装没有 loki.yaml 时应使用包内配置'
printf '%s\n' '通过：没有 loki.yaml 的旧安装在 --yes 升级时仍提示 7 天保留规则'

# An earlier build of the same version still tagged under the registry's name: the package's image must
# replace it, so the binary that checked the configuration is the one Compose starts.
setup_install upgrade-stale-tag "$old_version"
printf '%s\n' sha256:stale > "$VERIFY_IMAGES/tags/$(printf '%s' "${VERIFY_REGISTRY}picus/picus:$VERIFY_VERSION" | tr '/:' '__')"
printf '%s\n' sha256:stale >> "$VERIFY_IMAGES/ids"
if ! VERIFY_LINEAGE=ok sh "$pkg/install.sh" upgrade --dir "$install" --yes --wait-timeout 1 > "$output" 2>&1; then
  fail '本机留有同版本旧镜像标签时升级失败'
fi
[ "$(tag_id "${VERIFY_REGISTRY}picus/picus:$VERIFY_VERSION")" = sha256:package ] || fail '升级没有把仓库名标签指向发布包里的镜像'
grep -Fq 'sha256:package' "$output" || fail '升级没有报告所用平台镜像的 ID'
printf '%s\n' '通过：本机同版本旧镜像标签被发布包镜像替换'

# A reinstall of the same version with another build is refused before anything changes: the tags go back to
# the installed build, so a later rollback could still tell the two apart.
setup_install reinstall-other-build "$VERIFY_VERSION"
cp -R "$install" "$scenario/before"
if VERIFY_LINEAGE=ok sh "$pkg/install.sh" upgrade --dir "$install" --yes --wait-timeout 1 > "$output" 2>&1; then
  fail '同版本、不同镜像的重装应被拒绝'
fi
grep -Fq "同版本 $VERIFY_VERSION 的这次构建（sha256:package）与已安装的（sha256:installed）不同" "$output" ||
  fail '同版本不同镜像的拒绝缺少说明'
grep -Fq '请用新的版本号' "$output" || fail '同版本不同镜像的拒绝没有给出处理办法'
assert_unchanged
assert_tags "$VERIFY_VERSION" sha256:installed
assert_events "$(printf '%s\n' 'lineage picus' load)"
printf '%s\n' '通过：同版本、不同镜像的重装在改动之前被拒绝，标签改回已安装的构建'

setup_install reinstall-same-build "$VERIFY_VERSION"
if ! VERIFY_LINEAGE=ok VERIFY_PACKAGE_ID=sha256:installed sh "$pkg/install.sh" upgrade --dir "$install" --yes --wait-timeout 1 > "$output" 2>&1; then
  fail '同版本、同一镜像的重装失败'
fi
assert_events "$upgrade_events"
[ "$(cat "$install/previous/IMAGE_ID")" = sha256:installed ] || fail '重装没有在 previous/ 记下运行中的镜像 ID'
assert_tags "$VERIFY_VERSION" sha256:installed
printf '%s\n' '通过：同版本、同一镜像的重装照常完成'

upgrade_then() {  # upgrade_then <scenario name>: an upgrade from the old version, then its tags pointed elsewhere
  setup_install "$1" "$old_version"
  if ! VERIFY_LINEAGE=ok sh "$pkg/install.sh" upgrade --dir "$install" --yes --wait-timeout 1 > "$output" 2>&1; then
    fail '升级失败'
  fi
  [ "$(cat "$install/previous/IMAGE_ID")" = sha256:installed ] || fail '升级没有在 previous/ 记下升级前运行的镜像 ID'
  # The old version's tags no longer name the build that ran before the upgrade.
  printf '%s\n' sha256:other >> "$VERIFY_IMAGES/ids"
  for t in "picus/picus:$old_version" "${VERIFY_REGISTRY}picus/picus:$old_version"; do
    printf '%s\n' sha256:other > "$VERIFY_IMAGES/tags/$(printf '%s' "$t" | tr '/:' '__')"
  done
  : > "$VERIFY_EVENTS"
}

upgrade_then rollback-image
if ! sh "$install/install.sh" rollback --yes --wait-timeout 1 > "$output" 2>&1; then
  fail '回退失败'
fi
assert_tags "$old_version" sha256:installed
[ "$(cat "$VERIFY_IMAGES/container")" = sha256:installed ] || fail '回退后 picus 容器没有运行升级前的镜像'
[ "$(cat "$install/VERSION")" = "$old_version" ] || fail '回退后安装版本不对'
[ ! -e "$install/previous" ] || fail '回退成功后 previous/ 没有清掉'
grep -Fxq 'up -d' "$VERIFY_EVENTS" || fail '回退没有启动平台'
grep -Fq '{{.Image}}' "$VERIFY_LOG" || fail '回退没有核对启动后容器的镜像 ID'
printf '%s\n' '通过：回退把标签指回升级前的镜像 ID 并核对运行的容器'

upgrade_then rollback-image-gone
grep -Fxv sha256:installed "$VERIFY_IMAGES/ids" > "$scenario/ids" || true
mv "$scenario/ids" "$VERIFY_IMAGES/ids"
cp -R "$install" "$scenario/before"
if sh "$install/install.sh" rollback --yes --wait-timeout 1 > "$output" 2>&1; then
  fail '升级前的镜像不在本机时回退应被拒绝'
fi
grep -Fq '升级前运行的平台镜像 sha256:installed 已不在本机' "$output" || fail '回退缺少镜像不在本机的说明'
assert_unchanged
assert_events ''
assert_tags "$old_version" sha256:other
printf '%s\n' '通过：升级前的镜像已不在本机时，回退在改动之前被拒绝'

upgrade_then rollback-image-mismatch
if VERIFY_KEEP_CONTAINER=1 sh "$install/install.sh" rollback --yes --wait-timeout 1 > "$output" 2>&1; then
  fail '启动后容器镜像不符时回退应报失败'
fi
grep -Fq '回退失败：' "$output" || fail '容器镜像不符时缺少回退失败说明'
grep -Fq 'sha256:package' "$output" || fail '回退失败说明没有列出实际运行的镜像'
! grep -Fq '已回退到' "$output" || fail '容器镜像不符时仍报告回退成功'
[ -d "$install/previous" ] || fail '回退失败后 previous/ 不应被删掉'
printf '%s\n' '通过：启动后容器镜像与升级前不符时，回退报失败'

# Without a picus container the image before the upgrade is unknown: the upgrade goes on, but says so, and
# the rollback refuses rather than guess.
setup_install upgrade-no-container "$old_version"
rm "$VERIFY_IMAGES/container"
if ! VERIFY_LINEAGE=ok sh "$pkg/install.sh" upgrade --dir "$install" --yes --wait-timeout 1 > "$output" 2>&1; then
  fail '没有 picus 容器时升级失败'
fi
grep -Fq '读不到当前 picus 容器的镜像 ID' "$output" || fail '没有 picus 容器时升级没有提示'
[ "$(cat "$install/previous/IMAGE_ID")" = unknown ] || fail '没有 picus 容器时 previous/IMAGE_ID 应记为 unknown'
cp -R "$install" "$scenario/before"
: > "$VERIFY_EVENTS"
if sh "$install/install.sh" rollback --yes --wait-timeout 1 > "$output" 2>&1; then
  fail '升级前镜像未知时回退应被拒绝'
fi
grep -Fq '不能自动回退' "$output" || fail '升级前镜像未知时回退缺少说明'
assert_unchanged
assert_events ''
printf '%s\n' '通过：升级前镜像未知时升级照常、回退拒绝'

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
printf '%s\n' sha256:installed > "$install/previous/IMAGE_ID"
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

# A first install with an application.yaml put in place (a new machine taking a backup's, or after a purge)
# has no VERSION: there is nothing installed to compare with, and only empty data is accepted.
setup_placed() {  # setup_placed <scenario name>: only the application.yaml in the install directory
  setup_install "$1" "$VERIFY_VERSION"
  find "$install" -mindepth 1 ! -name application.yaml -exec rm -rf {} +
  rm "$VERIFY_IMAGES/container"
}

setup_placed install-placed
if ! sh "$pkg/install.sh" install --dir "$install" --skip-checks --wait-timeout 1 > "$output" 2>&1; then
  fail '新机器沿用备份里的 application.yaml 安装失败'
fi
[ "$(cat "$install/VERSION")" = "$VERIFY_VERSION" ] || fail '新机器安装后版本不对'
grep -Fq '沿用已有的' "$output" || fail '新机器安装没有沿用放进来的 application.yaml'
[ "$(grep -c '^load$' "$VERIFY_EVENTS")" = 1 ] || fail "新机器安装重复加载了平台镜像：$(cat "$VERIFY_EVENTS")"
grep -Fq 'sha256:package' "$output" || fail '新机器安装没有报告所用平台镜像的 ID'
grep -Fxq 'up -d' "$VERIFY_EVENTS" || fail '新机器安装没有启动平台'
diff -u "$pkg/config/loki.yaml" "$install/config/loki.yaml" || fail '新安装的 Loki 配置应沿用包内默认值'
printf '%s\n' '通过：新机器沿用备份里的 application.yaml 安装，不要求版本记录'

setup_placed install-placed-data
printf '%s\n' 17 > "$VERIFY_DATA_ROOT/postgres/PG_VERSION"
cp -R "$install" "$scenario/before"
if sh "$pkg/install.sh" install --dir "$install" --skip-checks --wait-timeout 1 > "$output" 2>&1; then
  fail '没有版本记录却已有数据库数据时安装应被拒绝'
fi
grep -Fq '没有安装记录（VERSION），项目 picus-upgrade-offline 却已有数据库数据' "$output" || fail '已有数据库数据的拒绝缺少说明'
assert_unchanged
! grep -Fxq 'up -d' "$VERIFY_EVENTS" || fail '拒绝前启动了平台'
printf '%s\n' '通过：没有版本记录、数据目录里已有数据库时安装被拒绝'

setup_placed install-placed-volume
cp -R "$install" "$scenario/before"
if VERIFY_VOLUMES=picus-upgrade-offline_postgres-data sh "$pkg/install.sh" install --dir "$install" --skip-checks --wait-timeout 1 > "$output" 2>&1; then
  fail '没有版本记录却已有数据库卷时安装应被拒绝'
fi
grep -Fq '却已有数据库数据' "$output" || fail '已有数据库卷的拒绝缺少说明'
assert_unchanged
printf '%s\n' '通过：没有版本记录、已有数据库卷时安装被拒绝'

setup_install install-other-version 0.0.9
cp -R "$install" "$scenario/before"
if sh "$pkg/install.sh" install --dir "$install" --skip-checks --wait-timeout 1 > "$output" 2>&1; then
  fail '已安装其他版本时 install 应被拒绝'
fi
grep -Fq "里已安装 Picus 0.0.9，与发布包版本 $VERIFY_VERSION 不同" "$output" || fail '版本不同的拒绝缺少说明'
assert_unchanged
printf '%s\n' '通过：已安装其他版本时 install 仍要求改用 upgrade'

setup_install install-no-version "$VERIFY_VERSION"
rm "$install/VERSION"
cp -R "$install" "$scenario/before"
if sh "$pkg/install.sh" install --dir "$install" --skip-checks --wait-timeout 1 > "$output" 2>&1; then
  fail '有 .compose.env 却没有 VERSION 时 install 应被拒绝'
fi
grep -Fq '却没有 VERSION' "$output" || fail '缺少 VERSION 的拒绝缺少说明'
assert_unchanged
printf '%s\n' '通过：有上次启动的设置却没有 VERSION 时 install 被拒绝'

# install run again over this version: another build is refused before the release files are copied or
# anything starts; the same build goes through as before.
setup_install install-other-build "$VERIFY_VERSION"
cp -R "$install" "$scenario/before"
if sh "$pkg/install.sh" install --dir "$install" --skip-checks --wait-timeout 1 > "$output" 2>&1; then
  fail '已装同版本时 install 重跑不同镜像的包应被拒绝'
fi
grep -Fq "同版本 $VERIFY_VERSION 的这次构建（sha256:package）与已安装的（sha256:installed）不同" "$output" ||
  fail 'install 重跑不同镜像的拒绝缺少说明'
assert_unchanged
assert_tags "$VERIFY_VERSION" sha256:installed
! grep -Fxq 'up -d' "$VERIFY_EVENTS" || fail 'install 重跑拒绝前启动了平台'
printf '%s\n' '通过：已装同版本时 install 重跑不同镜像的包被拒绝，标签改回已安装的构建'

setup_install install-same-build "$VERIFY_VERSION"
if ! VERIFY_PACKAGE_ID=sha256:installed sh "$pkg/install.sh" install --dir "$install" --skip-checks --wait-timeout 1 > "$output" 2>&1; then
  fail '已装同版本时 install 重跑同一镜像的包失败'
fi
assert_tags "$VERIFY_VERSION" sha256:installed
grep -Fxq 'up -d' "$VERIFY_EVENTS" || fail 'install 重跑同一镜像没有启动平台'
printf '%s\n' '通过：已装同版本时 install 重跑同一镜像的包照常完成'
