#!/bin/sh
# 用法：sh tools/verify-upgrade-offline.sh
# 只运行升级脚本，所有 Docker 调用均由本地替身处理。
set -eu
repo=$(cd "$(dirname "$0")/.." && pwd -P)
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

fail() { printf '失败：%s\n' "$*" >&2; exit 1; }

old_version=0.1.0
VERIFY_VERSION=0.1.1
VERIFY_REGISTRY=offline.invalid/
case $(uname -m) in
  x86_64 | amd64) VERIFY_ARCH=amd64 ;;
  aarch64 | arm64) VERIFY_ARCH=arm64 ;;
  *) VERIFY_ARCH=$(uname -m) ;;
esac
export VERIFY_VERSION VERIFY_REGISTRY VERIFY_ARCH
pkg=$work/picus-$VERIFY_VERSION-linux-$VERIFY_ARCH
mkdir -p "$pkg/images" "$work/bin"
for file in install.sh application.template.yaml compose.yaml compose.release.yaml compose.external-observability.yaml compose.datadir.yaml; do
  cp "$repo/deploy/$file" "$pkg/"
done
cp -R "$repo/deploy/config" "$repo/deploy/catalog.d" "$pkg/"
rm -rf "$pkg/config/rules/tests" "$pkg/config/rules/pack/src" "$pkg/config/dev"
printf '%s\n' "$VERIFY_VERSION" > "$pkg/VERSION"
printf '%s\n' 0.0.1 > "$pkg/EDGE_VERSION"
printf '假镜像，仅供 docker load 替身读取\n' > "$pkg/images/picus-$VERIFY_VERSION.tar.gz"
(cd "$pkg" && find . -type f ! -path ./SHA256SUMS -exec sha256sum {} \; > SHA256SUMS)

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
          'postgres sh -c pg_dump '*) printf '%s\n' 'fake pg_dump' ;;
          'picus tar -C /data') printf '%s\n' 'fake /data tar' ;;
          'picus wget -q -O') ;;
          *) fail "未模拟的 exec：$*" ;;
        esac ;;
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
      "config compose-env --version $VERIFY_VERSION") cat "$VERIFY_NEXT_ENV" ;;
      'config get catalog.dir') printf '%s\n' /etc/picus/catalog.d ;;
      'catalog check') ;;
      *) fail "未模拟的平台命令：$*" ;;
    esac ;;
  image)
    case "$2 ${3:-} ${4:-}" in
      'inspect -f {{.Architecture}}') printf '%s\n' "$VERIFY_ARCH" ;;
      "inspect ${VERIFY_REGISTRY}picus/picus:$VERIFY_VERSION ") [ -f "$VERIFY_TAGGED" ] ;;
      'inspect '*) ;;
      *) fail "未模拟的镜像调用：$*" ;;
    esac ;;
  inspect)
    case "$2 $3 $4" in
      '-f {{.MountLabel}} picus-id') printf '%s\n' labels >> "$VERIFY_EVENTS" ;;
      '-f {{.State.Health.Status}} postgres-id') printf '%s\n' healthy ;;
      *) fail "未模拟的 inspect：$*" ;;
    esac ;;
  load) [ "$2" = -i ] && [ -s "$3" ] || fail "镜像包不存在：$*" ;;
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

install=$work/install
VERIFY_DATA_ROOT=$work/data
VERIFY_LOG=$work/docker.log
VERIFY_EVENTS=$work/events
VERIFY_NEXT_ENV=$work/rendered.env
VERIFY_TAGGED=$work/tagged
export VERIFY_DATA_ROOT VERIFY_LOG VERIFY_EVENTS VERIFY_NEXT_ENV VERIFY_TAGGED
: > "$VERIFY_LOG"
: > "$VERIFY_EVENTS"
mkdir -m 700 "$install" "$VERIFY_DATA_ROOT"
# Leave a required data directory missing so the upgrade must create it before Compose starts.
for dir in picus postgres prometheus prometheus-rules alertmanager loki tempo grafana; do
  mkdir "$VERIFY_DATA_ROOT/$dir"
done
cp "$pkg/install.sh" "$pkg"/compose*.yaml "$install/"
cp -R "$pkg/config" "$pkg/catalog.d" "$install/"
printf '%s\n' "$old_version" > "$install/VERSION"
write_env "$old_version" > "$install/.compose.env"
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
output=$work/upgrade.out
if ! sh "$pkg/install.sh" upgrade --dir "$install" --yes --wait-timeout 1 > "$output" 2>&1; then
  cat "$output" >&2
  fail "升级失败，Docker 调用记录如下：$(cat "$VERIFY_LOG")"
fi

expected=$(printf 'up --no-start\nlabels\nup -d\n')
events=$(cat "$VERIFY_EVENTS")
[ "$events" = "$expected" ] || fail "创建容器、设置标签或启动容器的顺序错误：$events"
printf '%s\n' '通过：--data-dir 升级'
