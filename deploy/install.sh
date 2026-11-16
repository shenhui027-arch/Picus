#!/bin/sh
# Installs and operates a Picus platform with Docker Compose, from an unpacked release package
# (tools/release.sh builds one: this script, the compose files, config/, VERSION, images/ and SHA256SUMS).
#
# Requires Linux on x86_64 or aarch64, Docker Engine >= 20.10 and the compose plugin >= 2.24.0,
# 4 GB of memory (2 GB with --no-observability) and 20 GB of free disk.
#
# Usage: sh install.sh <command> [options]       (sh install.sh help lists the options)
#   install    install into the install directory (default /opt/picus), or re-align an existing one
#   upgrade    move an installation to this package's newer version, backing up the database first
#   rollback   undo the last upgrade: restore its backup and the previous version's files
#   backup     save the database, the platform data volume and .env (--keep N prunes older backups)
#   restore    replace the database with a backup
#   status     version, containers and health
#   logs       recent service logs
#   start      start and wait until healthy
#   stop       stop the containers
#   uninstall  remove the containers (data is kept unless --purge)
#   bundle     save every image into one file for installing without network access
# After installing, <install dir>/install.sh <command> works for all of the above except bundle.
set -eu
umask 022

# Compose lets the caller's environment override .env, so only these two inputs are read from it
# and every variable compose could pick up is dropped: the installation is configured by .env alone.
INSTALL_DIR_ENV=${PICUS_INSTALL_DIR:-}
WAIT_TIMEOUT=${PICUS_WAIT_TIMEOUT:-300}
for v in $(env | awk -F= '/^(PICUS|GRAFANA|OTLP|METRICS|COMPOSE)_[A-Za-z0-9_]*=/ { print $1 }'); do
  unset "$v"
done

PKG=$(cd "$(dirname "$0")" && pwd -P)
VOLUMES="picus postgres prometheus prometheus-rules alertmanager loki tempo grafana"

say() { printf '%s\n' "$*"; }
warn() { printf '警告：%s\n' "$*" >&2; }
die() { printf '错误：%s\n' "$*" >&2; exit 1; }
bad_usage() { printf '%s\n运行 sh %s help 查看用法。\n' "$1" "$0" >&2; exit 2; }

usage() {
  cat <<EOF
用法：sh install.sh <子命令> [选项]

  install    [--dir 目录] [--port 端口|IP:端口] [--grafana-port 端口|IP:端口]
             [--otlp-grpc-port 端口|IP:端口] [--otlp-http-port 端口|IP:端口] [--data-dir 路径]
             [--no-observability] [--registry 前缀] [--bundle 离线镜像包] [--project 项目名]
             [--version 版本] [--skip-checks]
  upgrade    [--dir 目录] [--bundle 离线镜像包] [--yes]      从新版本的发布包里运行
  rollback   [--dir 目录] [--yes]                            撤销最近一次 upgrade
  backup     [--dir 目录] [--to 备份目录] [--keep 个数]
  restore    <备份目录> [--dir 目录] [--yes] [--no-safety-backup]
  status     [--dir 目录]
  logs       [--dir 目录] [-f] [服务名]
  start      [--dir 目录]
  stop       [--dir 目录]
  uninstall  [--dir 目录] [--yes] [--purge [--confirm-purge 项目名]]
  bundle     [--output 文件] [--no-observability]            在能联网的机器上运行
  help

安装目录默认 /opt/picus，也可用环境变量 PICUS_INSTALL_DIR 指定。
等待就绪的超时默认 300 秒，可用环境变量 PICUS_WAIT_TIMEOUT 调整。
其余 PICUS_*、GRAFANA_*、OTLP_*、METRICS_*、COMPOSE_* 环境变量一律忽略：设置以安装目录的 .env 为准。
EOF
}

# compose_in <directory with the compose files> <compose arguments...>: compose with the installation's
# .env, project name and files. Whether compose takes COMPOSE_FILE and COMPOSE_PROJECT_NAME from an env
# file depends on its version and on how it is called (2.27 ignores them with --env-file), so both are
# passed on the command line.
compose_in() {
  (
    cd "$1" || exit 1
    shift
    files=$(env_get COMPOSE_FILE) project=$(env_get COMPOSE_PROJECT_NAME)
    n=$#
    set -f
    IFS=:
    for f in $files; do set -- "$@" -f "$f"; done
    unset IFS
    # The caller's arguments go after the -f options.
    while [ "$n" -gt 0 ]; do set -- "$@" "$1"; shift; n=$((n - 1)); done
    exec docker compose --env-file "$DIR/.env" -p "$project" "$@"
  )
}

dc() { compose_in "$DIR" "$@"; }

env_get() {  # env_get KEY [FILE]: the last value of KEY, read the way compose reads .env
  K=$1 awk -v q="'" 'index($0, ENVIRON["K"] "=") == 1 { v = substr($0, length(ENVIRON["K"]) + 2) }
    END {
      sub(/^[ \t]+/, "", v); f = substr(v, 1, 1)
      if (f == "\"" || f == q) { r = substr(v, 2); i = index(r, f); if (i) v = substr(r, 1, i - 1) }
      else { sub(/[ \t]+#.*$/, "", v); sub(/[ \t]+$/, "", v) }
      print v
    }' "${2:-$DIR/.env}"
}

env_set() {  # env_set KEY VALUE: replace (or add) one line of .env, keeping it private
  rm -f "$DIR/.env.tmp"
  (umask 077 && K=$1 V=$2 awk 'index($0, ENVIRON["K"] "=") == 1 { if (!done) print ENVIRON["K"] "=" ENVIRON["V"]; done = 1; next }
    { print } END { if (!done) print ENVIRON["K"] "=" ENVIRON["V"] }' "$DIR/.env" > "$DIR/.env.tmp") &&
    mv "$DIR/.env.tmp" "$DIR/.env" && chmod 600 "$DIR/.env"
}

confirm() {  # confirm <prompt> <word the user must type>
  [ -t 0 ] || die "需要确认，但标准输入不是终端。确认无误后加 --yes 重新执行（彻底删除数据用 --confirm-purge <项目名>）。"
  printf '%s 输入 %s 继续：' "$1" "$2"
  read -r answer || answer=""
  [ "$answer" = "$2" ] || die "已取消。"
}

ver_ge() {  # ver_ge A B: A >= B, comparing the first three numeric fields ("v2.24.6-desktop.1" works)
  awk -v a="$1" -v b="$2" 'function clean(v) { sub(/^v/, "", v); sub(/[-+].*/, "", v); return v }
    BEGIN { split(clean(a), x, "."); split(clean(b), y, ".")
      for (i = 1; i <= 3; i++) { if (x[i] + 0 > y[i] + 0) exit 0; if (x[i] + 0 < y[i] + 0) exit 1 }
      exit 0 }'
}

randhex() { od -An -tx1 -N "$(($1 / 2))" /dev/urandom | tr -d ' \n'; }

valid_port() { case $1 in '' | *[!0-9]*) return 1 ;; esac; [ "$1" -ge 1 ] && [ "$1" -le 65535 ]; }

valid_bind() {  # a port, or IP:port; an IPv6 literal would be ambiguous here, so it is refused
  case $1 in :* | *:*:*) return 1 ;; esac
  valid_port "${1##*:}"
}

arch() { case $(uname -m) in x86_64 | amd64) echo amd64 ;; aarch64 | arm64) echo arm64 ;; *) uname -m ;; esac; }

# The directory holds the database password and the secret key: it must be ours and closed to others.
check_dir() {  # check_dir [install]
  DIR=$(cd "$DIR" && pwd -P) || die "无法进入安装目录 $DIR。"
  # pwd -P may keep a leading // (POSIX leaves it implementation-defined).
  case $DIR in / | //) die "安装目录不能是 /。" ;; esac
  # After uninstall --purge a used directory still has install.sh and backups/.
  if [ "${1:-}" = install ] && [ ! -f "$DIR/.env" ] && [ ! -f "$DIR/install.sh" ] && [ "$DIR" != "$PKG" ] &&
    [ -n "$(ls -A "$DIR")" ]; then
    die "$DIR 不是空目录，也不是 Picus 的安装目录：不往已有内容的目录里安装。请用 --dir 换一个新目录。"
  fi
  meta=$(ls -ldn "$DIR")
  owner=$(printf '%s\n' "$meta" | awk '{ print $3 }')
  [ "$owner" = "$(id -u)" ] ||
    die "安装目录 $DIR 的属主（uid $owner）不是当前用户（uid $(id -u)）。请以属主身份运行，或执行 chown $(id -u) $DIR。"
  case $meta in
    ?????w* | ????????w*) die "安装目录 $DIR 对组或其他用户可写，不能存放密钥。请执行 chmod go-w $DIR。" ;;
  esac
}

need_env() {
  [ -f "$DIR/.env" ] || die "$DIR 下没有 .env：这里还没有安装 Picus（用 --dir 指定安装目录）。"
  check_dir
}

need_version() {
  [ -n "$VERSION" ] || die "发布包里没有 VERSION 文件：请先用 tools/release.sh 出包，再从包里运行本脚本。"
}

# Checksums only catch a damaged or edited copy: they are not a signature.
verify_pkg() {
  if [ ! -f "$PKG/SHA256SUMS" ] || [ "$PKG" = "$DIR" ]; then return 0; fi
  if ! command -v sha256sum > /dev/null 2>&1; then
    warn "找不到 sha256sum 命令，跳过发布包的完整性校验。"
    return 0
  fi
  sums=$(cd "$PKG" && sha256sum -c SHA256SUMS 2>&1) && return 0
  printf '%s\n' "$sums" | grep -v ': OK$' | sed 's/^/  /' >&2
  die "发布包 $PKG 与它的 SHA256SUMS 不符（见上面列出的文件）：包已损坏或被改动，请重新拷贝发布包。"
}

verify_bundle() {
  [ -n "$BUNDLE" ] || return 0
  if [ ! -f "$BUNDLE.sha256" ]; then
    say "未找到校验和文件 $BUNDLE.sha256，跳过离线镜像包的完整性校验。"
  elif ! command -v sha256sum > /dev/null 2>&1; then
    warn "找不到 sha256sum 命令，跳过离线镜像包的完整性校验。"
  else
    say "校验离线镜像包 $BUNDLE ……"
    (cd "$(dirname "$BUNDLE")" && sha256sum -c "$(basename "$BUNDLE").sha256" > /dev/null 2>&1) ||
      die "离线镜像包 $BUNDLE 与 $BUNDLE.sha256 不符：文件已损坏或被改动，请重新拷贝。"
  fi
}

bind_host() {  # bind_host <port setting>: the address to show for it
  h=""
  case $1 in *:*) h=${1%:*} ;; esac
  if [ -z "$h" ] || [ "$h" = 0.0.0.0 ]; then
    h=$(hostname -I 2> /dev/null | awk '{ print $1 }')
    # busybox has no hostname -I: take the source address of the default route instead.
    [ -n "$h" ] || h=$(ip -4 route get 1.1.1.1 2> /dev/null | awk '{ for (i = 1; i < NF; i++) if ($i == "src") print $(i + 1) }')
  fi
  printf '%s' "${h:-<本机地址>}"
}

access_url() { p=$(env_get PICUS_PORT); printf 'http://%s:%s' "$(bind_host "$p")" "${p##*:}"; }

picus_healthy() { dc exec -T picus wget -q -O /dev/null http://127.0.0.1:8080/healthz > /dev/null 2>&1; }

picus_running() { dc ps --status running --services 2> /dev/null | grep -qx picus; }

pg_healthy() {
  id=$(dc ps -q postgres 2> /dev/null) && [ -n "$id" ] &&
    [ "$(docker inspect -f '{{.State.Health.Status}}' "$id" 2> /dev/null)" = healthy ]
}

wait_healthy() {
  deadline=$(($(date +%s) + WAIT_TIMEOUT))
  # tempo-init exits once it has fixed the volume's ownership, so it is never "running".
  expected=$(dc config --services | grep -vx tempo-init || true)
  say "等待服务就绪（最长 $WAIT_TIMEOUT 秒）……"
  while :; do
    running=$(dc ps --status running --services 2> /dev/null || true)
    pending=""
    for s in $expected; do
      printf '%s\n' "$running" | grep -qx "$s" || pending="$pending $s"
    done
    case " $pending " in *" postgres "*) ;; *) pg_healthy || pending="$pending postgres" ;; esac
    case " $pending " in *" picus "*) ;; *) picus_healthy || pending="$pending picus" ;; esac
    if [ -z "$pending" ]; then
      say "平台健康检查通过，所有容器都在运行。"
      return 0
    fi
    if [ "$(date +%s)" -ge "$deadline" ]; then
      say "超过 $WAIT_TIMEOUT 秒仍未就绪的服务：$pending" >&2
      say "查看日志：" >&2
      for s in $pending; do say "  sh $DIR/install.sh logs $s" >&2; done
      return 1
    fi
    sleep 3
  done
}

up() {
  set -- --pull never --no-build --remove-orphans
  if [ -n "$(env_get PICUS_DATA_ROOT)" ]; then
    dc up --no-start "$@"
    share_data_labels
  fi
  dc up -d "$@"
}

# With --data-dir on an SELinux host. When compose creates a container on an empty volume, Docker copies the
# image's directory into it together with its SELinux label, which carries that container's own MCS
# categories. Docker relabels a plain named volume whenever a container starts, but not a volume bound to a
# host directory, so every other container on it is denied: tempo-init (tempo is created before it starts),
# Prometheus reading the rules picus writes, any container recreated later. The policy does not even audit
# the denial. So, between creating and starting the containers, the directories get the label Docker gives a
# shared volume: the containers' file label without categories. Files created in them later inherit it.
share_data_labels() {
  id=$(dc ps -aq picus) && [ -n "$id" ] || return 0
  label=$(docker inspect -f '{{.MountLabel}}' "$id")
  [ -n "$label" ] || return 0 # Docker runs without SELinux labels
  shared=$(printf '%s' "$label" | cut -d: -f1-3):s0
  root=$(env_get PICUS_DATA_ROOT)
  for v in $VOLUMES; do
    # A copied label is the only way categories get there; a directory without them is shared already.
    case $(stat -c %C "$root/$v" 2> /dev/null) in '' | *:s0) continue ;; esac
    chcon -R "$shared" "$root/$v" || die "无法把数据目录 $root/$v 的 SELinux 标签改为 $shared。"
  done
}

# The shell reads a running script as it goes: a new file renamed over it leaves the open one intact.
put_file() { cp "$1" "$2.tmp" && mv "$2.tmp" "$2"; }

# Custom alert rules added in the console live in the prometheus-rules volume, not under config/,
# so replacing config/ never touches them.
replace_config() {  # replace_config <new config dir>: a changed config/ is kept aside, never dropped
  rm -rf "$DIR/config.tmp"
  cp -R "$1" "$DIR/config.tmp"
  chmod -R a+rX "$DIR/config.tmp"
  if [ -d "$DIR/config" ] && ! diff -r "$1" "$DIR/config" > /dev/null 2>&1; then
    CONFIG_KEPT=$DIR/config.bak-$(date +%Y%m%d-%H%M%S)
    mv "$DIR/config" "$CONFIG_KEPT"
    say "原来的 config/ 与新的不同，已另存为 $CONFIG_KEPT。"
  fi
  rm -rf "$DIR/config"
  mv "$DIR/config.tmp" "$DIR/config"
}

config_notice() {
  [ -n "$CONFIG_KEPT" ] || return 0
  say ""
  say "注意：原来的 config/ 已另存为 $CONFIG_KEPT。你对 config 的修改（如 Prometheus 抓取目标、"
  say "Alertmanager 接收器）不会自动合并：请对照那份副本重新应用，然后执行 sh $DIR/install.sh start。"
}

# Release files that live in the install directory, so later commands run from there.
copy_release() {  # copy_release keep|replace: what to do with an existing config/
  if [ "$PKG" != "$DIR" ]; then
    put_file "$PKG/install.sh" "$DIR/install.sh"
    for f in "$PKG"/compose*.yaml; do put_file "$f" "$DIR/${f##*/}"; done
    if [ "$1" = keep ] && [ -d "$DIR/config" ]; then
      diff -r "$PKG/config" "$DIR/config" > /dev/null 2>&1 || say "沿用现有 config（与发布包不同）：$DIR/config"
    else
      replace_config "$PKG/config"
    fi
  fi
  printf '%s\n' "$VERSION" > "$DIR/VERSION"
}

# Lists the images the package's compose files need for $VERSION, with the installation's settings.
release_images() { (export PICUS_VERSION="$VERSION" && compose_in "$PKG" config --images); }

prepare_images() {  # prepare_images <registry prefix>
  [ -z "$BUNDLE" ] || docker load -i "$BUNDLE"
  platform="$1picus/picus:$VERSION"
  tarball="$PKG/images/picus-$VERSION.tar.gz"
  images=$(release_images) || die "无法解析 compose 配置。"
  want=$(arch)
  for img in $images; do
    if [ "$img" = "$platform" ] && [ -f "$tarball" ]; then
      # The package's own image wins over a same-named one already on this machine.
      docker load -i "$tarball"
      [ "$img" = "picus/picus:$VERSION" ] || docker tag "picus/picus:$VERSION" "$img"
    elif docker image inspect "$img" > /dev/null 2>&1; then
      :
    elif [ -n "$BUNDLE" ]; then
      die "离线镜像包 $BUNDLE 里缺少镜像 $img。"
    elif [ -n "$1" ] || [ "$img" != "$platform" ]; then
      docker pull "$img" || die "拉取镜像 $img 失败。"
    else
      die "找不到平台镜像 $img：本机没有，发布包里也没有 images/picus-$VERSION.tar.gz。请用完整的发布包，或用 --registry 指定存放它的镜像仓库。"
    fi
    got=$(docker image inspect -f '{{.Architecture}}' "$img")
    [ "$got" = "$want" ] || die "镜像 $img 是 $got 架构，本机是 $want：请使用 $want 架构的发布包 / 离线镜像包。"
  done
}

prepare_data_root() {
  if [ -d "$DATA_ROOT/" ]; then
    case $(ls -ldn "$DATA_ROOT/") in
      ????r* | ??????[xs]* | ???????r* | ?????????[xt]*)
        warn "数据目录 $DATA_ROOT 对组或其他用户可读：日志、指标、调用链可能被本机其他用户读到，建议 chmod 700 $DATA_ROOT。" ;;
    esac
  else
    mkdir -p "$(dirname "$DATA_ROOT")"
    mkdir -m 700 "$DATA_ROOT"
  fi
  for v in $VOLUMES; do mkdir -p "$DATA_ROOT/$v"; done
}

do_backup() {  # do_backup <parent directory>; sets BACKUP_PATH
  mkdir -p "$1" || return 1
  BACKUP_PATH=$(cd "$1" && pwd -P)/picus-backup-$(date +%Y%m%d-%H%M%S)
  (umask 077 && mkdir "$BACKUP_PATH") || return 1
  say "备份数据库到 $BACKUP_PATH ……"
  # A plain redirect, not a pipe, so the exit status is pg_dump's.
  if ! (umask 077 && dc exec -T postgres pg_dump -U picus -d picus -Fc > "$BACKUP_PATH/db.dump"); then
    rm -rf "$BACKUP_PATH"
    warn "数据库备份失败（postgres 在运行吗？sh $DIR/install.sh status 查看）。"
    return 1
  fi
  if picus_running; then
    set -- exec -T picus tar
  else
    set -- run --rm --no-deps -T --entrypoint tar picus
  fi
  if ! (umask 077 && dc "$@" -C /data -cf - . > "$BACKUP_PATH/picus-data.tar"); then
    rm -rf "$BACKUP_PATH"
    warn "平台数据卷备份失败。"
    return 1
  fi
  # Without the secret key the credentials encrypted in the database cannot be read back.
  (umask 077 && cp "$DIR/.env" "$BACKUP_PATH/env") || return 1
  env_get PICUS_VERSION > "$BACKUP_PATH/VERSION"
}

prune_backups() {  # prune_backups <dir> <keep>: only directories named the way do_backup names them
  # The backup an upgrade can still be rolled back to is never pruned.
  keep_for_rollback=$(head -n 1 "$DIR/previous/BACKUP" 2> /dev/null || true)
  total=0
  for d in "$1"/picus-backup-[0-9][0-9][0-9][0-9][0-9][0-9][0-9][0-9]-[0-9][0-9][0-9][0-9][0-9][0-9]; do
    if [ -d "$d" ] && [ "$d" != "$keep_for_rollback" ]; then total=$((total + 1)); fi
  done
  removed=0
  # Globs expand sorted, and the names sort by time, so the oldest come first.
  for d in "$1"/picus-backup-[0-9][0-9][0-9][0-9][0-9][0-9][0-9][0-9]-[0-9][0-9][0-9][0-9][0-9][0-9]; do
    [ $((total - removed)) -gt "$2" ] || break
    if [ -d "$d" ] && [ "$d" != "$keep_for_rollback" ]; then
      rm -rf "$d"
      removed=$((removed + 1))
    fi
  done
  say "按 --keep $2 删除了 $removed 个旧备份。"
}

pg_up() {  # restoring needs postgres even when the platform is down
  pg_healthy && return 0
  dc up -d --pull never --no-build --no-deps postgres || return 1
  n=0
  until pg_healthy; do
    n=$((n + 1))
    [ "$n" -lt 40 ] || return 1
    sleep 3
  done
}

# Restores into a scratch database first, so a bad backup never costs the current one.
# The caller starts the platform afterwards.
restore_db() {  # restore_db <backup dir> <FAIL_HINT once the current database is being replaced>
  pg_up || die "postgres 没有就绪，无法恢复（sh $DIR/install.sh logs postgres 查看日志）。"
  dc exec -T postgres pg_restore -l < "$1/db.dump" > /dev/null ||
    die "备份损坏或不完整：$1/db.dump 无法解析。"
  say "在临时库 picus_restore 里恢复 $1 ……"
  dc exec -T postgres dropdb -U picus --maintenance-db=postgres --if-exists --force picus_restore
  dc exec -T postgres createdb -U picus --maintenance-db=postgres -O picus picus_restore
  if ! dc exec -T postgres pg_restore -U picus -d picus_restore --no-owner --exit-on-error --single-transaction < "$1/db.dump"; then
    dc exec -T postgres dropdb -U picus --maintenance-db=postgres --if-exists --force picus_restore || true
    die "备份 $1 恢复失败。"
  fi
  FAIL_HINT=$2
  say "用恢复好的数据库替换当前数据库……"
  dc stop picus
  dc exec -T postgres dropdb -U picus --maintenance-db=postgres --force picus
  dc exec -T postgres psql -U picus -d postgres -v ON_ERROR_STOP=1 -c 'ALTER DATABASE picus_restore RENAME TO picus'
  if [ -f "$1/picus-data.tar" ]; then
    dc run --rm --no-deps -T --entrypoint tar picus -C /data -xf - < "$1/picus-data.tar"
  fi
}

FAIL_HINT="" CLEANUP=""
on_exit() {
  [ -z "$CLEANUP" ] || rm -rf "$CLEANUP"
  [ "$1" -eq 0 ] || [ -z "$FAIL_HINT" ] || printf '\n%s\n' "$FAIL_HINT" >&2
}
trap 'on_exit $?' EXIT
# dash skips the EXIT trap on a signal unless the signal is turned into an exit.
trap 'exit 130' INT
trap 'exit 143' TERM

cmd_install() {
  need_version
  mkdir -p "$DIR"
  check_dir install
  verify_pkg
  verify_bundle
  if [ -f "$DIR/.env" ]; then
    HAVE_ENV=1
    current=$(env_get PICUS_VERSION)
    [ "$current" = "$VERSION" ] || die "$DIR 里已安装 Picus $current，与发布包版本 $VERSION 不同。请改用：sh $0 upgrade --dir $DIR"
    PROJECT=$(env_get COMPOSE_PROJECT_NAME)
    DATA_ROOT=$(env_get PICUS_DATA_ROOT)
    REGISTRY=$(env_get PICUS_REGISTRY)
    case $(env_get COMPOSE_FILE) in *external-observability*) NO_OBS=1 ;; *) NO_OBS="" ;; esac
    PORT=$(env_get PICUS_PORT) GRAFANA_PORT=$(env_get GRAFANA_PORT)
    OTLP_GRPC_PORT=$(env_get OTLP_GRPC_PORT) OTLP_HTTP_PORT=$(env_get OTLP_HTTP_PORT)
  fi
  PROJECT=${PROJECT:-picus} PORT=${PORT:-5280} GRAFANA_PORT=${GRAFANA_PORT:-5281}
  OTLP_GRPC_PORT=${OTLP_GRPC_PORT:-4317} OTLP_HTTP_PORT=${OTLP_HTTP_PORT:-4318}

  say "检查运行环境："
  FAILED=""
  pass() { say "  [通过] $1"; }
  fail() { say "  [不通过] $1"; say "           $2"; FAILED=1; }
  soft() { if [ -n "$SKIP_CHECKS" ]; then say "  [警告] $1（已指定 --skip-checks，继续）"; else fail "$1" "$2"; fi; }

  if [ "$(uname -s)" = Linux ]; then pass "操作系统 Linux"; else fail "操作系统是 $(uname -s)" "Picus 只支持在 Linux 上安装。"; fi
  case $(uname -m) in
    x86_64 | aarch64) pass "架构 $(uname -m)" ;;
    *) fail "架构 $(uname -m) 不受支持" "需要 x86_64 或 aarch64。" ;;
  esac
  DOCKER_OK="" docker_root=""
  if ! command -v docker > /dev/null 2>&1; then
    fail "找不到 docker 命令" "请先安装 Docker Engine 20.10 或更新版本，以及 compose 插件 2.24.0 或更新版本。"
  elif ! info=$(docker info --format '{{.ServerVersion}} {{.DockerRootDir}}' 2> /dev/null); then
    if [ -S /var/run/docker.sock ] && [ ! -w /var/run/docker.sock ]; then
      fail "当前用户无权访问 Docker" "把当前用户加入 docker 组并重新登录，或用 sudo 运行本脚本。"
    else
      fail "Docker 守护进程没有运行" "启动它（如 systemctl start docker）后重试。"
    fi
  else
    DOCKER_OK=1 engine=${info%% *} docker_root=${info#* }
    if ver_ge "$engine" 20.10; then pass "Docker Engine $engine"; else fail "Docker Engine $engine 版本过低" "需要 20.10 或更新版本。"; fi
    compose=$(docker compose version --short 2> /dev/null) || compose=""
    if [ -z "$compose" ]; then
      fail "找不到 docker compose 插件" "请安装 compose 插件（如 docker-compose-plugin）2.24.0 或更新版本。"
    elif ver_ge "$compose" 2.24.0; then
      pass "Docker Compose $compose"
    else
      fail "Docker Compose $compose 版本过低" "需要 2.24.0 或更新版本。"
    fi
  fi

  mem_gb=4
  [ -z "$NO_OBS" ] || mem_gb=2
  mem=$(awk '/^MemTotal:/ { print $2 }' /proc/meminfo 2> /dev/null || true)
  mem_text=$(awk -v k="${mem:-0}" 'BEGIN { printf "%.1f GB", k / 1048576 }')
  # MemTotal leaves out what the kernel reserves, so a machine sold as 4 GB reports a little less.
  if [ "${mem:-0}" -ge $((mem_gb * 1048576 * 9 / 10)) ]; then
    pass "内存 $mem_text"
  else
    soft "内存 $mem_text，不足 $mem_gb GB" "请换一台内存至少 $mem_gb GB 的机器，或加 --skip-checks 强行安装。"
  fi

  disk=${DATA_ROOT:-${docker_root:-/}}
  while [ ! -e "$disk" ]; do disk=$(dirname "$disk"); done
  avail=$(df -Pk "$disk" 2> /dev/null | awk 'NR == 2 { print $4 }')
  if [ "${avail:-0}" -ge $((20 * 1048576)) ]; then
    pass "磁盘 $disk 可用 $(awk -v k="$avail" 'BEGIN { printf "%.1f GB", k / 1048576 }')"
  else
    soft "磁盘 $disk 可用空间不足 20 GB" "请清理磁盘，或用 --data-dir 把数据放到空间更大的目录，或加 --skip-checks 强行安装。"
  fi

  ports="${PORT##*:}"
  [ -n "$NO_OBS" ] || ports="$ports ${GRAFANA_PORT##*:} ${OTLP_GRPC_PORT##*:} ${OTLP_HTTP_PORT##*:}"
  if [ -n "$DOCKER_OK" ] && [ -n "$(docker ps -q --filter "label=com.docker.compose.project=$PROJECT")" ]; then
    pass "端口（项目 $PROJECT 已在运行，跳过）"
  else
    # Listening sockets are state 0A; the port is the hex after the colon of the local address.
    listening=$(awk '$4 == "0A" { split($2, a, ":"); print a[2] }' /proc/net/tcp /proc/net/tcp6 2> /dev/null || true)
    busy=""
    for p in $ports; do
      printf '%s\n' "$listening" | grep -qx "$(printf '%04X' "$p")" && busy="$busy $p"
    done
    if [ -z "$busy" ]; then
      pass "端口 $ports 未被占用"
    else
      fail "端口$busy 已被占用" "停掉占用它的程序，或用 --port、--grafana-port、--otlp-grpc-port、--otlp-http-port 换一个端口。"
    fi
  fi
  [ -z "$FAILED" ] || die "运行环境检查没有通过，请按上面的提示处理后重试。"

  if [ -z "$HAVE_ENV" ]; then
    if docker volume inspect "${PROJECT}_postgres-data" > /dev/null 2>&1 ||
      { [ -n "$DATA_ROOT" ] && [ -n "$(ls -A "$DATA_ROOT/postgres" 2> /dev/null)" ]; }; then
      die "项目 $PROJECT 已有数据库数据，但 $DIR 里没有 .env：新生成的数据库密码对不上旧数据。
请把原来的 .env 放回 $DIR 后重新执行；如果确认不要旧数据，先执行 sh $0 uninstall --dir $DIR --purge 再安装。"
    fi
  fi

  if [ -n "$HAVE_ENV" ]; then
    copy_release keep
    say "沿用已有的 $DIR/.env（不覆盖；端口、数据目录、镜像仓库等设置以它为准）。"
  else
    copy_release replace
    write_env
    say "已生成 $DIR/.env（权限 600）。"
  fi

  prepare_images "$REGISTRY"
  [ -z "$DATA_ROOT" ] || prepare_data_root
  up
  wait_healthy || exit 1

  gp=$(env_get GRAFANA_PORT)
  say ""
  say "Picus $VERSION 安装完成。"
  say "  访问地址：$(access_url)"
  [ -n "$NO_OBS" ] || say "  Grafana：http://$(bind_host "$gp"):${gp##*:}（账号 admin，密码是 .env 里的 GRAFANA_ADMIN_PASSWORD）"
  say "  初始账号 admin，初始密码为产品默认初始密码（见 docs/部署.md「首次登录」），首次登录会提示修改（可以跳过）；如在 .env 里设了 PICUS_ADMIN_PASSWORD 则以它为准。"
  say "  配置文件：$DIR/.env。请另行备份其中的 PICUS_SECRET_KEY：没有它就解不开平台里加密保存的凭据。"
  say ""
  say "下一步：在控制台「设置 → Edge 代理」生成一次性令牌，在被管机器上执行页面给出的安装命令。"
  say "被管机器只需要能外连到 $(access_url)。"
  say ""
  say "常用命令："
  say "  sh $DIR/install.sh status      查看状态"
  say "  sh $DIR/install.sh logs [服务]  查看日志"
  say "  sh $DIR/install.sh backup      备份"
  say "  sh $DIR/install.sh stop|start  停止 / 启动"
  say "  sh <新版本发布包>/install.sh upgrade --dir $DIR   升级"
  config_notice
}

write_env() {
  files=compose.yaml:compose.release.yaml
  [ -z "$NO_OBS" ] || files=$files:compose.external-observability.yaml
  [ -z "$DATA_ROOT" ] || files=$files:compose.datadir.yaml
  db_password=$(randhex 32)
  grafana_password=$(randhex 32)
  webhook_token=$(randhex 48)
  secret_key=$(randhex 64)
  rm -f "$DIR/.env.tmp"
  (
    umask 077
    {
      cat <<EOF
# Picus 的安装配置，由 install.sh 生成。含密码和主密钥：保持权限 600，并另行备份。

# compose 项目名和叠加的 compose 文件。在本目录直接 docker compose ps 也靠它们。
COMPOSE_PROJECT_NAME=$PROJECT
COMPOSE_FILE=$files

# 平台版本（升级由 install.sh upgrade 修改）和镜像仓库前缀（空表示用本机或 Docker Hub 上的镜像）。
PICUS_VERSION=$VERSION
PICUS_REGISTRY=$REGISTRY
EOF
      [ -z "$DATA_ROOT" ] || printf '\n# 数据目录：各数据卷放在它下面的同名子目录里。\nPICUS_DATA_ROOT=%s\n' "$DATA_ROOT"
      cat <<EOF

# 端口。只写端口号时绑定在所有网卡上；四个端口都可以写成 IP:端口，只绑定该地址（如 127.0.0.1:5281）。
PICUS_PORT=$PORT
GRAFANA_PORT=$GRAFANA_PORT
OTLP_GRPC_PORT=$OTLP_GRPC_PORT
OTLP_HTTP_PORT=$OTLP_HTTP_PORT

# 数据库密码和 Grafana 管理员密码。只在第一次启动时生效，之后不要改。
PICUS_DB_PASSWORD=$db_password
GRAFANA_ADMIN_PASSWORD=$grafana_password

# Alertmanager 调用平台时带的共享密钥。
PICUS_ALERT_WEBHOOK_TOKEN=$webhook_token

# 加密平台里保存的凭据的主密钥。丢了就解不开已加密的凭据，请另行备份。
PICUS_SECRET_KEY=$secret_key

# 控制台账号 admin 的初始密码。留空则用产品默认初始密码，首次登录后要求修改。
PICUS_ADMIN_PASSWORD=

# 用户访问控制台的地址（如 https://picus.example.com），通知里的链接用它；可留空。
PICUS_PUBLIC_URL=
# 浏览器能访问到的 Grafana 地址，控制台里「在 Grafana 打开」用它；留空则该按钮不可用。
PICUS_GRAFANA_PUBLIC_URL=
# Kubernetes 上 Edge DaemonSet 的镜像，即发布包里的 images/picus-edge-<版本>.tar.gz（导入方法见 docs/Edge-Kubernetes.md）。
# 集群从别处拉取时改成那里的名字；保持 <镜像仓库前缀>picus/picus-edge:<版本> 时，upgrade / rollback 跟着改版本。
PICUS_EDGE_IMAGE=${REGISTRY}picus/picus-edge:$VERSION
# 经 https 访问控制台时改成 true。
PICUS_COOKIE_SECURE=false

# 站点名称和时区。
PICUS_SITE_NAME=默认站点
PICUS_SITE_TIMEZONE=Asia/Shanghai

# 指标保留时间。
METRICS_RETENTION=30d
EOF
    } > "$DIR/.env.tmp"
  )
  mv "$DIR/.env.tmp" "$DIR/.env"
  chmod 600 "$DIR/.env"
}

# The DaemonSet image follows the platform version while it is the one the package ships, or not set yet.
follow_edge_image() {  # follow_edge_image <old version> <new version>
  shipped="$(env_get PICUS_REGISTRY)picus/picus-edge"
  case $(env_get PICUS_EDGE_IMAGE) in "" | "$shipped:$1") env_set PICUS_EDGE_IMAGE "$shipped:$2" ;; esac
}

cmd_upgrade() {
  need_version
  need_env
  [ "$PKG" != "$DIR" ] || die "upgrade 要从新版本的发布包目录运行，而不是安装目录。"
  [ "$PKG" != "$DIR/previous" ] || die "不要从 $DIR/previous 运行 upgrade。要回到升级前的版本，用：sh $DIR/install.sh rollback"
  from=$(env_get PICUS_VERSION)
  if [ "$from" = "$VERSION" ]; then
    say "将重新安装 Picus $VERSION（与当前版本相同）。"
  elif ver_ge "$VERSION" "$from"; then
    say "将把 Picus 从 $from 升级到 $VERSION。"
  else
    die "发布包是 $VERSION，比已安装的 $from 旧：upgrade 不做降级。要撤销最近一次升级，用：sh $DIR/install.sh rollback"
  fi
  verify_pkg
  verify_bundle
  say "开始前会先把数据库备份到 $DIR/backups。"
  [ -n "$YES" ] || confirm "继续吗？" y

  prepare_images "$(env_get PICUS_REGISTRY)"
  do_backup "$DIR/backups" || die "备份失败，升级已中止，什么都没有改动。"

  # previous/ is what rollback needs: the old files, the old version and the backup taken just now.
  rm -rf "$DIR/previous.tmp"
  mkdir "$DIR/previous.tmp"
  for f in "$DIR/install.sh" "$DIR"/compose*.yaml "$DIR/config"; do
    [ ! -e "$f" ] || cp -R "$f" "$DIR/previous.tmp/"
  done
  printf '%s\n' "$from" > "$DIR/previous.tmp/VERSION"
  printf '%s\n' "$BACKUP_PATH" > "$DIR/previous.tmp/BACKUP"
  rm -rf "$DIR/previous"
  mv "$DIR/previous.tmp" "$DIR/previous"
  FAIL_HINT="升级没有完成。回到 $from：
  sh $DIR/install.sh rollback
它会用 $BACKUP_PATH 恢复数据库，并换回旧版本的文件。"
  copy_release replace
  env_set PICUS_VERSION "$VERSION"
  follow_edge_image "$from" "$VERSION"
  up
  wait_healthy || exit 1
  FAIL_HINT=""
  say ""
  say "Picus 已是 $VERSION。升级前的备份在 $BACKUP_PATH。访问地址：$(access_url)"
  say "如需回到 $from：sh $DIR/install.sh rollback（用上面的备份恢复数据库，升级之后写入的数据会丢失）。"
  config_notice
}

cmd_rollback() {
  need_env
  prev=$DIR/previous
  for f in BACKUP VERSION install.sh; do
    [ -f "$prev/$f" ] || die "没有可回退的升级：$prev 不存在或不完整（只有 upgrade 之后才能 rollback，且只能回退一次）。"
  done
  bk=$(head -n 1 "$prev/BACKUP")
  to=$(head -n 1 "$prev/VERSION" | tr -d ' \r\n')
  [ -f "$bk/db.dump" ] || die "没有可回退的升级：升级前的备份 $bk 里没有 db.dump。"
  say "将把 Picus 从 $(env_get PICUS_VERSION) 回退到 $to：用 $bk 恢复数据库，换回旧版本的文件。"
  say "升级之后写入的数据会丢失。"
  [ -n "$YES" ] || confirm "确定吗？" rollback

  hint="回退没有完成。处理好问题后重新执行：
  sh $DIR/install.sh rollback
它仍会用 $bk 恢复数据库。"
  FAIL_HINT=$hint
  # The current database may be what broke, so failing to save it does not stop the rollback.
  do_backup "$DIR/backups" || warn "回退前的保险备份失败，继续回退。"
  # The old platform must not start on the new schema: it comes up only after the restore.
  dc stop picus
  restore_db "$bk" "$hint"
  put_file "$prev/install.sh" "$DIR/install.sh"
  for f in "$prev"/compose*.yaml; do
    [ ! -e "$f" ] || put_file "$f" "$DIR/${f##*/}"
  done
  [ ! -d "$prev/config" ] || replace_config "$prev/config"
  printf '%s\n' "$to" > "$DIR/VERSION"
  follow_edge_image "$(env_get PICUS_VERSION)" "$to"
  env_set PICUS_VERSION "$to"
  up
  wait_healthy || exit 1
  FAIL_HINT=""
  # One upgrade, one rollback: the backup stays in backups/, previous/ goes.
  rm -rf "$prev"
  say ""
  say "已回退到 Picus $to。访问地址：$(access_url)"
  config_notice
}

cmd_backup() {
  need_env
  do_backup "${TO:-$DIR/backups}" || die "备份失败。"
  size=$(du -sk "$BACKUP_PATH" | awk '{ printf "%.1f MB", $1 / 1024 }')
  say ""
  say "备份完成：$BACKUP_PATH（$size）"
  say "包含数据库、平台数据卷和 .env。指标、日志、调用链在 Prometheus / Loki / Tempo 各自的卷里，不在备份范围内：它们体量大、可再生，平台的配置与业务数据都在 PostgreSQL 里。"
  say "备份里含数据库密码和主密钥，请妥善保管，并拷到别的机器上。"
  [ -z "$KEEP" ] || prune_backups "$(dirname "$BACKUP_PATH")" "$KEEP"
}

cmd_restore() {
  need_env
  [ -n "$POS" ] || bad_usage "restore 需要备份目录，如：sh $0 restore $DIR/backups/picus-backup-<时间>"
  [ -f "$POS/db.dump" ] || die "$POS 里没有 db.dump，不是 Picus 的备份目录。"
  src=$(cd "$POS" && pwd -P)
  current=$(env_get PICUS_VERSION)
  backup_version=$(cat "$src/VERSION" 2> /dev/null || true)
  [ "$backup_version" = "$current" ] || warn "备份来自 Picus ${backup_version:-未知版本}，当前是 $current。"
  if [ -f "$src/env" ] && [ "$(env_get PICUS_SECRET_KEY "$src/env")" != "$(env_get PICUS_SECRET_KEY)" ]; then
    warn "备份里的 PICUS_SECRET_KEY 与当前 .env 不同。恢复后需要手工把 $src/env 里的 PICUS_SECRET_KEY 写回 $DIR/.env 并执行 sh $DIR/install.sh start，否则解不开备份里加密保存的凭据。"
  fi
  say "将用 $src 覆盖当前数据库的全部内容。"
  [ -n "$YES" ] || confirm "确定吗？" restore

  if [ -z "$NO_SAFETY" ]; then
    do_backup "$DIR/backups" || die "恢复前的保险备份失败，已中止（确认不需要时可加 --no-safety-backup）。"
    undo="恢复前的数据在 $BACKUP_PATH，可用 sh $DIR/install.sh restore $BACKUP_PATH 还原。"
  else
    undo="处理好问题后重新执行 restore。"
  fi
  FAIL_HINT="恢复没有完成，当前数据库没有被改动。"
  restore_db "$src" "恢复没有完成，当前数据库可能是空的或不完整。$undo"
  FAIL_HINT="数据库已从 $src 恢复，但平台没有就绪。处理好问题后执行 sh $DIR/install.sh start。$undo"
  up
  wait_healthy || exit 1
  FAIL_HINT=""
  say "已从 $src 恢复。"
}

cmd_status() {
  need_env
  say "版本：$(env_get PICUS_VERSION)    项目：$(env_get COMPOSE_PROJECT_NAME)    安装目录：$DIR"
  dc ps
  if picus_healthy; then say "健康检查：通过"; else say "健康检查：不通过（sh $DIR/install.sh logs picus 查看日志）"; fi
  say "访问地址：$(access_url)"
}

cmd_uninstall() {
  need_env
  project=$(env_get COMPOSE_PROJECT_NAME)
  if [ -n "$PURGE" ]; then
    say "将删除项目 $project 的容器和全部数据（数据库、平台数据、指标、日志、调用链），无法恢复。$DIR/backups 会保留。"
    if [ -n "$CONFIRM_PURGE" ]; then
      [ "$CONFIRM_PURGE" = "$project" ] || die "--confirm-purge 给的是 $CONFIRM_PURGE，与项目名 $project 不一致。"
    else
      confirm "确定要彻底删除吗？" "$project"
    fi
    dc down -v --remove-orphans
    root=$(env_get PICUS_DATA_ROOT)
    if [ -n "$root" ]; then
      case $root in /*) ;; *) die "PICUS_DATA_ROOT 不是绝对路径（$root），没有删除数据目录。" ;; esac
      [ "$root" != / ] || die "PICUS_DATA_ROOT 是 /，没有删除数据目录。"
      for v in $VOLUMES; do
        rm -rf "${root:?}/$v" || warn "删不掉 $root/$v，请用 sudo 手工删除。"
      done
    fi
    rm -rf "$DIR/.env" "$DIR"/compose*.yaml "$DIR/config" "$DIR"/config.bak-* "$DIR/VERSION" "$DIR/previous"
    say "已彻底删除。备份仍在 $DIR/backups，不需要时请手工删除。"
  else
    say "将停止并删除 Picus 的容器。数据卷、$DIR/.env 和 $DIR/backups 都会保留。"
    [ -n "$YES" ] || confirm "继续吗？" y
    dc down --remove-orphans
    say "容器已删除，数据还在。"
    say "  重新启动：sh $DIR/install.sh start"
    say "  彻底删除：sh $DIR/install.sh uninstall --purge"
  fi
}

cmd_bundle() {
  need_version
  verify_pkg
  out=${OUTPUT:-picus-$VERSION-images-$(arch).tar.gz}
  set -- -f compose.yaml -f compose.release.yaml
  [ -z "$NO_OBS" ] || set -- "$@" -f compose.external-observability.yaml
  # The passwords are placeholders: only the image names are read.
  images=$(cd "$PKG" && PICUS_DB_PASSWORD=x GRAFANA_ADMIN_PASSWORD=x PICUS_VERSION=$VERSION PICUS_REGISTRY='' \
    docker compose "$@" config --images) || die "无法解析 compose 配置。"
  # Nothing here runs the Edge image, but an offline Kubernetes cluster needs it (docs/Edge-Kubernetes.md).
  images="$images picus/picus-edge:$VERSION"
  for img in $images; do
    case $img in
      "picus/picus:$VERSION") own=picus-$VERSION.tar.gz ;;
      "picus/picus-edge:$VERSION") own=picus-edge-$VERSION.tar.gz ;;
      *) own="" ;;
    esac
    if [ -n "$own" ] && [ -f "$PKG/images/$own" ]; then
      # The package's own images win over same-named ones already on this machine.
      docker load -i "$PKG/images/$own"
    elif docker image inspect "$img" > /dev/null 2>&1; then
      :
    elif [ -n "$own" ]; then
      die "本机没有 $img，发布包里也没有 images/$own。"
    else
      docker pull "$img" || die "拉取镜像 $img 失败。"
    fi
  done
  say "打包镜像到 $out ……"
  # Next to the output, so the final rename stays on one filesystem; removed on exit either way.
  CLEANUP=$(mktemp -d "$(dirname "$out")/.picus-bundle.XXXXXX") || die "无法在 $(dirname "$out") 里创建临时目录。"
  # POSIX sh has no pipefail: a marker file carries docker save's failure past gzip.
  # shellcheck disable=SC2086
  { docker save $images || : > "$CLEANUP/failed"; } | gzip > "$CLEANUP/part"
  [ ! -e "$CLEANUP/failed" ] || die "docker save 失败。"
  mv "$CLEANUP/part" "$out"
  name=$(basename "$out")
  if command -v sha256sum > /dev/null 2>&1; then
    (cd "$(dirname "$out")" && sha256sum "$name" | sed 's/ \*/  /' > "$name.sha256")
  else
    warn "找不到 sha256sum 命令，没有生成 $out.sha256。"
  fi
  say ""
  say "离线镜像包：$out（$(du -sk "$out" | awk '{ printf "%.1f MB", $1 / 1024 }')），包含："
  for img in $images; do say "  $img"; done
  say "在内网机器上：把发布包目录、这个文件和同目录的 $name.sha256 一起拷过去，然后执行"
  say "  sh install.sh install --bundle <这个文件>"
}

CMD=${1:-help}
[ $# -eq 0 ] || shift
case $CMD in
  install) ALLOWED="--dir --port --grafana-port --otlp-grpc-port --otlp-http-port --data-dir --no-observability --registry --bundle --project --version --skip-checks" ;;
  upgrade) ALLOWED="--dir --bundle --yes" ;;
  rollback) ALLOWED="--dir --yes" ;;
  backup) ALLOWED="--dir --to --keep" ;;
  restore) ALLOWED="--dir --yes --no-safety-backup" ;;
  status | start | stop) ALLOWED="--dir" ;;
  logs) ALLOWED="--dir -f" ;;
  uninstall) ALLOWED="--dir --yes --purge --confirm-purge" ;;
  bundle) ALLOWED="--output --no-observability" ;;
  help | -h | --help) usage; exit 0 ;;
  *) bad_usage "未知子命令：$CMD" ;;
esac

OPT_DIR="" PORT="" GRAFANA_PORT="" OTLP_GRPC_PORT="" OTLP_HTTP_PORT="" DATA_ROOT="" NO_OBS="" REGISTRY=""
BUNDLE="" PROJECT="" VERSION="" SKIP_CHECKS="" YES="" TO="" NO_SAFETY="" FOLLOW="" PURGE="" CONFIRM_PURGE=""
OUTPUT="" POS="" HAVE_ENV="" KEEP="" CONFIG_KEPT=""
while [ $# -gt 0 ]; do
  case $1 in
    -*) case " $ALLOWED " in *" $1 "*) ;; *) bad_usage "$CMD 不支持选项 $1" ;; esac ;;
    *)
      [ -z "$POS" ] || bad_usage "多余的参数：$1"
      POS=$1
      shift
      continue
      ;;
  esac
  case $1 in
    --no-observability) NO_OBS=1 ;;
    --skip-checks) SKIP_CHECKS=1 ;;
    --yes) YES=1 ;;
    --no-safety-backup) NO_SAFETY=1 ;;
    --purge) PURGE=1 ;;
    -f) FOLLOW=1 ;;
    *)
      [ $# -ge 2 ] || bad_usage "$1 需要一个参数"
      case $1 in
        --dir) OPT_DIR=$2 ;;
        --port) PORT=$2 ;;
        --grafana-port) GRAFANA_PORT=$2 ;;
        --otlp-grpc-port) OTLP_GRPC_PORT=$2 ;;
        --otlp-http-port) OTLP_HTTP_PORT=$2 ;;
        --data-dir) DATA_ROOT=$2 ;;
        --registry) REGISTRY=$2 ;;
        --bundle) BUNDLE=$2 ;;
        --project) PROJECT=$2 ;;
        --version) VERSION=$2 ;;
        --to) TO=$2 ;;
        --keep) KEEP=$2 ;;
        --confirm-purge) CONFIRM_PURGE=$2 ;;
        --output) OUTPUT=$2 ;;
      esac
      shift
      ;;
  esac
  shift
done

check_bind() { [ -z "$2" ] || valid_bind "$2" || bad_usage "$1 应为端口号或 IP:端口（不支持 IPv6 地址）：$2"; }

case $CMD in restore | logs) ;; *) [ -z "$POS" ] || bad_usage "$CMD 不接受参数 $POS" ;; esac
[ -z "$CONFIRM_PURGE" ] || [ -n "$PURGE" ] || bad_usage "--confirm-purge 要和 --purge 一起用"
check_bind --port "$PORT"
check_bind --grafana-port "$GRAFANA_PORT"
check_bind --otlp-grpc-port "$OTLP_GRPC_PORT"
check_bind --otlp-http-port "$OTLP_HTTP_PORT"
# A leading zero would read as octal in shell arithmetic.
case $KEEP in '') ;; 0* | *[!0-9]*) bad_usage "--keep 应为正整数：$KEEP" ;; esac
case $WAIT_TIMEOUT in '' | 0* | *[!0-9]*) bad_usage "PICUS_WAIT_TIMEOUT 应为正整数（秒）：$WAIT_TIMEOUT" ;; esac
if [ -n "$PROJECT" ] && ! printf '%s\n' "$PROJECT" | grep -Eq '^[a-z0-9][a-z0-9_-]*$'; then
  bad_usage "--project 只能用小写字母、数字、- 和 _，并以字母或数字开头：$PROJECT"
fi
if [ -n "$DATA_ROOT" ]; then
  case $DATA_ROOT in /*) ;; *) bad_usage "--data-dir 必须是绝对路径：$DATA_ROOT" ;; esac
  DATA_ROOT=$(printf '%s' "$DATA_ROOT" | sed 's#/*$##')
  [ -n "$DATA_ROOT" ] || bad_usage "--data-dir 不能是 /"
fi
[ -z "$BUNDLE" ] || [ -f "$BUNDLE" ] || bad_usage "找不到离线镜像包：$BUNDLE"
# Kept empty or ending in one slash, so it can be put straight in front of an image name.
[ -z "$REGISTRY" ] || REGISTRY="$(printf '%s' "$REGISTRY" | sed 's#/*$##')/"
[ "$REGISTRY" != / ] || REGISTRY=""

if [ -z "$VERSION" ] && [ -f "$PKG/VERSION" ]; then
  VERSION=$(head -n 1 "$PKG/VERSION" | tr -d ' \r\n')
fi

if [ -n "$OPT_DIR" ]; then
  DIR=$OPT_DIR
elif [ -n "$INSTALL_DIR_ENV" ]; then
  DIR=$INSTALL_DIR_ENV
elif [ -f "$PKG/.env" ]; then
  DIR=$PKG # run as <install dir>/install.sh
else
  DIR=/opt/picus
fi
case $DIR in /*) ;; *) DIR=$PWD/$DIR ;; esac

case $CMD in
  install) cmd_install ;;
  upgrade) cmd_upgrade ;;
  rollback) cmd_rollback ;;
  backup) cmd_backup ;;
  restore) cmd_restore ;;
  status) cmd_status ;;
  logs)
    need_env
    set -- --tail 200
    [ -z "$FOLLOW" ] || set -- "$@" -f
    [ -z "$POS" ] || set -- "$@" "$POS"
    dc logs "$@"
    ;;
  start)
    need_env
    up
    wait_healthy || exit 1
    say "访问地址：$(access_url)"
    ;;
  stop)
    need_env
    dc stop
    ;;
  uninstall) cmd_uninstall ;;
  bundle) cmd_bundle ;;
esac
