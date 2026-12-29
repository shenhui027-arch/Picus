#!/bin/sh
# Installs and operates a Picus platform with Docker Compose, from an unpacked release package
# (tools/release.sh builds one: this script, the compose files, config/, application.template.yaml, VERSION,
# images/ and SHA256SUMS).
#
# Requires Linux on x86_64 or aarch64, Docker Engine >= 20.10 and the compose plugin >= 2.24.0,
# 4 GB of memory (2 GB with --no-observability) and 20 GB of free disk.
#
# The installation is configured by <install dir>/application.yaml alone. This script never parses it: the
# platform binary of the installed version checks it and renders .compose.env, the values compose itself needs.
#
# Usage: sh install.sh <command> [options]       (sh install.sh help lists the options)
#   install    install into the install directory (default /opt/picus), or re-align an existing one
#   apply      apply a changed application.yaml and restart the platform
#   catalog-check  check catalog.d (the site supplement directory) without restarting
#   upgrade    move an installation to this package's newer version, backing up the database first
#   rollback-check  check the last upgrade's rollback files and local image without changing the installation
#   rollback   undo the last upgrade: restore its backup and the previous version's files
#   backup     save the database, the platform data volume, catalog.d and application.yaml (--keep N prunes older backups)
#   restore    replace the database with a backup; --full also restores the platform data volume and catalog.d
#   status     version, containers and health
#   logs       recent service logs
#   start      start and wait until healthy
#   stop       stop the containers
#   uninstall  remove the containers (data is kept unless --purge)
#   bundle     save the platform images and the separate Edge OCI index for offline use
# After installing, <install dir>/install.sh <command> works for all of the above except bundle.
set -eu
umask 022

# Compose lets the caller's environment override the env file, so every variable the compose files read is
# dropped: what the caller's shell exports must not change the installation.
for v in $(env | awk -F= '/^COMPOSE_[A-Za-z0-9_]*=/ { print $1 }') IMAGE_REGISTRY IMAGE_TAG DATA_ROOT HTTP_PORT \
  GRAFANA_PORT OTLP_GRPC_PORT OTLP_HTTP_PORT METRICS_RETENTION POSTGRES_USER POSTGRES_DB POSTGRES_PASSWORD \
  GRAFANA_ADMIN_PASSWORD ALERT_WEBHOOK_TOKEN; do
  unset "$v"
done

PKG=$(cd "$(dirname "$0")" && pwd -P)
VOLUMES="picus postgres prometheus prometheus-rules alertmanager-config alertmanager loki tempo grafana"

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
             [--version 版本] [--skip-checks] [--wait-timeout 秒]
  apply      [--dir 目录] [--wait-timeout 秒]               改完 application.yaml 或 catalog.d 后执行
  config-check [--dir 目录]                                校验主配置、固定项与现场目录，不写入配置
  config-show | config-diff [--dir 目录]                   查看安全摘要或与运行中的配置比较
  catalog-check [--dir 目录]                               只校验 catalog.d（现场补充目录），不重启
  upgrade-check [--dir 目录] [--bundle 离线镜像包] [--min-free-mib MiB]  只读核对升级文件和磁盘空间，不调用 Docker
  upgrade    [--dir 目录] [--bundle 离线镜像包] [--min-free-mib MiB] [--yes] [--wait-timeout 秒]
             从新版本的发布包里运行，升级所需可用磁盘空间默认 1024 MiB
  rollback-check [--dir 目录]                              只读核对回退文件和升级前的本机镜像
  rollback   [--dir 目录] [--yes] [--wait-timeout 秒]        撤销最近一次 upgrade
  backup     [--dir 目录] [--to 备份目录] [--keep 个数]
  restore    <备份目录> [--full] [--dir 目录] [--yes] [--no-safety-backup] [--wait-timeout 秒]
             不加 --full：只恢复数据库（原地回退）；--full：完整换机恢复，数据库、平台数据卷、catalog.d 一起还原并验证
  status     [服务名] [--dir 目录]                            检查服务，未就绪时返回非零退出码
  logs       [--dir 目录] [-f] [--tail 行数|all] [--since 时间] [服务名]
  reset-password [--dir 目录] [用户名]                    忘了口令时用：给该用户（默认 admin）一个临时口令，登录后必须改
  start      [服务名] [--dir 目录] [--wait-timeout 秒]
  restart    [服务名] [--dir 目录] [--wait-timeout 秒]
  stop       [服务名] [--dir 目录]
  uninstall  [--dir 目录] [--yes] [--purge [--confirm-purge 项目名]]
  bundle     [--output 文件] [--no-observability]            在能联网的机器上运行
  help

安装目录默认 /opt/picus。install 的选项写进生成的 application.yaml（deploy 一节）；
之后的设置都以安装目录里的 application.yaml 为准，改完执行 apply。等待就绪的超时默认 300 秒。
组件识别、主机检查阈值这类产品知识的现场补充放在安装目录的 catalog.d/ 下（见其中的 README.md），改完执行 apply。
EOF
}

# compose_in <directory with the compose files> <compose arguments...>: compose with the installation's
# rendered env file, project name and files. Whether compose takes COMPOSE_FILE and COMPOSE_PROJECT_NAME from
# an env file depends on its version and on how it is called (2.27 ignores them with --env-file), so both are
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
    exec docker compose --env-file "$ENVF" -p "$project" "$@"
  )
}

dc() { compose_in "$DIR" "$@"; }

env_get() {  # env_get KEY [FILE]: the last value of KEY in a rendered env file, read the way compose reads it
  K=$1 awk -v q="'" 'index($0, ENVIRON["K"] "=") == 1 { v = substr($0, length(ENVIRON["K"]) + 2) }
    END {
      sub(/^[ \t]+/, "", v); f = substr(v, 1, 1)
      if (f == "\"" || f == q) { r = substr(v, 2); i = index(r, f); if (i) v = substr(r, 1, i - 1) }
      else { sub(/[ \t]+#.*$/, "", v); sub(/[ \t]+$/, "", v) }
      print v
    }' "${2:-$ENVF}"
}

installed_version() { head -n 1 "$DIR/VERSION" 2> /dev/null | tr -d ' \r\n'; }

# picus_cli <version or image ID> <application.yaml> <arguments...>: the platform binary reading the
# file. It runs as root in the container only to read a file private to whoever installed Picus.
# CATALOG_SRC, when set, is the catalog.d to mount instead of the installation's (a backup's, before restoring it).
# The shared bind label (:z) applies before validation as well as at Compose startup, using the Docker daemon.
picus_cli() {
  v=$1 f=$2 cat=${CATALOG_SRC:-$DIR/catalog.d}
  shift 2
  case $v in sha256:*) ;; *) v=picus/picus:$v ;; esac
  # Inspection must neither pull images nor change the site's SELinux labels.
  case $CMD in
    config-check | config-show | config-diff | logs) mount_mode=ro ;;
    *) mount_mode=ro,z ;;
  esac
  set -- "$v" "$@"
  if [ -d "$cat" ]; then set -- -v "$cat:/etc/picus/catalog.d:$mount_mode" "$@"; fi
  if [ "$mount_mode" = ro ]; then set -- --pull never "$@"; fi
  docker run --rm --network none --user 0 -v "$f:/etc/picus/application.yaml:ro" "$@"
}

database_host() {
  picus_cli "$1" "$2" config get database.host || die "无法从 $2 读取 database.host。"
}

# check_catalog <version>: checks catalog.d with that version's binary; a mistake stops here, naming file and
# field. Versions from before the site catalog do not know catalog.dir and are not asked.
check_catalog() {
  [ -d "${CATALOG_SRC:-$DIR/catalog.d}" ] || return 0
  picus_cli "$1" "$DIR/application.yaml" config get catalog.dir > /dev/null 2>&1 || return 0
  picus_cli "$1" "$DIR/application.yaml" catalog check
}

# render <version> <env file>: checks application.yaml with that version's binary and writes what the compose
# files read. Nothing is written when the file has a mistake; the binary's message names the key.
render() {
  rm -f "$2.tmp"
  if ! (umask 077 && picus_cli "$1" "$DIR/application.yaml" config compose-env --version "$1" > "$2.tmp"); then
    rm -f "$2.tmp"
    die "$DIR/application.yaml 有误（见上一行），改正后重新执行。"
  fi
  if ! check_catalog "$1" > /dev/null; then
    rm -f "$2.tmp"
    die "$DIR/catalog.d 有误（见上面），改正后重新执行。"
  fi
  mv "$2.tmp" "$2"
}

# The bundled database is created with these, and the data lives under this project and directory: after
# the first start they cannot change by editing application.yaml.
FIXED="COMPOSE_PROJECT_NAME:deploy.project DATA_ROOT:deploy.data_dir POSTGRES_USER:database.user
  POSTGRES_DB:database.name POSTGRES_PASSWORD:database.password"

check_fixed_config() {
  for pair in $FIXED; do
    if [ -f "$ENVF" ] && [ "$(env_get "${pair%%:*}" "$DIR/.compose.env.next")" != "$(env_get "${pair%%:*}")" ]; then
      rm -f "$DIR/.compose.env.next"
      die "application.yaml 里的 ${pair#*:} 只在安装时生效，安装后不能再改：请改回原来的值。"
    fi
  done
}

# refresh_config: renders application.yaml for the installed version, refusing a change to what is fixed.
refresh_config() {
  render "$(installed_version)" "$DIR/.compose.env.next"
  check_fixed_config
  mv "$DIR/.compose.env.next" "$ENVF"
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

release_ge() {  # release_ge A B: A >= B in SemVer precedence
  LC_ALL=C awk -v a="$1" -v b="$2" '
    function compare_text(left, right) {
      return (("x" left) > ("x" right)) - (("x" left) < ("x" right))
    }
    function compare_number(left, right) {
      sub(/^0+/, "", left)
      sub(/^0+/, "", right)
      # Compare decimal strings without losing precision to awk numbers.
      if (length(left) != length(right)) return length(left) > length(right) ? 1 : -1
      return compare_text(left, right)
    }
    BEGIN {
      # Installations without an Edge version precede any published version.
      if (a == "" || b == "") exit (a == "" && b != "")
      sub(/[+].*$/, "", a)
      sub(/[+].*$/, "", b)
      a_dash = index(a, "-")
      b_dash = index(b, "-")
      split(a_dash ? substr(a, 1, a_dash - 1) : a, a_core, "[.]")
      split(b_dash ? substr(b, 1, b_dash - 1) : b, b_core, "[.]")
      for (i = 1; i <= 3; i++) {
        order = compare_number(a_core[i], b_core[i])
        if (order) exit (order < 0)
      }
      if (!a_dash || !b_dash) exit (a_dash != 0)
      a_count = split(substr(a, a_dash + 1), a_pre, "[.]")
      b_count = split(substr(b, b_dash + 1), b_pre, "[.]")
      for (i = 1; i <= a_count && i <= b_count; i++) {
        a_numeric = (a_pre[i] ~ /^[0-9]+$/)
        b_numeric = (b_pre[i] ~ /^[0-9]+$/)
        if (a_numeric != b_numeric) exit a_numeric
        order = a_numeric ? compare_number(a_pre[i], b_pre[i]) : compare_text(a_pre[i], b_pre[i])
        if (order) exit (order < 0)
      }
      exit (a_count < b_count)
    }'
}

randhex() { od -An -tx1 -N "$(($1 / 2))" /dev/urandom | tr -d ' \n'; }

valid_port() { case $1 in '' | *[!0-9]*) return 1 ;; esac; [ "$1" -ge 1 ] && [ "$1" -le 65535 ]; }

valid_bind() {  # a port, or IP:port; an IPv6 literal would be ambiguous here, so it is refused
  case $1 in :* | *:*:*) return 1 ;; esac
  valid_port "${1##*:}"
}

arch() { case $(uname -m) in x86_64 | amd64) echo amd64 ;; aarch64 | arm64) echo arm64 ;; *) uname -m ;; esac; }

# The directory holds the database password and the master key: it must be ours and closed to others.
check_dir() {  # check_dir [install]
  DIR=$(cd "$DIR" && pwd -P) || die "无法进入安装目录 $DIR。"
  ENVF=$DIR/.compose.env
  # pwd -P may keep a leading // (POSIX leaves it implementation-defined).
  case $DIR in / | //) die "安装目录不能是 /。" ;; esac
  # After uninstall --purge a used directory still has install.sh and backups/.
  if [ "${1:-}" = install ] && [ ! -f "$DIR/application.yaml" ] && [ ! -f "$DIR/install.sh" ] && [ "$DIR" != "$PKG" ] &&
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

need_install() {
  [ -f "$DIR/application.yaml" ] || die "$DIR 下没有 application.yaml：这里还没有安装 Picus（用 --dir 指定安装目录）。"
  check_dir
  check_layout
  case $CMD in
    # Rollback selects the image for a read-only disk probe in its preflight.
    start | restart | apply | backup | restore | status) check_data_root ;;
  esac
}

need_version() {
  [ -n "$VERSION" ] || die "发布包里没有 VERSION 文件：请先用 tools/release.sh 出包，再从包里运行本脚本。"
}

# Checksums only catch a damaged or edited copy: they are not a signature.
verify_pkg() {
  IMAGE_LOCKED=""
  VERIFIED_MANIFEST=""
  if [ "$PKG" = "$DIR" ] && [ -s "$ENVF" ] && [ -s "$DIR/application.yaml" ]; then
    [ -z "$BUNDLE" ] && [ "$CMD" != bundle ] || die "请从完整解压的发布包目录执行离线镜像操作。"
    load_site_images
    verify_image_inputs "$DIR/lib/images/LOCK"
    [ "$IMAGE_LOCKED" = 1 ] || die "已安装版本的镜像校验未完成。"
    return 0
  fi
  command -v sha256sum >/dev/null 2>&1 || die "校验发布包需要 sha256sum。"
  [ -s "$PKG/SHA256SUMS" ] && [ ! -L "$PKG/SHA256SUMS" ] && [ ! -L "$PKG/images" ] ||
    die "缺少有效的发布包校验清单或镜像目录。"
  set -- images/LOCK images/verify.sh "images/picus-$VERSION.tar.gz"
  for field in VERSION BUILD_COMMIT; do
    if [ -e "$PKG/$field" ] || [ -L "$PKG/$field" ]; then set -- "$@" "$field"; fi
  done
  for input do
    [ -f "$PKG/$input" ] && [ -s "$PKG/$input" ] && [ ! -L "$PKG/$input" ] &&
      awk -v file="$input" 'length($1) == 64 && $1 ~ /^[a-fA-F0-9]+$/ && substr($0,65,2) ~ /^ [ *]$/ &&
        (substr($0, 67) == file || substr($0, 67) == "./" file) {found=1} END {exit !found}' "$PKG/SHA256SUMS" ||
      die "发布包缺少 $input 或其校验记录。"
  done
  if ! sums=$(cd "$PKG" && sha256sum -c SHA256SUMS 2>&1); then
    printf '%s\n' "$sums" | grep -v ': OK$' | sed 's/^/  /' >&2
    die "发布包 $PKG 与它的 SHA256SUMS 不符（见上面列出的文件）：包已损坏或被改动，请重新拷贝发布包。"
  fi
  # This identifies the checked manifest, not the original compressed archive.
  manifest_sum=$(sha256sum < "$PKG/SHA256SUMS")
  VERIFIED_MANIFEST=sha256:${manifest_sum%% *}
  # shellcheck disable=SC1091
  . "$PKG/images/verify.sh"
  verify_image_inputs
  [ "$IMAGE_LOCKED" = 1 ] || die "发布包镜像校验未完成。"
}

# Rebuild the two hashes locally. Never let a saved manifest choose paths
# or execute a helper out of previous/ or a backup.
check_site_images() (
  dir=$1/lib/images
  [ ! -L "$1/lib" ] && [ -d "$dir" ] && [ ! -L "$dir" ] && cd "$dir" ||
    die "原站点缺少安全的镜像清单目录，请核对已安装版本。"
  uid=$(id -u)
  for path in . LOCK verify.sh SHA256SUMS; do
    [ "$path" = . ] || { [ -f "$path" ] && [ -s "$path" ] && [ ! -L "$path" ]; } ||
      die "原站点的镜像校验文件缺失或为链接。"
    case $(ls -ldn "$path" | awk '{print $3 ":" $1}') in
      *:?????w* | *:????????w*) die "镜像校验文件或目录对其他用户可写。" ;;
      "$uid":*) ;;
      *) die "镜像校验文件或目录属主与安装用户不同。" ;;
    esac
  done
  hashes=$(sha256sum LOCK verify.sh) || exit 1
  printf '%s\n' "$hashes" | sed 's/ \*/  /' | cmp -s SHA256SUMS - || die "原站点的镜像清单或校验程序已改变。"
)

load_site_images() {
  check_site_images "$DIR"
  # shellcheck disable=SC1091
  . "$DIR/lib/images/verify.sh"
}

install_site_images() (
  dir=$DIR/lib/images
  if [ -e "$dir" ] || [ -L "$dir" ]; then check_site_images "$DIR"; else mkdir "$dir"; fi
  for file in LOCK verify.sh SHA256SUMS; do
    [ ! -e "$dir/$file.tmp" ] && [ ! -L "$dir/$file.tmp" ] || die "镜像清单目标冲突。"
  done
  hashes=$(cd "$1" && sha256sum LOCK verify.sh) || exit 1
  put_file "$1/LOCK" "$dir/LOCK"
  put_file "$1/verify.sh" "$dir/verify.sh"
  printf '%s\n' "$hashes" | sed 's/ \*/  /' > "$dir/SHA256SUMS.tmp"
  mv "$dir/SHA256SUMS.tmp" "$dir/SHA256SUMS"
  check_site_images "$DIR"
)

check_existing_site_images() {
  if [ -e "$DIR/lib/images" ] || [ -L "$DIR/lib/images" ]; then check_site_images "$DIR"; fi
}

remove_site_images() {
  [ -e "$DIR/lib/images" ] || [ -L "$DIR/lib/images" ] || return 0
  check_site_images "$DIR"
  rm -f "$DIR/lib/images/LOCK" "$DIR/lib/images/verify.sh" "$DIR/lib/images/SHA256SUMS"
  rmdir "$DIR/lib/images" 2>/dev/null || :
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

access_url() { p=$(env_get HTTP_PORT); printf 'http://%s:%s' "$(bind_host "$p")" "${p##*:}"; }

delivery_notice() {
  case $(env_get HTTP_PORT) in
    127.*:*) say "控制台仅绑定回环地址，生产交付前请核验反向代理的 HTTPS 入口。" ;;
    *) warn "控制台直连端口使用明文 HTTP。请限制直连范围，生产交付前核验反向代理的 HTTPS 入口（见部署文档第 12 节）。" ;;
  esac
  say "请核对平台启动日志中的初始密码告警和默认模型配置。服务就绪不代表模型连通。"
}

picus_ready() {
  # Only a rollback to a pre-readiness binary may use liveness. A previous
  # console can serve index.html with HTTP 200 for an unknown /readyz path.
  if [ "$CMD" = rollback ] && ! release_ge "$to" 0.1.7-0; then
    reply=$(dc exec -T picus wget -q -O - -T 3 http://127.0.0.1:8080/healthz 2>/dev/null) || return 1
    [ "$reply" = '{"status":"ok"}' ] || return 1
    picus_state=legacy
    return 0
  fi
  reply=$(dc exec -T picus wget -q -O - -T 3 http://127.0.0.1:8080/readyz 2>/dev/null) || return 1
  case "$reply" in
    '{"status":"ready"}') picus_state=ready ;;
    '{"status":"degraded"}') picus_state=degraded ;;
    *) return 1 ;;
  esac
}

pg_healthy() {
  id=$(dc ps -q postgres 2> /dev/null) && [ -n "$id" ] &&
    [ "$id" = "${1:-$id}" ] &&
    [ "$(docker inspect -f '{{.State.Health.Status}}' "$id" 2> /dev/null)" = healthy ]
}

# pg <command> [sh arguments...]: a shell command in the database container, where POSTGRES_USER and POSTGRES_DB name the
# platform's account and database.
pg() { dc exec -T postgres sh -c "$@"; }

expected_services() {
  if ! expected=$(dc config --services); then
    say "无法读取 Compose 服务清单。" >&2
    return 1
  fi
  # tempo-init, picus-config and alertmanager-config exit once they have done their one job, so they are never "running".
  if ! expected=$(printf '%s\n' "$expected" | grep -vx -e tempo-init -e picus-config -e alertmanager-config) ||
    [ -z "$expected" ]; then
    say "Compose 配置没有需要检查的服务。" >&2
    return 1
  fi
  if ! printf '%s\n' "$expected" | grep -Fxq picus; then
    say "Compose 配置缺少 picus 服务，无法确认平台就绪。" >&2
    return 1
  fi
}

check_services() {
  if ! running=$(dc ps --status running --services); then
    say "无法读取正在运行的 Compose 服务。" >&2
    return 1
  fi
  pending="" optional_down="" picus_state=""
  for s in $expected; do
    if ! printf '%s\n' "$running" | grep -Fqx -- "$s"; then
      # Only whole-site operations can tolerate missing data sources. A
      # targeted command, restore or rollback must satisfy its full contract.
      case "$CMD:$POS" in
        start:|restart:|install:|upgrade:|status:)
          case "$s" in
            prometheus|loki|tempo|alertmanager|grafana) optional_down="$optional_down $s"; continue ;;
          esac ;;
      esac
      pending="$pending $s"
    else
      case $s in
        postgres) pg_healthy || pending="$pending postgres" ;;
        picus) picus_ready || pending="$pending picus" ;;
      esac
    fi
  done
  return 0
}

report_readiness() {
  if [ -n "$optional_down" ]; then
    say "[DEGRADED] 未运行的可选观测服务：$optional_down"
  elif [ -n "$pending" ]; then
    return 0
  elif [ "$picus_state" = degraded ]; then
    say '[DEGRADED] Picus 已就绪，部分可选数据源不可用。'
  elif [ "$picus_state" = legacy ]; then
    warn "旧版本没有就绪接口，只确认了进程存活，请另行核验业务数据库。"
  elif [ -n "${1:-}" ]; then
    say "$1 已就绪。"
  else
    say "就绪检查：通过"
  fi
}

wait_healthy() {
  deadline=$(($(date +%s) + WAIT_TIMEOUT))
  if [ -z "${1:-}" ]; then expected_services || return 1; fi
  say "等待服务就绪（最长 $WAIT_TIMEOUT 秒）……"
  while :; do
    check_services || return 1
    if [ -z "$pending" ]; then
      report_readiness "${1:-}"
      return 0
    fi
    if [ "$(date +%s)" -ge "$deadline" ]; then
      report_readiness
      say "超过 $WAIT_TIMEOUT 秒仍未就绪的服务：$pending" >&2
      say "查看日志：" >&2
      for s in $pending; do say "  sh $DIR/install.sh logs $s" >&2; done
      return 1
    fi
    sleep 3
  done
}

# Every start runs picus-config first, which copies application.yaml into the platform's private volume.
up() {
  set -- --pull never --no-build --remove-orphans
  data_root=$(env_get DATA_ROOT)
  if [ -n "$data_root" ]; then
    check_data_root
    dc up --no-start "$@"
    share_data_labels
    if [ -n "$DATA_BOOTSTRAP" ]; then
      # A retry may find the first cluster already running but the platform
      # not yet migrated. Bind its ID before starting any platform workers.
      pg_up || die "首次安装的 PostgreSQL 未就绪，未启动平台。"
      if [ -n "$disk_id" ]; then check_site_database; fi
      write_data_identity "$active_database_id"
      check_data_root
    elif [ "$CMD" = start ] || [ "$CMD" = restart ] || [ "$CMD" = apply ]; then
      pg_up || die "无法核对原 PostgreSQL，未启动平台。"
      check_site_database
    fi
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
  root=$(env_get DATA_ROOT)
  for v in $VOLUMES; do
    # A copied label is the only way categories get there; a directory without them is shared already.
    case $(stat -c %C "$root/$v" 2> /dev/null) in '' | *:s0) continue ;; esac
    chcon -R "$shared" "$root/$v" || die "无法把数据目录 $root/$v 的 SELinux 标签改为 $shared。"
  done
}

# The shell reads a running script as it goes: a new file renamed over it leaves the open one intact.
put_file() { cp "$1" "$2.tmp" && mv "$2.tmp" "$2"; }

# A new package supplies its verified manifest digest. Backups and rollback
# carry the installed values as-is, including the absence of legacy fields.
copy_build_info() (
  for field in BUILD_COMMIT PACKAGE_MANIFEST_DIGEST; do
    dest=$2/$field
    if [ "$field" = PACKAGE_MANIFEST_DIGEST ] && [ -n "${3:-}" ]; then
      printf '%s\n' "$3" > "$dest.tmp" && mv "$dest.tmp" "$dest" || exit 1
    elif [ "$1" != "$2" ]; then
      if [ -f "$1/$field" ]; then
        put_file "$1/$field" "$dest" || exit 1
      else
        rm -f "$dest" || exit 1
      fi
    fi
  done
)

# Carry over a direct scalar from a block mapping, leaving the destination alone if either match is ambiguous.
migrate_loki_setting() {  # migrate_loki_setting <section> <key>
  loki_stage=$DIR/config.tmp/loki.yaml
  if awk -v section="$1" -v key="$2" '
    function scalar(line,    value) {
      value = line
      sub(/^[^:]*:[ \t]*/, "", value)
      sub(/[ \t]+#.*$/, "", value)
      sub(/[ \t\r]+$/, "", value)
      if (key == "retention_enabled") {
        if (value ~ /^(true|True|TRUE|yes|Yes|YES|on|On|ON)$/) return "true"
        if (value ~ /^(false|False|FALSE|no|No|NO|off|Off|OFF)$/) return "false"
        return ""
      }
      if (value ~ /^"[^"]*"$/ || value ~ /^\047[^\047]*\047$/) value = substr(value, 2, length(value) - 2)
      if (value == "0" || (value != "" && value ~ /^([0-9]+y)?([0-9]+w)?([0-9]+d)?([0-9]+h)?([0-9]+m)?([0-9]+s)?([0-9]+ms)?$/)) return value
      return ""
    }
    FNR == 1 { in_section = indent = 0 }
    FILENAME == ARGV[2] { lines[FNR] = $0 }
    /^[ \t\r]*(#|$)/ { next }
    /^[^ \t\r]/ {
      in_section = $0 ~ ("^" section "[ \t]*:[ \t]*(#.*)?[ \t\r]*$")
      indent = 0
      next
    }
    in_section && match($0, /^ +/) {
      if (!indent) indent = RLENGTH
      if (RLENGTH != indent || $0 !~ ("^ +" key "[ \t]*:([ \t\r]|$)")) next
      if (FILENAME == ARGV[1]) {
        old_count++
        site_value = scalar($0)
      } else {
        new_count++
        if (scalar($0) != "") target_line = FNR
      }
    }
    END {
      if (old_count != 1 || new_count != 1 || site_value == "" || !target_line) exit
      line = lines[target_line]
      colon = index(line, ":")
      tail = substr(line, colon + 1)
      comment = match(tail, /[ \t]+#/)
      lines[target_line] = substr(line, 1, colon) " " site_value (comment ? substr(tail, comment) : "")
      for (i = 1; i <= FNR; i++) print lines[i]
    }' "$DIR/config/loki.yaml" "$loki_stage" > "$loki_stage.tmp" && [ -s "$loki_stage.tmp" ]; then
    mv "$loki_stage.tmp" "$loki_stage"
  else
    rm -f "$loki_stage.tmp"
    LOKI_UNMIGRATED=${LOKI_UNMIGRATED:+$LOKI_UNMIGRATED、}$1.$2
  fi
}

# Custom alert rules added in the console live in the prometheus-rules volume, not under config/,
# so replacing config/ never touches them.
replace_config() {  # replace_config <new config dir>: a changed config/ is kept aside, never dropped
  rm -rf "$DIR/config.tmp"
  cp -R "$1" "$DIR/config.tmp"
  chmod -R a+rX "$DIR/config.tmp"
  if [ -f "$DIR/config/loki.yaml" ] && [ -f "$DIR/config.tmp/loki.yaml" ]; then
    migrate_loki_setting limits_config retention_period
    migrate_loki_setting compactor retention_enabled
  fi
  if [ -d "$DIR/config" ] && ! diff -r "$DIR/config.tmp" "$DIR/config" > /dev/null 2>&1; then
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
  say "注意：原来的 config/ 已另存为 $CONFIG_KEPT。Prometheus 抓取目标等修改不会自动合并，请对照副本重新应用，然后执行 sh $DIR/install.sh start。"
}

# Keep the v0.1.4 files authoritative. Compose resolves mounts relative to
# them, and backups/restore and rollback of older releases use these paths.
CLI_FILES='picus start.sh stop.sh restart.sh status.sh'
COMPOSE_FILES='compose.yaml compose.release.yaml compose.datadir.yaml compose.external-observability.yaml'

layout_link() { # action relative-name relative-target
  if [ -L "$DIR/$2" ]; then
    [ "$(readlink "$DIR/$2")" = "$3" ] || die "$DIR/$2 的链接目标有误，请先核对。"
    if [ "$1" = remove ]; then rm "$DIR/$2"; fi
  elif [ -e "$DIR/$2" ]; then
    die "$DIR/$2 已有独立文件或目录，不能覆盖。请核对与 $3 的差异后恢复链接。"
  elif [ "$1" = create ]; then
    ln -s "$3" "$DIR/$2"
  fi
}

layout_links() {
  layout_link "$1" conf/application.yaml ../application.yaml
  layout_link "$1" conf/application.example.yaml ../application.template.yaml
  layout_link "$1" conf/catalog.d ../catalog.d
  layout_link "$1" conf/observability ../config
  layout_link "$1" run/compose.env ../.compose.env
  for name in $COMPOSE_FILES; do layout_link "$1" "lib/compose/$name" "../../$name"; done
}

check_layout() {
  uid=$(id -u)
  for entry in bin conf lib lib/compose run logs logs/picus; do
    path=$DIR/$entry
    [ ! -L "$path" ] && { [ ! -e "$path" ] || [ -d "$path" ]; } || die "目录冲突：$path"
    if [ -d "$path" ] && [ "$entry" != logs/picus ]; then
      owner_mode=$(ls -ldn "$path" | awk '{print $3 ":" $1}')
      case $owner_mode in
        *:?????w* | *:????????w*) die "$path 对其他用户可写，不能安装。" ;;
        "$uid":*) ;;
        *) die "$path 属主与安装用户不同。" ;;
      esac
    fi
  done
  for entry in application.yaml application.template.yaml config catalog.d .compose.env .picus-data $COMPOSE_FILES logs/.picus-layout lib/.picus-cli; do
    [ ! -L "$DIR/$entry" ] || die "安装路径不能是符号链接：$DIR/$entry"
  done
  for entry in BUILD_COMMIT PACKAGE_MANIFEST_DIGEST; do
    path=$DIR/$entry
    [ ! -L "$path" ] && { [ ! -e "$path" ] || [ -f "$path" ]; } &&
      [ ! -e "$path.tmp" ] && [ ! -L "$path.tmp" ] || die "构建记录路径冲突：$path"
  done
  for marker in logs/.picus-layout:picus-logs-v1 lib/.picus-cli:picus-cli-v1; do
    path=$DIR/${marker%:*}
    if [ -e "$path" ]; then
      [ -f "$path" ] && grep -Fxq "${marker#*:}" "$path" || die "目录标识不正确：$path"
    fi
  done
  if [ -d "$DIR/logs/picus" ] && [ ! -f "$DIR/logs/.picus-layout" ]; then
    die "$DIR/logs/picus 已存在且不属于当前安装，请先核对。"
  fi
  for name in $CLI_FILES; do
    dest=$DIR/bin/$name
    [ ! -L "$dest" ] && [ ! -e "$dest.tmp" ] && [ ! -L "$dest.tmp" ] ||
      die "管理命令目标冲突：$dest"
    if [ -e "$dest" ]; then
      [ -f "$dest" ] && { [ -f "$DIR/lib/.picus-cli" ] || { [ "$DIR" = "$PKG" ] && [ "$CMD" = install ]; }; } ||
        die "$dest 已存在，不能覆盖。"
    fi
  done
  layout_links check
}

check_cli() { # source directory
  [ -d "$1/bin" ] && [ ! -L "$1/bin" ] || die "缺少可用的管理命令目录：$1/bin"
  for name in $CLI_FILES; do
    [ -f "$1/bin/$name" ] && [ ! -L "$1/bin/$name" ] || die "管理命令缺失或为链接：$1/bin/$name"
  done
}

install_layout() { # package or previous snapshot
  mkdir -p "$DIR/bin" "$DIR/conf" "$DIR/lib/compose" "$DIR/run" "$DIR/logs"
  if [ ! -e "$DIR/lib/.picus-cli" ]; then (set -C; echo picus-cli-v1 > "$DIR/lib/.picus-cli"); fi
  if [ ! -d "$DIR/logs/picus" ]; then
    if [ ! -e "$DIR/logs/.picus-layout" ]; then (set -C; echo picus-logs-v1 > "$DIR/logs/.picus-layout"); fi
    (umask 027; mkdir "$DIR/logs/picus")
  fi
  layout_links create
  for name in $CLI_FILES; do
    if [ "$1" != "$DIR" ]; then put_file "$1/bin/$name" "$DIR/bin/$name"; fi
    chmod 755 "$DIR/bin/$name"
  done
}

remove_layout() {
  [ -f "$DIR/lib/.picus-cli" ] || return 0
  layout_links remove
  for name in $CLI_FILES; do rm -f "$DIR/bin/$name"; done
  rm "$DIR/lib/.picus-cli"
  # Leave unrelated files, operator logs and their ownership marker intact.
  for entry in bin conf lib/compose lib run; do rmdir "$DIR/$entry" 2>/dev/null || :; done
}

# Release files that live in the install directory, so later commands run from there. application.yaml is
# the installation's own and is never replaced; the template next to it lists every key of this version.
copy_release() {  # copy_release keep|replace: what to do with an existing config/
  if [ "$PKG" != "$DIR" ]; then
    put_file "$PKG/install.sh" "$DIR/install.sh"
    put_file "$PKG/application.template.yaml" "$DIR/application.template.yaml"
    if [ -f "$PKG/EDGE_VERSION" ]; then put_file "$PKG/EDGE_VERSION" "$DIR/EDGE_VERSION"; else rm -f "$DIR/EDGE_VERSION"; fi
    for f in "$PKG"/compose*.yaml; do put_file "$f" "$DIR/${f##*/}"; done
    copy_catalog
    if [ "$1" = keep ] && [ -d "$DIR/config" ]; then
      [ -e "$DIR/config/loki.yaml" ] || put_file "$PKG/config/loki.yaml" "$DIR/config/loki.yaml"
      diff -r "$PKG/config" "$DIR/config" > /dev/null 2>&1 || say "沿用现有 config（与发布包不同）：$DIR/config"
    else
      replace_config "$PKG/config"
    fi
  fi
  install_layout "$PKG"
  if [ "$PKG" != "$DIR" ] && [ -n "${IMAGE_LOCKED:-}" ]; then install_site_images "$PKG/images"; fi
  copy_build_info "$PKG" "$DIR" "$VERIFIED_MANIFEST"
  printf '%s\n' "$VERSION" > "$DIR/VERSION"
}

# catalog.d is the installation's own: the package adds its directories and examples, never replaces a file
# already there, and refreshes only the README files.
copy_catalog() {
  [ -d "$PKG/catalog.d" ] || return 0
  (cd "$PKG/catalog.d" && find . -type d -name ui -prune -o -type d -print) | while IFS= read -r d; do mkdir -p "$DIR/catalog.d/$d"; done
  (cd "$PKG/catalog.d" && find . -type d -name ui -prune -o -type f -print) | while IFS= read -r f; do
    case ${f##*/} in
      README.md) put_file "$PKG/catalog.d/$f" "$DIR/catalog.d/$f" ;;
      *) [ -e "$DIR/catalog.d/$f" ] || cp "$PKG/catalog.d/$f" "$DIR/catalog.d/$f" ;;
    esac
  done
}

# platform_image <registry prefix>: makes picus/picus:$VERSION available here (it also runs picus_cli), and
# under the registry's name when there is one. One source is chosen, the package's own image first, then the
# registry's; both names are then pointed at it, so the binary that checks the configuration is the one
# Compose starts, even where an earlier build of the same version is still tagged here.
platform_image() {
  local_name=picus/picus:$VERSION
  name=$1$local_name
  tarball=$PKG/images/picus-$VERSION.tar.gz
  if [ -f "$tarball" ]; then
    docker load -i "$tarball"
    source=$local_name
  elif [ "$name" = "$local_name" ]; then
    docker image inspect "$local_name" > /dev/null 2>&1 ||
      die "找不到平台镜像 $local_name：本机没有，发布包里也没有 images/picus-$VERSION.tar.gz。请用完整的发布包，或用 --registry 指定存放它的镜像仓库。"
    source=$local_name
  else
    docker image inspect "$name" > /dev/null 2>&1 || docker pull "$name" || die "拉取镜像 $name 失败。"
    source=$name
  fi
  [ "$source" = "$local_name" ] || docker tag "$source" "$local_name"
  [ "$source" = "$name" ] || docker tag "$source" "$name"
  PLATFORM_IMAGE_ID=$(docker image inspect -f '{{.Id}}' "$local_name") || die "无法读取平台镜像 $local_name。"
  if [ "$name" != "$local_name" ] && [ "$(docker image inspect -f '{{.Id}}' "$name")" != "$PLATFORM_IMAGE_ID" ]; then
    die "镜像 $name 与 $local_name 不是同一个镜像，无法确定要运行哪一个。请删掉本机这两个标签后重试。"
  fi
  verify_platform_id "$PLATFORM_IMAGE_ID"
  say "平台镜像：$name（$PLATFORM_IMAGE_ID）"
}

# load_platform: the offline bundle, then the platform image (PLATFORM_IMAGE_ID), once per run.
load_platform() {
  [ -z "${PLATFORM_IMAGE_ID:-}" ] || return 0
  [ -z "$BUNDLE" ] || docker load -i "$BUNDLE"
  platform_image "$REGISTRY"
}

# container_image: the immutable ID of the image the picus container was created from, which is what runs;
# fails when there is no such container.
container_image() {
  cid=$(dc ps -aq picus 2> /dev/null | head -n 1) && [ -n "$cid" ] || return 1
  docker inspect -f '{{.Image}}' "$cid" 2> /dev/null
}

point_tags() {  # point_tags <image ID> <version>: picus/picus:<version>, and the registry's name for it, become that image
  docker tag "$1" "picus/picus:$2" || return 1
  reg=$(env_get IMAGE_REGISTRY)
  [ -z "$reg" ] || docker tag "$1" "${reg}picus/picus:$2"
}

# installed_build: the image the installed version runs (its container's, else what its tag names); empty when unknown.
installed_build() {
  container_image || docker image inspect -f '{{.Id}}' "$(env_get IMAGE_REGISTRY)picus/picus:$VERSION" 2> /dev/null || true
}

# refuse_other_build <installed image ID>: run after platform_image. A same-version package of another build
# is refused before any file, service or database changes, with the tags pointed back at the installed one.
refuse_other_build() {
  [ -n "$1" ] && [ "$1" != "$PLATFORM_IMAGE_ID" ] || return 0
  if point_tags "$1" "$VERSION"; then
    kept="镜像标签已改回已安装的构建，服务、文件和数据库都没有改动。"
  else
    kept="服务、文件和数据库都没有改动，但镜像标签没能改回已安装的构建，请手动执行 docker tag $1 picus/picus:$VERSION（有镜像仓库前缀时，带前缀的标签也要改）。"
  fi
  die "同版本 $VERSION 的这次构建（$PLATFORM_IMAGE_ID）与已安装的（$1）不同，请用新的版本号（例如下一个 rc）打包。$kept"
}

# The PostgreSQL system identifier is stable across restarts, logical restores
# and database renames. Check the actual bind source, not a Docker volume that
# may still refer to an old mount. PGDATA is normally private to uid postgres.
disk_database_id() {
  if [ -x "$1" ]; then
    if [ -s "$1/PG_VERSION" ]; then
      od -An -tu8 -N8 "$1/global/pg_control"
    else
      entries=$(ls -A "$1") && [ -z "$entries" ] && printf 'empty\n'
    fi
  else
    # --mount fails on a missing source. Neither create nor relabel the path.
    docker run --rm --network none --pull never --user 0 --entrypoint sh \
      --mount "type=bind,src=$1,dst=/pg,readonly" "${2:-picus/picus:$(installed_version)}" \
      -ec 'if [ -s /pg/PG_VERSION ]; then od -An -tu8 -N8 /pg/global/pg_control
           else entries=$(ls -A /pg); test -z "$entries" && echo empty; fi'
  fi
}

# shellcheck disable=SC2016 # expanded in the database container
live_database_id() {
  printf '%s\n' 'SELECT system_identifier FROM pg_control_system();' | {
    if [ -n "$legacy_data" ] || { [ -n "$DATA_BOOTSTRAP" ] && [ -n "$disk_id" ]; }; then
      # A legacy or interrupted install has no completed site identity.
      # Use the service address, not a passwordless local socket. Only the
      # container shell expands the password, never the host or Docker argv.
      pg 'PGPASSWORD="$POSTGRES_PASSWORD" psql -w -h postgres -U "$POSTGRES_USER" -d postgres -X -q -At -v ON_ERROR_STOP=1'
    else
      pg 'psql -U "$POSTGRES_USER" -d postgres -X -q -At -v ON_ERROR_STOP=1'
    fi
  } | grep -Ex '[1-9][0-9]{0,19}'
}

check_active_database() {
  [ -n "$disk_id" ] || [ -n "$DATA_BOOTSTRAP" ] || return 0
  active_database_id=$(live_database_id) || die "无法在原站点验证 PostgreSQL 身份，已中止操作。"
  [ -z "$disk_id" ] || [ "$active_database_id" = "$disk_id" ] ||
    die "运行中的 PostgreSQL 身份与数据盘不符，已中止操作。"
}

install_fingerprint() (
  cd "$DIR" || exit 1
  sums=$(sha256sum VERSION application.yaml .compose.env) || exit 1
  printf '%s\n' "$sums" | sha256sum | awk '{print $1}'
)

write_data_identity() {
  printf '%s %s%s\n' "$volume_id" "$1" "${DATA_BOOTSTRAP:+ $DATA_BOOTSTRAP}" > "$DIR/.picus-data"
}

check_data_root() {
  [ -s "$ENVF" ] || die "缺少 .compose.env，无法核对原数据目录。"
  data_root=$(env_get DATA_ROOT)
  legacy_data="" DATA_BOOTSTRAP="" disk_id=""
  if [ -z "$data_root" ]; then
    [ ! -e "$DIR/.picus-data" ] || die "独立数据目录设置缺失，请核对原配置和挂载。"
    return 0
  fi
  case $data_root in /*?*) ;; *) die "独立数据目录路径无效。" ;; esac
  case :$(env_get COMPOSE_FILE): in *:compose.datadir.yaml:*) ;; *) die "独立数据卷配置缺失。" ;; esac
  for v in picus postgres; do
    [ -d "$data_root/$v" ] && [ ! -L "$data_root/$v" ] ||
      die "独立数据目录缺少原有的 $v 目录，请挂回原数据盘后重试。"
  done
  marker=$data_root/.picus-volume
  [ ! -L "$marker" ] || die "数据盘标识不能是符号链接。"
  if [ ! -e "$DIR/.picus-data" ] && [ ! -e "$marker" ] &&
    { [ "$CMD" = upgrade ] || [ "$CMD" = upgrade-check ]; } && ! release_ge "$(installed_version)" 0.1.7-0; then
    # The old installer wrote no marker. Only an upgrade can enrol an
    # existing cluster after checking its live identity and Picus lineage.
    legacy_data=1
  else
    [ -f "$DIR/.picus-data" ] && [ -f "$marker" ] &&
      read -r volume_id database_id DATA_BOOTSTRAP < "$DIR/.picus-data" &&
      [ "${#volume_id}" -eq 32 ] && [ "$(cat "$marker")" = "$volume_id" ] ||
      die "独立数据盘标识缺失或不匹配，请挂回原数据盘后重试。"
    if [ -n "$DATA_BOOTSTRAP" ]; then
      [ "$CMD" = install ] && [ "$DATA_BOOTSTRAP" = "$(install_fingerprint)" ] ||
        die "首次安装尚未完成。请挂回原数据盘，恢复原版本和配置后重新执行 install。"
    fi
    case $database_id in
      initialize) [ -n "$DATA_BOOTSTRAP" ] || die "缺少首次安装记录，拒绝初始化。" ;;
      '' | 0 | *[!0-9]*) die "数据库身份记录无效，请核对原安装和数据盘。" ;;
    esac
  fi
  case $CMD in
    upgrade-check | rollback-check)
      if [ ! -x "$data_root/postgres" ]; then
        warn "当前用户不能直接读取 PostgreSQL 数据目录，正式操作时将通过只读挂载核对数据库身份。"
        return 0
      fi ;;
  esac
  # The first uint64 of PostgreSQL's control file is system_identifier,
  # in the native byte order of the server on this host.
  disk_id=$(disk_database_id "$data_root/postgres" "${1:-}" | tr -d ' \n')
  if [ -n "$DATA_BOOTSTRAP" ] && [ "$database_id" = initialize ] && [ "$disk_id" = empty ]; then
    disk_id=""
    return 0
  fi
  case $disk_id in '' | 0 | *[!0-9]*) die "未找到已初始化的 PostgreSQL，请检查原数据盘及访问权限，禁止重新初始化。" ;; esac
  [ -n "$legacy_data" ] || [ "$database_id" = initialize ] || [ "$disk_id" = "$database_id" ] ||
    die "数据盘上的 PostgreSQL 身份与安装记录不符，请挂回原数据盘后重试。"
}

check_site_database() {
  host=$(database_host "$(installed_version)" "$DIR/application.yaml") || exit 1
  if [ "$host" = postgres ]; then
    if [ "$POS" = picus ]; then check_active_database; fi
    check_lineage "" "请检查原数据库。"
  fi
}

has_data() { # fail closed if an existing PGDATA is unreadable to the installer
  [ -n "$1" ] || return 1
  if [ -e "$1/.picus-volume" ] || [ -L "$1/.picus-volume" ] || [ -L "$1/postgres" ]; then return 0; fi
  [ -e "$1/postgres" ] || return 1
  contents=$(ls -A "$1/postgres" 2>/dev/null) || return 0
  [ -n "$contents" ]
}

register_data_root() { # existing system identifier, or initialize for the first install
  volume_id=$(randhex 32)
  [ "${#volume_id}" -eq 32 ] || die "无法生成数据盘标识。"
  (umask 077; set -C
    printf '%s\n' "$volume_id" > "$data_root/.picus-volume" &&
      write_data_identity "$1"
  ) || die "不能写入数据盘标识，已停止操作，请核对原安装目录与挂载。"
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
  data_root=$DATA_ROOT
  DATA_BOOTSTRAP=$(install_fingerprint) && [ "${#DATA_BOOTSTRAP}" -eq 64 ] || die "无法记录首次安装配置。"
  register_data_root initialize
}

# Read the same volumes when picus is stopped, without running picus-config
# (it would overwrite the very configuration we need to compare).
picus_volume() {
  running=$(dc ps --status running --services 2> /dev/null) || return 1
  if printf '%s\n' "$running" | grep -qx picus; then
    dc exec -T picus "$@"
  else
    entrypoint=$1
    shift
    dc run --rm --no-deps -T --entrypoint "$entrypoint" picus "$@"
  fi
}

backup_config_sum=""
check_backup_config() {
  [ -s "$ENVF" ] && [ -s "$DIR/application.yaml" ] &&
    applied=$(picus_volume sha256sum /etc/picus/application.yaml 2> /dev/null) &&
    disk=$(sha256sum < "$DIR/application.yaml") &&
    [ "${applied%% *}" = "${disk%% *}" ] &&
    [ "${backup_config_sum:-$disk}" = "$disk" ] ||
    die "无法确认 application.yaml 与已应用的配置一致。请核对 picus-config 卷，改回已应用的配置，或确认变更后执行 sh $DIR/install.sh apply，再重试。"
  backup_config_sum=$disk
}

backup_target() {
  check_backup_config
  backup_db_host=$(picus_volume picus config get database.host 2> /dev/null) && [ -n "$backup_db_host" ] ||
    die "无法从已应用的配置确认数据库目标。请检查本地平台镜像和 picus-config 卷，再重试。"
}

backup_readable() (  # backup_readable <directory> <database host>
  for f in application.yaml picus-data.tar; do
    [ -f "$1/$f" ] && [ ! -L "$1/$f" ] && [ -s "$1/$f" ] || exit 1
  done
  [ ! -L "$1/db.dump" ] && [ ! -L "$1/EXTERNAL_DATABASE" ] &&
    tar -tf "$1/picus-data.tar" > /dev/null 2>&1 || exit 1
  if [ "$2" = postgres ]; then
    [ -f "$1/db.dump" ] && [ -s "$1/db.dump" ] && [ ! -e "$1/EXTERNAL_DATABASE" ] || exit 1
    # A truncated payload can still have a complete table of contents. Decode
    # the new dump once, before publishing VERSION or retiring any older copy.
    if [ "$1" = "$BACKUP_PATH" ]; then
      pg 'pg_restore --exit-on-error --file=/dev/null' < "$1/db.dump" > /dev/null 2>&1
    else
      pg 'pg_restore -l' < "$1/db.dump" > /dev/null 2>&1
    fi
  else
    [ -f "$1/EXTERNAL_DATABASE" ] && [ ! -e "$1/db.dump" ]
  fi
)

# Compare both files after the retention scan without decoding them again.
backup_archive_stat() {  # backup_archive_stat <database host>
  if [ "$1" = postgres ]; then set -- db.dump EXTERNAL_DATABASE; else set -- EXTERNAL_DATABASE db.dump; fi
  [ ! -e "$BACKUP_PATH/$2" ] && [ ! -L "$BACKUP_PATH/$2" ] &&
    stat -c '%d:%i:%s:%y:%z' "$BACKUP_PATH/picus-data.tar" "$BACKUP_PATH/$1"
}

do_backup() {  # do_backup <parent directory> [upgrade] [database host]; sets BACKUP_PATH
  mkdir -p "$1" || return 1
  BACKUP_PATH=$(cd "$1" && pwd -P)/picus-backup-$(date +%Y%m%d-%H%M%S)
  (umask 077 && mkdir "$BACKUP_PATH") || return 1
  if [ "${2:-}" = upgrade ]; then
    (umask 077 && printf '%s\n' "$$" > "$BACKUP_PATH/UPGRADE") || return 1
  fi
  if [ "${3:-postgres}" = postgres ]; then
    say "备份数据库到 $BACKUP_PATH ……"
    # A plain redirect, not a pipe, so the exit status is pg_dump's.
    # shellcheck disable=SC2016 # expanded in the container
    if ! (umask 077 && pg 'pg_dump -U "$POSTGRES_USER" -d "$POSTGRES_DB" -Fc' > "$BACKUP_PATH/db.dump"); then
      rm -rf "$BACKUP_PATH"
      warn "数据库备份失败（postgres 在运行吗？sh $DIR/install.sh status 查看）。"
      return 1
    fi
  else
    say "备份平台数据卷到 $BACKUP_PATH ……"
    : > "$BACKUP_PATH/EXTERNAL_DATABASE" || return 1
  fi
  if ! (umask 077 && picus_volume tar -C /data -cf - . > "$BACKUP_PATH/picus-data.tar"); then
    rm -rf "$BACKUP_PATH"
    warn "平台数据卷备份失败。"
    return 1
  fi
  # Without the master key the credentials encrypted in the database cannot be read back.
  (umask 077 && cp "$DIR/application.yaml" "$BACKUP_PATH/application.yaml") || return 1
  [ ! -d "$DIR/catalog.d" ] || cp -R "$DIR/catalog.d" "$BACKUP_PATH/catalog.d" || return 1
  if [ -n "$KEEP" ] || [ "$CMD" = upgrade ]; then
    archive_stat=$(backup_archive_stat "${3:-postgres}") || return 1
  fi
  if ! backup_readable "$BACKUP_PATH" "${3:-postgres}"; then
    warn "备份 $BACKUP_PATH 的数据卷归档、数据库转储或外置库标记校验失败，已保留原备份。"
    return 1
  fi
  if [ -n "$backup_config_sum" ]; then
    check_backup_config
    cmp -s "$BACKUP_PATH/application.yaml" "$DIR/application.yaml" || die "备份过程中配置已更改，请核对后重试。"
  fi
  # VERSION is the completion marker, written only after all backup data is in place.
  copy_build_info "$DIR" "$BACKUP_PATH" || return 1
  installed_version > "$BACKUP_PATH/VERSION.tmp" &&
    [ -s "$BACKUP_PATH/VERSION.tmp" ] &&
    mv "$BACKUP_PATH/VERSION.tmp" "$BACKUP_PATH/VERSION"
}

prune_backups() {  # prune_backups <dir> <keep> <database host> [upgrade]
  # The backup an upgrade can still be rolled back to is never pruned.
  keep_for_rollback=""
  if [ -d "$DIR/previous" ]; then
    keep_for_rollback=$(head -n 1 "$DIR/previous/BACKUP" 2> /dev/null) && [ -d "$keep_for_rollback" ] ||
      { warn "无法确认 previous/BACKUP 指向的备份，跳过轮转。"; return 0; }
  fi
  backup_dir=$1 backup_keep=$2 backup_host=$3 backup_kind=${4:-}
  set --
  for d in "$backup_dir"/picus-backup-[0-9][0-9][0-9][0-9][0-9][0-9][0-9][0-9]-[0-9][0-9][0-9][0-9][0-9][0-9]; do
    [ -d "$d" ] && [ ! -L "$d" ] && [ ! -L "$d/UPGRADE" ] || continue
    if [ "$backup_kind" = upgrade ]; then
      [ -f "$d/UPGRADE" ] || continue
    else
      [ ! -e "$d/UPGRADE" ] && [ "$d" != "$keep_for_rollback" ] || continue
    fi
    [ -f "$d/VERSION" ] && [ ! -L "$d/VERSION" ] && [ -s "$d/VERSION" ] || continue
    [ "$d" = "$BACKUP_PATH" ] || backup_readable "$d" "$backup_host" || continue
    set -- "$@" "$d"
  done
  total=$#
  removed=0
  # Inspecting older archives can take time. Recheck before the first deletion.
  if [ "$total" -gt "$backup_keep" ] || [ "$backup_kind" = upgrade ]; then
    check_backup_config
    current_stat=$(backup_archive_stat "$backup_host") && [ "$current_stat" = "$archive_stat" ] &&
      [ -s "$BACKUP_PATH/VERSION" ] &&
      cmp -s "$DIR/application.yaml" "$BACKUP_PATH/application.yaml" ||
      die "本次备份文件已改变或不完整，已停止轮转。"
  fi
  # Globs expand sorted, and the names sort by time, so the oldest come first.
  for d do
    [ $((total - removed)) -gt "$backup_keep" ] || break
    [ "$d" != "$BACKUP_PATH" ] || break
    [ "$d" != "$keep_for_rollback" ] || continue
    if ! rm -rf -- "$d"; then
      warn "无法删除旧备份 $d。"
      break
    fi
    removed=$((removed + 1))
  done
  say "按保留上限 $backup_keep 删除了 $removed 个旧备份。"
}

pg_up() {  # restoring needs postgres even when the platform is down
  original_pg=""
  case $CMD in
    upgrade | rollback)
      # Compose up can recreate a stopped database from a moved local tag,
      # even with --pull never. Only start the site's original container.
      original_pg=$(dc ps -aq postgres) || return 1
      case $original_pg in
        '' | *[[:space:]]*) die "无法唯一确认原站点的 PostgreSQL 容器，已中止操作。" ;;
      esac
      pg_state=$(docker inspect -f '{{.Name}} {{.State.Running}}' "$original_pg") || return 1
      case $pg_state in
        '/postgres true') ;;
        '/postgres false') docker start "$original_pg" > /dev/null || return 1 ;;
        *) die "原站点的 PostgreSQL 容器名称不符，已中止操作。" ;;
      esac ;;
    *) pg_healthy || dc up -d --pull never --no-build --no-deps postgres || return 1 ;;
  esac
  n=0
  until pg_healthy "$original_pg"; do
    n=$((n + 1))
    [ "$n" -lt 40 ] || return 1
    sleep 3
  done
  check_active_database
}

# Core tables counted in the restored scratch database and again once the platform runs on it: their records
# must all still be there. A table this version does not have is left out.
COUNT_SQL="SELECT t, (xpath('/row/n/text()', query_to_xml(format('SELECT count(*) AS n FROM public.%I', t), false, true, '')))[1]
  FROM unnest(ARRAY['goose_db_version', 'users', 'devices', 'incidents']) AS t WHERE to_regclass('public.' || t) IS NOT NULL;"

# The lineage value must match store.Lineage in server/internal/store/store.go.
LINEAGE_SQL="SELECT CASE
  WHEN to_regclass('public.goose_db_version') IS NULL THEN 'empty'
  WHEN NOT xpath_exists('/table/row', query_to_xml('SELECT 1 FROM public.goose_db_version WHERE version_id > 0 LIMIT 1', false, false, '')) THEN 'empty'
  WHEN to_regclass('public.schema_lineage') IS NULL THEN 'foreign'
  WHEN xpath_exists('/table/row', query_to_xml('SELECT 1 FROM public.schema_lineage WHERE lineage = ''picus-v0.1.0'' LIMIT 1', false, false, '')) THEN 'ok'
  ELSE 'foreign' END;"

# db_counts <database name or empty for the installed database>: "table rows" lines for the core tables.
# shellcheck disable=SC2016 # expanded in the container
db_counts() { printf '%s\n' "$COUNT_SQL" | pg 'psql -U "$POSTGRES_USER" -d "${1:-$POSTGRES_DB}" -X -q -At -F " " -v ON_ERROR_STOP=1' sh "$1"; }

# shellcheck disable=SC2016 # expanded in the container
db_lineage() { printf '%s\n' "$LINEAGE_SQL" | pg 'psql -U "$POSTGRES_USER" -d "${1:-$POSTGRES_DB}" -X -q -At -v ON_ERROR_STOP=1' sh "$1"; }

# An existing independent data disk may never be adopted as a new empty database.
# shellcheck disable=SC2016 # expanded in the container
check_lineage() {  # check_lineage <database name or empty> <hint if refused>
  lineage=$(db_lineage "$1") || lineage=""
  case $1:$lineage in
    *:ok) return 0 ;;
    :empty)
      [ -z "$DATA_BOOTSTRAP" ] || return 0
      [ -n "$(env_get DATA_ROOT)" ] || return 0
      reason="原数据盘中的 Picus 数据库为空，禁止重新初始化。请挂回原数据盘。" ;;
    *:empty) reason="备份里没有已初始化的 Picus 数据库，用它恢复会换掉现有数据；操作已中止，当前数据库和服务没有改动。" ;;
    *:foreign) reason="数据库不是 Picus v0.1.0 基线建立的（旧开发版本留下的库），不能在此库上升级或用它恢复；不会自动清理。" ;;
    *) reason="无法确认数据库谱系，操作已中止。" ;;
  esac
  die "$reason $2"
}

restore_lock() {
  lock=$DIR/.restore.lock
  if ! mkdir "$lock" 2> /dev/null; then
    lock_pid=$(cat "$lock/pid" 2> /dev/null || true)
    die "无法取得恢复锁 $lock（PID ${lock_pid:-未记录}）。请等当前操作结束；若确认进程和 PostgreSQL 中的切换会话都已退出，请删除锁目录中的 pid 文件并用 rmdir 移除锁目录，再重试。"
  fi
  RESTORE_LOCK=$lock
  printf '%s\n' "$$" > "$lock/pid"
  RESTORE_PROGRESS=$DIR/.restore-progress
}

# shellcheck disable=SC2016 # expanded in the container
DROP_RESTORE_DB='dropdb -U "$POSTGRES_USER" --maintenance-db=postgres --if-exists -- "$1"'
drop_restore_db() { pg "$DROP_RESTORE_DB" sh "$1"; }

shell_quote() { printf "'%s'" "$(printf '%s\n' "$1" | sed "s/'/'\\\\''/g")"; }

restore_cleanup_command() {
  printf 'docker exec postgres sh -c %s sh %s && rm -f -- %s\n' \
    "$(shell_quote "$DROP_RESTORE_DB")" "$(shell_quote "$1")" "$(shell_quote "$RESTORE_PROGRESS")"
}

write_restore_progress() {
  printf '%s\n' "$1" "$restore_db_name" "$RESTORE_PREV" "$RESTORE_SCRATCH" > "$RESTORE_PROGRESS.tmp"
  mv "$RESTORE_PROGRESS.tmp" "$RESTORE_PROGRESS"
}

check_restore_progress() {
  [ -f "$RESTORE_PROGRESS" ] || return 0
  {
    IFS= read -r phase && IFS= read -r live_name && IFS= read -r previous_name && IFS= read -r scratch_name
  } < "$RESTORE_PROGRESS" || die "恢复进度文件 $RESTORE_PROGRESS 不完整，请先检查数据库和该文件。"
  if [ "$phase" = switching ]; then
    if [ "${1:-}" = inspect ]; then
      pg_healthy || return 0
    else
      pg_up || die "上次数据库切换中断，无法连接 postgres 检查 $RESTORE_PROGRESS。"
    fi
    # shellcheck disable=SC2016 # expanded in the container
    swap_state=$(pg 'psql -U "$POSTGRES_USER" -d postgres -X -qAt -v ON_ERROR_STOP=1 -v live="$1" -v previous="$2" -v scratch="$3"' \
      sh "$live_name" "$previous_name" "$scratch_name" <<'SQL'
SELECT CASE WHEN EXISTS (SELECT 1 FROM pg_database WHERE datname = :'live') THEN
  CASE WHEN EXISTS (SELECT 1 FROM pg_database WHERE datname = :'scratch')
            AND NOT EXISTS (SELECT 1 FROM pg_database WHERE datname = :'previous') THEN 'before'
       WHEN EXISTS (SELECT 1 FROM pg_database WHERE datname = :'previous')
            AND NOT EXISTS (SELECT 1 FROM pg_database WHERE datname = :'scratch') THEN 'after' END
  END;
SQL
    ) || die "无法核实上次数据库切换，请检查 $RESTORE_PROGRESS。"
    if [ "$swap_state" = before ]; then
      [ "${1:-}" != inspect ] || return 0
      say "上次数据库切换未提交，正式库 $live_name 仍在。清理临时库后继续。"
      drop_restore_db "$scratch_name"
      rm -f "$RESTORE_PROGRESS"
      return 0
    fi
    [ "$swap_state" != after ] || phase=switched
  fi
  [ "$phase" = switched ] || die "上次数据库切换中断（阶段 $phase）。请在 PostgreSQL 的 pg_database 中核对正式库 $live_name、保留的原库 $previous_name 和临时库 $scratch_name。"
  # shellcheck disable=SC2016 # printed for execution in the PostgreSQL container
  revert_sql='psql -U "$POSTGRES_USER" -d postgres -X -v ON_ERROR_STOP=1 -1 -f - -v live="$1" -v scratch="$2" -v previous="$3"'
  cat >&2 <<EOF
错误：上次数据库切换中断。正式库 $live_name 已换成备份，原库为 $previous_name。请选择一条处理路径。
继续：完成上次恢复或回退的文件和数据卷步骤，确认平台和当前库正常后，执行：
  $(restore_cleanup_command "$previous_name")
复原：停止平台，把当前库另存为 $scratch_name，再把原库换回正式库名。执行：
  docker stop picus &&
  docker exec -i postgres sh -c $(shell_quote "$revert_sql") sh $(shell_quote "$live_name") $(shell_quote "$scratch_name") $(shell_quote "$previous_name") <<'PICUS_SQL' &&
ALTER DATABASE :"live" RENAME TO :"scratch";
ALTER DATABASE :"previous" RENAME TO :"live";
PICUS_SQL
  rm -f -- $(shell_quote "$RESTORE_PROGRESS")
若上次操作已更换平台版本、配置或数据卷，先将它们还原到与原库匹配的状态，再执行 sh $(shell_quote "$DIR/install.sh") start。
EOF
  exit 1
}

finish_restore() {
  [ -z "$RESTORE_PREV" ] || drop_restore_db "$RESTORE_PREV"
  RESTORE_SCRATCH=""
  rm -f "$RESTORE_PROGRESS"
}

# Restores into a scratch database first, so a bad backup never costs the current one. Sets RESTORED_COUNTS.
# The caller starts the platform afterwards; the platform data volume and catalog.d are the caller's business.
# shellcheck disable=SC2016 # the database commands expand POSTGRES_USER and POSTGRES_DB in the container
restore_db() {
  pg_up || die "postgres 没有就绪，无法恢复（sh $DIR/install.sh logs postgres 查看日志）。"
  pg 'pg_restore -l' < "$1/db.dump" > /dev/null ||
    die "备份损坏或不完整：$1/db.dump 无法解析。"
  restore_db_name=$(env_get POSTGRES_DB)
  restore_id=$(date +%Y%m%d%H%M%S)_$$
  restore_suffix=_prev_$restore_id
  restore_prefix=$restore_db_name
  while [ "$(printf '%s' "$restore_prefix$restore_suffix" | wc -c)" -gt 63 ]; do restore_prefix=${restore_prefix%?}; done
  RESTORE_PREV=$restore_prefix$restore_suffix
  scratch=picus_restore_$restore_id
  say "在临时库里恢复 $1 ……"
  pg 'createdb -U "$POSTGRES_USER" --maintenance-db=postgres -O "$POSTGRES_USER" -- "$1"' sh "$scratch"
  RESTORE_SCRATCH=$scratch
  if ! pg 'pg_restore -U "$POSTGRES_USER" -d "$1" --no-owner --exit-on-error --single-transaction' sh "$scratch" < "$1/db.dump"; then
    die "备份 $1 恢复失败。"
  fi
  check_lineage "$scratch" "请换用 Picus v0.1.0 基线或其后续版本生成的备份。"
  RESTORED_COUNTS=$(db_counts "$scratch") || RESTORED_COUNTS=""
  pg 'psql -U "$POSTGRES_USER" -d "$1" -X -q -v ON_ERROR_STOP=1' sh "$scratch" <<'SQL'
INSERT INTO public.jobs (kind, args, max_attempts, run_at)
VALUES ('database_restore_pending', '{}', 1, 'infinity');
SQL
  restore_prefix_hint=${2-${FAIL_HINT:-}}
  write_restore_progress switching
  FAIL_HINT="${restore_prefix_hint:+$restore_prefix_hint
}数据库切换尚未确认提交。重跑 ${CMD:-restore} 会检查进度并在未提交时继续。确认正式库仍是原库后，也可用 sh $(shell_quote "$DIR/install.sh") start 恢复平台运行。"
  say "用恢复好的数据库替换当前数据库……"
  dc stop picus
  pg 'psql -U "$POSTGRES_USER" -d postgres -X -q -v ON_ERROR_STOP=1 -1 -f - -v live="$POSTGRES_DB" -v previous="$1" -v scratch="$2"' \
    sh "$RESTORE_PREV" "$scratch" <<'SQL'
ALTER DATABASE :"live" RENAME TO :"previous";
ALTER DATABASE :"scratch" RENAME TO :"live";
SQL
  write_restore_progress switched
  FAIL_HINT="${restore_prefix_hint:+$restore_prefix_hint
}数据库已切换，进度见 $RESTORE_PROGRESS。重跑 restore 或 rollback 可查看复原命令。确认平台和当前库正常后，可执行以下命令收尾：
  $(restore_cleanup_command "$RESTORE_PREV")"
}

# replace_data <backup dir> [rollback]: stage a full restore. Rollback extracts directly onto the
# volume and keeps the original skills on hand until extraction and retention succeed.
replace_data() {
  dc run --rm --no-deps -T --user 0 --entrypoint sh picus -c '
    set -eu
    cd "$1"
    if [ "$2" = rollback ]; then
      old=$(mktemp -d .picus-skills-old.XXXXXX)
      kept=
      had_skills=no
      if [ -e skills ] || [ -L skills ]; then had_skills=yes; fi
      restore_skills() {
        if [ -e "$old/skills" ] || [ -L "$old/skills" ]; then
          if [ -n "$kept" ]; then
            for f in "$kept"/* "$kept"/.[!.]* "$kept"/..?*; do
              [ -d "$f" ] || continue
              mv "$f" "$old/skills/" || return 1
            done
            rmdir "$kept" || return 1
          fi
          rm -rf skills && mv "$old/skills" skills || return 1
        elif [ "$had_skills" = no ]; then
          rm -rf skills || return 1
        fi
        rmdir "$old"
      }
      trap '\''restore_skills || printf "恢复原技能目录失败，原文件仍保存在 %s/%s 和 %s\n" "$1" "$old" "${kept:-无留存目录}" >&2'\'' 0
      trap '\''exit 129'\'' HUP
      trap '\''exit 130'\'' INT
      trap '\''exit 143'\'' TERM
      if [ "$had_skills" = yes ]; then mv skills "$old/skills"; fi
      tar -xf -
      if [ -d "$old/skills" ] && [ ! -L "$old/skills" ]; then
        for f in "$old"/skills/* "$old"/skills/.[!.]* "$old"/skills/..?*; do
          [ -d "$f" ] && [ ! -L "$f" ] || continue
          name=${f##*/}
          if [ ! -L skills ] && [ -d "skills/$name" ] && [ ! -L "skills/$name" ]; then continue; fi
          if [ -z "$kept" ]; then
            kept=$(mktemp -d "skills.bak-$(date +%Y%m%d-%H%M%S).XXXXXX")
          fi
          mv "$f" "$kept/"
        done
      fi
      trap - 0 HUP INT TERM
      rm -rf "$old"
      if [ -n "$kept" ]; then printf "%s/%s\n" "$1" "$kept"; fi
      exit 0
    fi
    stage=$(mktemp -d .picus-restore.XXXXXX)
    trap '\''rm -rf "$stage"'\'' 0
    tar -C "$stage" -xf -
    for f in * .[!.]* ..?*; do
      if [ "$f" != "$stage" ] && { [ -e "$f" ] || [ -L "$f" ]; }; then rm -rf "$f"; fi
    done
    for f in "$stage"/* "$stage"/.[!.]* "$stage"/..?*; do
      [ -e "$f" ] || [ -L "$f" ] || continue
      mv "$f" .
    done' sh /data "${2:-full}" < "$1/picus-data.tar"
}

# put_catalog <directory>|"": catalog.d becomes exactly that directory, or absent when none is given. A
# different current one is kept aside as catalog.d.bak-<time> (renamed in place, so the UI files the
# platform owns inside it move along even when the installer may not delete them).
put_catalog() {
  if [ -n "$1" ]; then
    rm -rf "$DIR/catalog.d.tmp"
    cp -R "$1" "$DIR/catalog.d.tmp"
  fi
  if [ -d "$DIR/catalog.d" ]; then
    if [ -n "$1" ] && diff -r "$1" "$DIR/catalog.d" > /dev/null 2>&1; then
      rm -rf "$DIR/catalog.d.tmp"
      return 0
    fi
    CATALOG_KEPT=$DIR/catalog.d.bak-$(date +%Y%m%d-%H%M%S)
    mv "$DIR/catalog.d" "$CATALOG_KEPT"
  fi
  [ -z "$1" ] || mv "$DIR/catalog.d.tmp" "$DIR/catalog.d"
}

# replace_catalog <backup dir>: catalog.d becomes the backup's as a whole. A backup without catalog.d leaves
# the current one alone: it may come from a version without the directory.
replace_catalog() {
  [ ! -d "$1/catalog.d" ] || put_catalog "$1/catalog.d"
}

# backup_skills <backup dir>: how many skill directories (with a SKILL.md) the backup has in /data/skills.
backup_skills() {
  # Listed first, so a damaged archive fails here rather than vanishing into the pipe.
  list=$(tar -tf "$1/picus-data.tar") || return 1
  printf '%s\n' "$list" | awk '{ sub(/^\.\//, ""); n = split($0, p, "/") }
    n == 3 && p[1] == "skills" && p[3] == "SKILL.md" && p[2] !~ /^\./ { c++ } END { print c + 0 }'
}

# check_full_backup <backup dir> <installed version>: a full restore changes nothing unless the backup is
# complete, of this version, needs no other master key and its catalog.d passes this version's check.
# Sets EXPECTED_SKILLS.
check_full_backup() {
  for f in db.dump picus-data.tar application.yaml VERSION; do
    [ -f "$1/$f" ] || die "$1 里没有 $f，不是完整备份，不能 --full 恢复（不加 --full 只恢复数据库）。"
  done
  b=$(head -n 1 "$1/VERSION" | tr -d ' \r\n')
  [ "$b" = "$2" ] || die "备份来自 Picus ${b:-未知版本}，当前安装的是 $2：完整恢复要求同一版本。请先用 Picus $b 的发布包安装，恢复后再 upgrade。"
  [ "$VERSION" = "$2" ] || die "完整恢复请用安装目录里的脚本执行：sh $DIR/install.sh restore $1 --full"
  EXPECTED_SKILLS=$(backup_skills "$1") || die "备份损坏或不完整：$1/picus-data.tar 无法解析。"
  theirs=$(picus_cli "$2" "$1/application.yaml" config get security.master_key) ||
    die "$1/application.yaml 无法读取（见上面）。"
  ours=$(picus_cli "$2" "$DIR/application.yaml" config get security.master_key)
  if [ "$theirs" != "$ours" ]; then
    [ -n "$theirs" ] ||
      die "备份里没有设 security.master_key（主密钥在平台数据卷里，随数据卷恢复），当前 $DIR/application.yaml 却设了：请把它清空，执行 sh $DIR/install.sh apply 后重新恢复。"
    die "备份里的 security.master_key 与 $DIR/application.yaml 不同，恢复后解不开备份里加密保存的凭据。请把 $1/application.yaml 里的 security.master_key 写进 $DIR/application.yaml，执行 sh $DIR/install.sh apply 后重新恢复。"
  fi
  cmp -s "$1/application.yaml" "$DIR/application.yaml" ||
    warn "备份里的 application.yaml 与 $DIR/application.yaml 还有别的不同：恢复不改 application.yaml，需要时对照 $1/application.yaml 自行修改后执行 apply。"
  if [ -d "$1/catalog.d" ]; then
    CATALOG_SRC=$1/catalog.d
    check_catalog "$2" > /dev/null || die "备份里的 $1/catalog.d 通不过 Picus $2 的校验（见上面），什么都没有改动。"
    CATALOG_SRC=""
  else
    warn "备份里没有 catalog.d，恢复时保留当前的 $DIR/catalog.d。"
  fi
}

# compare_counts <before> <now>: the tables whose records are fewer now, one per line; fails when there are any.
compare_counts() {
  printf '%s\n' "$1" | NOW=$2 awk '
    BEGIN { n = split(ENVIRON["NOW"], l, "\n"); for (i = 1; i <= n; i++) if (split(l[i], f, " ") == 2) c[f[1]] = f[2] }
    NF == 2 && (!($1 in c) || c[$1] + 0 < $2 + 0) { printf "%s：备份里 %s 条，现在%s\n", $1, $2, ($1 in c) ? " " c[$1] " 条" : "没有这张表"; bad = 1 }
    END { exit bad }'
}

# skills_verdict <expected> <output of picus skills check>: "ok <loaded>" or "bad <loaded>". Every skill directory
# the backup had in /data/skills is either loaded or named as skipped; one the platform cannot read is a failure,
# one that breaks the skill rules is not (it was skipped on the old machine too).
skills_verdict() {
  printf '%s\n' "$2" | awk -v want="$1" -v d="/data/skills（用户）：可用 " '
    index($0, d) == 1 { s = substr($0, index($0, d) + length(d)); sub(/[^0-9].*/, "", s); loaded = s + 0; seen = 1 }
    index($0, "  /data/skills/") == 1 {
      # A skill is named on one line per problem: each directory counts once.
      s = substr($0, 16); i = index(s, "："); if (i) s = substr(s, 1, i - 1); sub(/\/.*/, "", s)
      if (!(s in skip)) { skip[s] = 1; skipped++ }
      if (index($0, "无法")) unreadable = 1
    }
    END { print ((seen && !unreadable && loaded + skipped >= want) ? "ok" : "bad"), loaded + 0 }'
}

# verify_restore: after a full restore, with the platform running. Each failed check is named.
verify_restore() {
  say "恢复后验证："
  failed=""
  if out=$(check_catalog "$(installed_version)" 2>&1); then
    say "  [通过] 规则：catalog.d 校验通过，平台已按它启动"
  else
    say "  [不通过] 规则：catalog.d 校验不通过"
    printf '%s\n' "$out" | sed 's/^/           /'
    failed="$failed 规则"
  fi

  out=$(dc exec -T picus picus skills check 2>&1) || true
  # shellcheck disable=SC2046 # two words: the verdict and the count
  set -- $(skills_verdict "$EXPECTED_SKILLS" "$out")
  if [ "$1" = ok ]; then
    say "  [通过] 技能：备份里有 $EXPECTED_SKILLS 个自定义技能，平台可用 $2 个"
  else
    say "  [不通过] 技能：备份里有 $EXPECTED_SKILLS 个自定义技能，平台可用 $2 个"
    failed="$failed 技能"
  fi
  # What the check found skipped, and why, is worth reading either way.
  printf '%s\n' "$out" | grep -v '：可用 [0-9]* 个$' | sed '/^$/d; s/^/           /' || true

  now=$(db_counts "") || now=""
  if [ -z "$RESTORED_COUNTS" ] || [ -z "$now" ]; then
    say "  [不通过] 数据库：无法统计核心表的记录数"
    failed="$failed 数据库"
  elif lost=$(compare_counts "$RESTORED_COUNTS" "$now"); then
    say "  [通过] 数据库：$(printf '%s\n' "$RESTORED_COUNTS" | awk 'NF == 2 { s = s (s == "" ? "" : "，") $1 " " $2 " 条" } END { print s }')"
  else
    say "  [不通过] 数据库：核心表的记录少了"
    printf '%s\n' "$lost" | sed 's/^/           /'
    failed="$failed 数据库"
  fi

  # The bundled Alertmanager's volume is not in the backup: the platform republishes the restored
  # policies when it starts. Asked of the running platform, which compares what Alertmanager runs
  # with what the policies generate; nothing is sent to any receiver.
  rc=0
  out=$(dc exec -T picus picus alertmanager verify --wait 120 2>&1) || rc=$?
  case $rc in
    0) say "  [通过] 通知路由：$out" ;;
    3) say "  [需核对] 通知路由：$out" ;;
    4) say "  [跳过] 通知路由：$out" ;;
    5 | 6)
      say "  [不通过] $out"
      failed="$failed 通知路由"
      ;;
    *)
      say "  [不通过] 通知路由未验证：无法向平台查询内置 Alertmanager 的运行配置"
      printf '%s\n' "$out" | sed '/^$/d; s/^/           /'
      failed="$failed 通知路由"
      ;;
  esac
  VERIFY_FAILED=$failed
  [ -z "$failed" ]
}

FAIL_HINT="" CLEANUP="" LOKI_UNMIGRATED="" before_dependencies=""
RESTORE_LOCK="" RESTORE_PROGRESS="" RESTORE_SCRATCH="" RESTORE_PREV=""
on_exit() {
  if [ "$1" -ne 0 ] && [ -n "$before_dependencies" ]; then
    restore_failed_dependencies "$before_dependencies" || warn "升级未完成，部分原镜像标签未能复原，请核对。"
  fi
  [ -z "$CLEANUP" ] || rm -rf "$CLEANUP"
  if [ -n "$RESTORE_LOCK" ]; then
    if [ -n "$RESTORE_SCRATCH" ] && [ ! -e "$RESTORE_PROGRESS" ]; then
      drop_restore_db "$RESTORE_SCRATCH" || warn "无法清理临时库 $RESTORE_SCRATCH。"
    fi
    rm -f "$RESTORE_LOCK/pid"
    rmdir "$RESTORE_LOCK"
  fi
  [ -z "$LOKI_UNMIGRATED" ] || warn "未能迁移 Loki 的 $LOKI_UNMIGRATED，已保留目标配置中的取值。请核对 $DIR/config/loki.yaml。"
  [ "$1" -eq 0 ] || [ -z "$FAIL_HINT" ] || printf '\n%s\n' "$FAIL_HINT" >&2
}
trap 'on_exit $?' 0
# dash skips the EXIT trap on a signal unless the signal is turned into an exit.
trap 'exit 129' HUP
trap 'exit 130' INT
trap 'exit 143' TERM

cmd_install() {
  need_version
  mkdir -p "$DIR"
  check_dir install
  check_layout
  check_cli "$PKG"
  if [ -f "$DIR/application.yaml" ]; then
    HAVE_CONFIG=1
  fi
  if [ -f "$ENVF" ]; then
    installed_project=$(env_get COMPOSE_PROJECT_NAME)
    if [ -n "$installed_project" ]; then
      [ "${PROJECT-$installed_project}" = "$installed_project" ] ||
        die "该目录已有项目 $installed_project 的安装，请用 upgrade，或确认后先 uninstall。"
      PROJECT=$installed_project
    fi
    # The checks below use the settings of the last start; render refreshes them before anything starts.
    if [ -n "$HAVE_CONFIG" ]; then
      DATA_ROOT=$(env_get DATA_ROOT)
      REGISTRY=$(env_get IMAGE_REGISTRY)
      case $(env_get COMPOSE_FILE) in *external-observability*) NO_OBS=1 ;; *) NO_OBS="" ;; esac
      PORT=$(env_get HTTP_PORT) GRAFANA_PORT=$(env_get GRAFANA_PORT)
      OTLP_GRPC_PORT=$(env_get OTLP_GRPC_PORT) OTLP_HTTP_PORT=$(env_get OTLP_HTTP_PORT)
    fi
  fi
  verify_pkg
  # VERSION is written by every install and upgrade and removed only by a purge. An application.yaml without
  # it is one put here for a first install: a new machine taking over a backup's, or after a purge.
  PLACED=""
  if [ -n "$HAVE_CONFIG" ]; then
    if [ -f "$DIR/VERSION" ]; then
      current=$(installed_version)
      [ "$current" = "$VERSION" ] || die "$DIR 里已安装 Picus $current，与发布包版本 $VERSION 不同。请改用：sh $0 upgrade --dir $DIR"
      check_data_root
    elif [ -f "$ENVF" ]; then
      die "$DIR 有上次启动的设置（.compose.env），却没有 VERSION，无法确认装的是哪个版本。请把 VERSION 放回后重试；确认不要这份安装时先执行 sh $0 uninstall --dir $DIR --purge。"
    else
      PLACED=1
    fi
  elif [ -e "$ENVF" ] || [ -e "$DIR/.picus-data" ]; then
    die "原安装的 application.yaml 缺失，请恢复原配置后重试。"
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

  if [ -n "$DATA_BOOTSTRAP" ]; then
    say "继续该站点未完成的首次安装。"
  elif [ -z "$HAVE_CONFIG" ] || [ -f "$ENVF" ]; then
    if docker volume inspect "${PROJECT}_postgres-data" > /dev/null 2>&1 || has_data "$DATA_ROOT"; then
      if [ -z "$HAVE_CONFIG" ]; then
        die "项目 $PROJECT 已有数据库数据，但 $DIR 里没有 application.yaml：新生成的数据库密码对不上旧数据。
请把原来的 application.yaml 放回 $DIR 后重新执行；如果确认不要旧数据，先执行 sh $0 uninstall --dir $DIR --purge 再安装。"
      fi
      pg_up || die "postgres 没有就绪，无法检查数据库谱系（sh $DIR/install.sh logs postgres 查看日志）。"
      check_site_database
    fi
  elif [ -n "$PLACED" ]; then
    # The project and data directory are the placed application.yaml's. A first install starts on empty
    # data: a database with no install record here cannot be told to belong to this version or another.
    load_platform
    placed=$DIR/.compose.env.placed
    if ! (umask 077 && picus_cli "$VERSION" "$DIR/application.yaml" config compose-env --version "$VERSION" > "$placed"); then
      rm -f "$placed"
      die "$DIR/application.yaml 有误（见上一行），改正后重新执行。"
    fi
    placed_project=$(env_get COMPOSE_PROJECT_NAME "$placed") placed_root=$(env_get DATA_ROOT "$placed")
    rm -f "$placed"
    if docker volume inspect "${placed_project}_postgres-data" > /dev/null 2>&1 || has_data "$placed_root"; then
      die "$DIR 里没有安装记录（VERSION），项目 $placed_project 却已有数据库数据${placed_root:+（$placed_root/postgres）}，无法确认它属于哪个版本，安装已中止。
换机恢复请在空数据目录上安装，再用 restore --full 恢复备份；要沿用这份数据，请回到原来的安装目录操作。"
    fi
  fi

  # Run again over an installation of this version: only the build already installed, checked before the
  # release files are copied and before anything is started or migrated.
  if [ -n "$HAVE_CONFIG" ] && [ -f "$DIR/VERSION" ]; then
    installed_image=$(installed_build)
    load_platform
    refuse_other_build "$installed_image"
  fi

  load_platform
  if [ -z "$HAVE_CONFIG" ]; then
    write_config
    say "已生成 $DIR/application.yaml（权限 600）。"
  fi

  # A failed image preflight is still a first install. Do not publish
  # VERSION or .compose.env until the verified image set is available.
  render "$VERSION" "$DIR/.compose.env.next"
  check_fixed_config
  ENVF=$DIR/.compose.env.next
  # A placed configuration can select its own registry. Its name was still
  # unknown when we loaded the image needed to render the configuration.
  if [ -n "$PLACED" ] && [ "$(env_get IMAGE_REGISTRY)" != "$REGISTRY" ]; then
    point_tags "$PLATFORM_IMAGE_ID" "$VERSION" || die "无法登记原配置中的平台镜像标签。"
  fi
  if [ -z "$HAVE_CONFIG" ]; then
    warn "首次安装使用公开的默认管理员密码。请先限制访问，首次登录后立即改密，再开放控制台。"
  elif [ -n "$PLACED" ]; then
    warn "首次创建管理员时，security.initial_admin_password 留空会使用公开的默认密码。请先限制访问并核对初始密码。"
  fi
  delivery_notice
  DATA_ROOT=$(env_get DATA_ROOT)
  prepare_locked_images
  if [ -n "$HAVE_CONFIG" ]; then
    copy_release keep
    say "沿用已有的 $DIR/application.yaml（不覆盖；端口、数据目录、镜像仓库等设置以它为准）。"
  else
    copy_release replace
  fi
  ENVF=$DIR/.compose.env
  mv "$DIR/.compose.env.next" "$ENVF"
  if [ -n "$DATA_ROOT" ] && { [ -z "$HAVE_CONFIG" ] || [ -n "$PLACED" ]; }; then prepare_data_root; fi
  up
  wait_healthy || exit 1
  if [ -n "$DATA_BOOTSTRAP" ]; then
    check_data_root
    DATA_BOOTSTRAP=""
    check_site_database
    write_data_identity "$database_id"
  fi

  gp=$(env_get GRAFANA_PORT)
  say ""
  say "Picus $VERSION 安装完成。"
  say "  访问地址：$(access_url)"
  case $(env_get COMPOSE_FILE) in
    *external-observability*) ;;
    *) say "  Grafana：http://$(bind_host "$gp"):${gp##*:}（账号 admin，密码是 application.yaml 里的 deploy.observability.grafana_admin_password）" ;;
  esac
  say "  首次创建的管理员为 admin。请按部署文档「首次登录」核对并修改初始密码，已有账号的密码不随安装更新。"
  say "  配置文件：$DIR/application.yaml，改完执行 sh $DIR/install.sh apply。请另行备份其中的 security.master_key：没有它就解不开平台里加密保存的凭据。"
  say ""
  say "下一步：在控制台「设置 → Edge 代理」生成一次性令牌，在被管机器上执行页面给出的安装命令。"
  say "生产环境请让被管机器外连到已核验的 HTTPS 入口。"
  say ""
  say "常用命令："
  say "  sh $DIR/install.sh status      查看状态"
  say "  sh $DIR/install.sh logs [服务]  查看日志"
  say "  sh $DIR/install.sh apply       改完 application.yaml 后生效"
  say "  sh $DIR/install.sh backup      备份"
  say "  sh $DIR/install.sh stop|start  停止 / 启动"
  say "  sh <新版本发布包>/install.sh upgrade --dir $DIR   升级"
  config_notice
}

# write_config: application.yaml from the package's template, with the install options and fresh secrets.
write_config() {
  rm -f "$DIR/application.yaml.tmp"
  (
    umask 077
    DB_PASSWORD=$(randhex 32) MASTER_KEY=$(randhex 64) ALERT_WEBHOOK_TOKEN=$(randhex 48) \
      GRAFANA_ADMIN_PASSWORD=$(randhex 32) PROJECT=$PROJECT REGISTRY=$REGISTRY DATA_DIR=$DATA_ROOT HTTP_PORT=$PORT \
      GRAFANA_PORT=$GRAFANA_PORT OTLP_GRPC_PORT=$OTLP_GRPC_PORT OTLP_HTTP_PORT=$OTLP_HTTP_PORT NO_OBS=$NO_OBS awk '
      # Plain text replacement: the values are never read as patterns.
      function put(s, key,   i, v) {
        v = ENVIRON[key]; key = "@" key "@"
        while ((i = index(s, key)) > 0) s = substr(s, 1, i - 1) v substr(s, i + length(key))
        return s
      }
      {
        n = split("DB_PASSWORD MASTER_KEY ALERT_WEBHOOK_TOKEN GRAFANA_ADMIN_PASSWORD PROJECT REGISTRY DATA_DIR HTTP_PORT GRAFANA_PORT OTLP_GRPC_PORT OTLP_HTTP_PORT", keys, " ")
        for (k = 1; k <= n; k++) $0 = put($0, keys[k])
        if (ENVIRON["NO_OBS"] != "" && $0 == "    bundled: true") $0 = "    bundled: false"
        print
      }' "$PKG/application.template.yaml" > "$DIR/application.yaml.tmp"
  )
  mv "$DIR/application.yaml.tmp" "$DIR/application.yaml"
  chmod 600 "$DIR/application.yaml"
}

cmd_apply() {
  need_install
  refresh_config
  up
  # picus-config has copied the file again; the platform reads it when it starts.
  dc restart picus
  wait_healthy || exit 1
  say "已应用 $DIR/application.yaml。访问地址：$(access_url)"
}

check_upgrade_space() {
  backup_disk=$DIR/backups/upgrade
  while [ ! -e "$backup_disk" ] && [ ! -L "$backup_disk" ]; do backup_disk=$(dirname "$backup_disk"); done
  [ -d "$backup_disk" ] || die "升级备份路径的上级 $backup_disk 不是可用目录。"
  backup_fs=""
  for disk in "$backup_disk" "$DIR" "$data_root"; do
    [ -n "$disk" ] || continue
    disk_usage=$(LC_ALL=C df -Pk "$disk" 2> /dev/null) || die "无法读取 $disk 的可用磁盘空间。"
    disk_info=$(printf '%s\n' "$disk_usage" | awk '
      NR == 2 && NF >= 6 && $4 ~ /^-?[0-9]+$/ {
        printf "%.0f %s", int($4 / 1024), $1
        for (i = 6; i <= NF; i++) printf " %s", $i
        print ""
      }') || die "无法解析 $disk 的可用磁盘空间。"
    [ -n "$disk_info" ] || die "无法解析 $disk 的可用磁盘空间。"
    disk_fs=${disk_info#* }
    [ "$disk_fs" != "$backup_fs" ] || continue
    backup_fs=$disk_fs
    available_mib=${disk_info%% *}
    [ "$available_mib" -ge "$MIN_FREE_MIB" ] ||
      die "升级所需空间不足：$disk 可用 $available_mib MiB，要求至少 $MIN_FREE_MIB MiB。"
    say "升级磁盘空间：$disk 可用 $available_mib MiB，要求至少 $MIN_FREE_MIB MiB。"
  done
}

# Rebuild the manifest from the backup itself, never from paths supplied by a saved manifest.
upgrade_backup_hashes() (
  [ ! -L "$1" ] && cd "$1" || exit 1
  links=$(find . -type l -print) || exit 1
  [ -z "$links" ] || exit 1
  hashes=$(find . -type f -exec sha256sum {} +) || exit 1
  [ -n "$hashes" ] || exit 1
  printf '%s\n' "$hashes" | LC_ALL=C sort -k 2
)

check_upgrade_files() {
  need_version
  need_install
  check_cli "$PKG"
  if [ -f "$DIR/lib/.picus-cli" ]; then check_cli "$DIR"; fi
  check_existing_site_images
  check_data_root
  if [ "$CMD" = upgrade-check ]; then
    [ ! -e "$DIR/.restore.lock" ] && [ ! -e "$DIR/.restore-progress" ] ||
      die "发现恢复锁或未完成的恢复记录，请核实恢复状态后再预检。"
    [ -s "$DIR/application.yaml" ] && [ -s "$DIR/.compose.env" ] ||
      die "安装配置缺失或为空，请核对 application.yaml 和 .compose.env。"
  else
    restore_lock
    check_restore_progress
  fi
  [ "$PKG" != "$DIR" ] || die "upgrade 要从新版本的发布包目录运行，而不是安装目录。"
  [ "$PKG" != "$DIR/previous" ] || die "不要从 $DIR/previous 运行 upgrade。要回到升级前的版本，用：sh $DIR/install.sh rollback"
  from=$(installed_version)
  [ -n "$from" ] || die "无法读取已安装版本，请核对 $DIR/VERSION。"
  from_edge=$(head -n 1 "$DIR/EDGE_VERSION" 2> /dev/null || true)
  if [ "$from" = "$VERSION" ]; then
    say "将重新安装 Picus $VERSION（与当前版本相同）。"
  elif release_ge "$VERSION" "$from"; then
    say "将把 Picus 从 $from 升级到 $VERSION。"
  else
    die "发布包是 $VERSION，比已安装的 $from 旧：upgrade 不做降级。要撤销最近一次升级，用：sh $DIR/install.sh rollback"
  fi
  verify_pkg
  check_upgrade_space
}

cmd_upgrade_check() {
  check_upgrade_files
  say "升级文件预检通过。未启动服务，未检查数据库谱系、配置兼容性或回滚镜像。"
}

# Rollback creates a scratch DB from template1 via postgres. Check both as
# well as the live database, even if the upgrade will keep the same image.
# shellcheck disable=SC2016 # expanded in the database container
read_upgrade_database() {
  profile=$(pg 'psql -U "$POSTGRES_USER" -d "$POSTGRES_DB" -X -qAt -v ON_ERROR_STOP=1' <<'SQL'
SELECT current_setting('server_version_num')::int / 10000,
       CASE WHEN bool_or(datcollversion IS DISTINCT FROM pg_database_collation_actual_version(oid)) THEN 'mismatch'
            WHEN bool_or(datlocprovider <> 'c') THEN 'other'
            ELSE COALESCE(max(datcollversion), '-') END,
       COALESCE((SELECT extversion FROM pg_extension WHERE extname = 'vector'), '-')
FROM pg_database
WHERE datname IN (current_database(), 'template1', 'postgres')
HAVING bool_or(datname = 'template1') AND bool_or(datname = 'postgres');
SQL
  ) || die "无法核对原 PostgreSQL 的版本和排序规则，升级已中止。"
  IFS='|' read -r db_major db_collation db_vector <<EOF
$profile
EOF
  [ -n "$db_major" ] && [ -n "$db_collation" ] && [ -n "$db_vector" ] ||
    die "原 PostgreSQL 的版本或模板库信息不完整，升级已中止。"
  [ "$db_collation" != mismatch ] ||
    die "原 PostgreSQL 的业务库、postgres 或 template1 排序版本与实际环境不符。请先恢复匹配的数据库环境并核对索引，升级已中止。"
}

# Old releases used a moving tag. Compare the actual old container against
# the locked config, then probe a different build by immutable local ID only.
check_upgrade_database_image() (
  old=$(printf '%s\n' "$before_dependencies" |
    awk -v prefix="$(env_get IMAGE_REGISTRY "$DIR/.compose.env")pgvector/pgvector:" 'index($1,prefix)==1 {print $2}')
  target=$(awk '$2 == "core" && index($3,"pgvector/pgvector:")==1 {print $3, $4}' "$IMAGE_LOCK")
  [ -n "$old" ] && [ -n "$target" ] || die "无法确认升级前后的 PostgreSQL 镜像，升级已中止。"
  config=${target#* }
  if matches_locked_config "$old" "$config"; then exit 0; fi
  image_matches "$(env_get IMAGE_REGISTRY)${target% *}" "$config" ||
    die "待升级的 PostgreSQL 镜像与发布清单不符。"
  profile=$(docker run --rm -i --pull never --network none --read-only --entrypoint sh "${actual#* }" -es <<'PROBE'
major=$(postgres --version | awk '{print int($3)}')
libc=$(getconf GNU_LIBC_VERSION)
control=/usr/share/postgresql/$major/extension/vector.control
vector=-
if [ -r "$control" ]; then
  vector=$(awk -F"'" '/^default_version[[:space:]]*=/ {print $2}' "$control")
fi
printf '%s|%s|%s\n' "$major" "${libc#glibc }" "$vector"
PROBE
  ) || die "无法只读核对目标 PostgreSQL 的兼容性，升级已中止。"
  IFS='|' read -r major collation vector <<EOF
$profile
EOF
  [ "$db_major" = "$major" ] || die "PostgreSQL 主版本不同（$db_major → $major），请先完成数据库迁移。"
  [ "$db_collation" = - ] || [ "$db_collation" = "$collation" ] ||
    die "无法确认 PostgreSQL 排序环境兼容（原库 $db_collation，目标 glibc $collation）。请先核对数据库镜像和排序规则，升级已中止。"
  [ "$db_vector" = - ] || [ "$db_vector" = "$vector" ] ||
    die "在用的 vector 扩展版本与目标镜像不一致（$db_vector → $vector）。请先核对扩展迁移和回退兼容性，升级已中止。"
)

cmd_upgrade() {
  check_upgrade_files
  # Rollback needs the actual image even if a version tag has moved.
  before_image=$(container_image) || before_image=""
  case $before_image in
    sha256:?*) ;;
    *) die "读不到当前 picus 容器的镜像 ID。请先恢复旧容器，再执行 upgrade。" ;;
  esac
  if ! inspected_image=$(docker image inspect -f '{{.Id}}' "$before_image" 2> /dev/null) ||
    [ "$inspected_image" != "$before_image" ]; then
    die "无法确认升级前的平台镜像 $before_image。请重新加载原镜像并恢复旧容器，再执行 upgrade。"
  fi
  backup_target
  original_disk_id=$disk_id
  if [ -n "$legacy_data" ]; then
    device=$(docker volume inspect -f '{{.Options.device}}' "$(env_get COMPOSE_PROJECT_NAME)_postgres-data") &&
      [ "$device" = "$data_root/postgres" ] || die "旧站 PostgreSQL 卷与原数据目录不符，不能登记数据盘。"
  fi
  if [ "$backup_db_host" = postgres ]; then
    pg_up || die "postgres 没有就绪，无法检查数据库谱系（sh $DIR/install.sh logs postgres 查看日志）。"
    check_lineage "" "请使用空数据库重新安装，或在备份后手动删除旧开发库再安装。"
    read_upgrade_database
    say "开始前会先把数据库备份到 $DIR/backups/upgrade。"
  else
    warn "数据库为外置，升级前请自行备份；本次升级无法自动回退数据库。"
    say "开始前会先把平台数据卷备份到 $DIR/backups/upgrade。"
  fi
  if [ ! -f "$DIR/config/loki.yaml" ]; then
    warn "按安装包默认配置，Loki 将启用 7 天日志保留，更早的日志会在首次清理时删除；如需更长，先修改安装包里的 config/loki.yaml 再执行升级。修改后请按部署手册更新该文件在 SHA256SUMS 中的校验和。"
  fi
  [ -n "$YES" ] || confirm "继续吗？" y

  before_dependencies=$(site_dependency_images before) || die "无法确认升级前实际运行的依赖镜像，升级已中止。"
  [ -z "$BUNDLE" ] || docker load -i "$BUNDLE"
  platform_image "$(env_get IMAGE_REGISTRY)"
  if [ "$from" = "$VERSION" ]; then
    refuse_other_build "$before_image"
  fi
  # The new version checks application.yaml before anything changes.
  render "$VERSION" "$DIR/.compose.env.next"
  check_fixed_config
  ENVF=$DIR/.compose.env.next
  prepare_locked_images
  if [ "$backup_db_host" = postgres ]; then check_upgrade_database_image; fi
  ENVF=$DIR/.compose.env
  check_backup_config
  do_backup "$DIR/backups/upgrade" upgrade "$backup_db_host" || die "备份失败，升级已中止，什么都没有改动。"
  printf '%s' "$from" | cmp -s "$BACKUP_PATH/VERSION" - ||
    die "升级备份 $BACKUP_PATH 的 VERSION 与当前版本 $from 不符。"
  if [ "$backup_db_host" = postgres ]; then
    rollback_note="它会用 $BACKUP_PATH 恢复数据库和平台数据卷，并换回旧版本的文件。升级之后写入的数据会丢失。"
  else
    rollback_note="它会还原平台数据卷和旧版本文件。请先用外置 PostgreSQL 的升级前备份自行还原数据库。"
  fi
  save_dependency_images "$BACKUP_PATH" "$before_dependencies"
  backup_hashes=$(upgrade_backup_hashes "$BACKUP_PATH") ||
    die "无法生成升级备份 $BACKUP_PATH 的校验清单。请检查备份内是否有符号链接或不可读的文件。"

  # previous/ is what rollback needs: the old files, the old version and the backup taken just now.
  rm -rf "$DIR/previous.tmp"
  mkdir "$DIR/previous.tmp"
  copy_build_info "$BACKUP_PATH" "$DIR/previous.tmp"
  for f in "$DIR/install.sh" "$DIR/application.template.yaml" "$DIR"/compose*.yaml "$DIR/config" "$DIR/application.yaml" "$DIR/EDGE_VERSION" "$ENVF"; do
    [ ! -e "$f" ] || cp -pR "$f" "$DIR/previous.tmp/"
  done
  # catalog.d exactly as it is, or the record that there is none: rollback puts back either state.
  if [ -f "$DIR/lib/.picus-cli" ]; then
    mkdir "$DIR/previous.tmp/bin"
    for name in $CLI_FILES; do cp -p "$DIR/bin/$name" "$DIR/previous.tmp/bin/"; done
  fi
  if [ -d "$DIR/lib/images" ]; then
    mkdir -p "$DIR/previous.tmp/lib/images"
    for file in LOCK verify.sh SHA256SUMS; do cp -p "$DIR/lib/images/$file" "$DIR/previous.tmp/lib/images/"; done
    check_site_images "$DIR/previous.tmp"
  fi
  if [ -d "$DIR/catalog.d" ]; then
    cp -R "$DIR/catalog.d" "$DIR/previous.tmp/catalog.d"
  else
    : > "$DIR/previous.tmp/NO_CATALOG"
  fi
  printf '%s\n' "$from" > "$DIR/previous.tmp/VERSION"
  printf '%s\n' "$BACKUP_PATH" > "$DIR/previous.tmp/BACKUP"
  [ "$backup_db_host" = postgres ] || : > "$DIR/previous.tmp/EXTERNAL_DATABASE"
  printf '%s\n' "$before_image" > "$DIR/previous.tmp/IMAGE_ID"
  printf '%s\n' "$backup_hashes" > "$DIR/previous.tmp/BACKUP.sha256"
  printf '%s\n' 2 > "$DIR/previous.tmp/BACKUP_FORMAT"
  check_backup_config
  cmp -s "$DIR/previous.tmp/application.yaml" "$BACKUP_PATH/application.yaml" ||
    die "升级快照与备份的配置不一致，已保留原回退点。请核对配置后重试。"
  # Keep the old rollback point protected while checking the archives. If
  # this fails, previous/ still names the last known good installation.
  check_data_root
  [ "$disk_id" = "$original_disk_id" ] || die "升级期间数据盘发生变化，升级已中止。"
  prune_backups "$(dirname "$BACKUP_PATH")" 5 "$backup_db_host" upgrade
  if [ -n "$legacy_data" ]; then
    register_data_root "$disk_id"
    # Older releases did not have all the auxiliary observability volumes.
    for v in $VOLUMES; do
      case $v in picus | postgres) continue ;; esac
      [ -d "$data_root/$v" ] || mkdir "$data_root/$v"
    done
  fi
  rm -rf "$DIR/previous"
  mv "$DIR/previous.tmp" "$DIR/previous"
  before_dependencies=""
  FAIL_HINT="升级没有完成。回到 $from：
  sh $DIR/install.sh rollback
$rollback_note"
  copy_release replace
  mv "$DIR/.compose.env.next" "$ENVF"
  up
  wait_healthy || exit 1
  FAIL_HINT=""
  say ""
  say "Picus 已是 $VERSION。访问地址：$(access_url)"
  say "升级前的备份在 $BACKUP_PATH。"
  say "如需回到 $from：sh $DIR/install.sh rollback。$rollback_note"
  if [ -n "$EDGE_VERSION" ] && ! release_ge "$from_edge" "$EDGE_VERSION"; then
    say "本包推荐 Edge $EDGE_VERSION，Edge 需单独升级（见 docs/部署.md）"
  fi
  config_notice
}

# Resolve the image Compose will use for the data volume before stopping the
# platform. Use that same immutable build for the offline database marker.
rollback_platform_image() (
  [ "$(env_get IMAGE_TAG)" = "$current" ] || die "当前站点的镜像版本与已安装版本不一致。"
  ref="$(env_get IMAGE_REGISTRY)picus/picus:$current"
  actual=$(docker image inspect -f '{{.Os}}/{{.Architecture}} {{.Id}}' "$ref") ||
    die "当前站点缺少用于回退核对的镜像 $ref，请先恢复该镜像。"
  case $actual in
    "linux/$(arch) sha256:"?*) ;;
    *) die "当前站点的镜像 $ref 架构或标识不符。" ;;
  esac
  if [ -f "$DIR/lib/images/LOCK" ]; then
    PKG=$DIR VERSION=$current
    verify_image_inputs "$DIR/lib/images/LOCK"
    verify_platform_id "${actual#* }"
  fi
  printf '%s\n' "${actual#* }"
)

check_rollback_files() {
  prev=$DIR/previous
  [ ! -L "$prev" ] || die "回退目录不能是符号链接。"
  if [ -d "$prev/bin" ] || [ -L "$prev/bin" ]; then check_cli "$prev"; fi
  for f in BACKUP VERSION install.sh application.yaml .compose.env; do
    [ -f "$prev/$f" ] || die "没有可回退的升级：$prev 不存在或不完整（只有 upgrade 之后才能 rollback，且只能回退一次）。"
  done
  for key in DATA_ROOT COMPOSE_PROJECT_NAME; do
    [ "$(env_get "$key" "$prev/.compose.env")" = "$(env_get "$key")" ] ||
      die "回退快照的项目或数据目录与当前站点不符。"
  done
  bk=$(head -n 1 "$prev/BACKUP")
  to=$(head -n 1 "$prev/VERSION" | tr -d ' \r\n')
  current=$(installed_version)
  [ -n "$current" ] && [ -n "$to" ] || die "当前版本或回退目标版本为空，无法回退。"
  backup_format=$prev/BACKUP_FORMAT
  backup_manifest=$prev/BACKUP.sha256
  verified_backup=""
  if [ -e "$backup_format" ] || [ -L "$backup_format" ] ||
    [ -e "$backup_manifest" ] || [ -L "$backup_manifest" ]; then
    [ -f "$backup_format" ] && [ ! -L "$backup_format" ] &&
      [ -f "$backup_manifest" ] && [ ! -L "$backup_manifest" ] ||
      die "升级快照的备份格式或校验清单不完整。"
    if printf '%s\n' 2 | cmp -s "$backup_format" -; then
      verified_backup=2
    elif printf '%s\n' 1 | cmp -s "$backup_format" -; then
      verified_backup=1
    else
      die "升级快照的备份格式无法识别。"
    fi
    [ -n "$bk" ] || die "升级快照未记录升级备份路径。"
    backup_hashes=$(upgrade_backup_hashes "$bk") ||
      die "无法读取升级备份 $bk 的校验内容。请检查备份内是否有符号链接或不可读的文件。"
    printf '%s\n' "$backup_hashes" | cmp -s "$backup_manifest" - ||
      die "升级备份 $bk 的校验和不匹配。"
  elif [ "$CMD" = rollback-check ]; then
    warn "旧版升级快照没有备份校验清单，只能按旧版格式进行有限核验。"
  else
    warn "旧版升级快照没有备份校验清单，继续按旧版格式回退。"
  fi
  for field in BUILD_COMMIT PACKAGE_MANIFEST_DIGEST; do
    if [ -e "$prev/$field" ] || [ -L "$prev/$field" ] || { [ -n "$verified_backup" ] && [ -e "$bk/$field" ]; }; then
      [ -n "$verified_backup" ] && [ -f "$bk/$field" ] && [ -f "$prev/$field" ] && [ ! -L "$prev/$field" ] &&
        cmp -s "$prev/$field" "$bk/$field" || die "回退快照的 $field 与已校验备份不一致。"
    fi
  done
  if [ "$verified_backup" = 2 ] || [ -e "$DIR/lib/images" ] || [ -L "$DIR/lib/images" ]; then
    load_site_images
  fi
  restore_image=$(rollback_platform_image) || exit 1
  check_data_root "$restore_image"
  if [ "$verified_backup" = 2 ]; then
    if [ -e "$prev/lib/images" ] || [ -L "$prev/lib/images" ]; then check_site_images "$prev"; fi
    check_dependency_images "$bk" "$prev"
  elif [ -n "$bk" ] && [ -e "$bk/DEPENDENCY_IMAGES" ]; then
    die "依赖镜像记录与回退快照的格式不符。"
  fi
  # The program goes back by the image the platform ran before the upgrade, not by the version's tag, which
  # a reinstall may have pointed at another build.
  prev_image=$(head -n 1 "$prev/IMAGE_ID" 2> /dev/null | tr -d ' \r\n')
  case $prev_image in
    sha256:?*) ;;
    *) die "升级快照里没有可用的升级前平台镜像 ID（升级时读不到 picus 容器的镜像），无法保证回退后运行的是 $to 原来的程序，不能自动回退。" ;;
  esac
  inspected_image=$(docker image inspect -f '{{.Id}}' "$prev_image" 2> /dev/null) ||
    die "升级前运行的平台镜像 $prev_image 已不在本机，回退只能换回数据、换不回程序，已中止，什么都没有改动。先把 Picus $to 的这个镜像重新加载到本机，再执行 rollback。"
  [ "$inspected_image" = "$prev_image" ] || die "本机镜像 ID 与升级前的平台镜像 $prev_image 不匹配。"
  if [ "$CMD" = rollback-check ]; then
    if [ -f "$prev/EXTERNAL_DATABASE" ] ||
      { [ -z "$verified_backup" ] && [ -n "$bk" ] && [ -f "$bk/EXTERNAL_DATABASE" ]; }; then
      previous_db_host=external
    else
      previous_db_host=postgres
    fi
    current_db_host=$previous_db_host
  else
    backup_target
    current_db_host=$backup_db_host
    previous_db_host=$(database_host "$prev_image" "$prev/application.yaml") || exit 1
    [ "$current_db_host" = "$previous_db_host" ] ||
      die "当前已应用的数据库目标与升级前不同。请核对数据库配置后再回退。"
  fi
  rollback_db=""
  if [ -n "$verified_backup" ]; then
    db_type_error="升级备份 $bk 的数据库类型与当前配置、升级前配置或备份标记不一致。"
    if [ "$previous_db_host" = postgres ]; then
      [ "$current_db_host" = postgres ] &&
        [ ! -e "$prev/EXTERNAL_DATABASE" ] && [ ! -L "$prev/EXTERNAL_DATABASE" ] &&
        [ ! -e "$bk/EXTERNAL_DATABASE" ] && [ -f "$bk/db.dump" ] && [ -s "$bk/db.dump" ] ||
        die "$db_type_error"
      rollback_db=1
    else
      [ "$current_db_host" != postgres ] &&
        [ -f "$prev/EXTERNAL_DATABASE" ] && [ ! -L "$prev/EXTERNAL_DATABASE" ] &&
        [ -f "$bk/EXTERNAL_DATABASE" ] && [ ! -e "$bk/db.dump" ] ||
        die "$db_type_error"
    fi
    [ -s "$bk/application.yaml" ] && [ -f "$bk/picus-data.tar" ] ||
      die "升级备份 $bk 缺少完整的 application.yaml 或 picus-data.tar。"
    cmp -s "$prev/application.yaml" "$bk/application.yaml" ||
      die "升级快照的 application.yaml 与升级备份中的文件不一致。"
  elif [ "$current_db_host" = postgres ] && [ "$previous_db_host" = postgres ] && [ ! -f "$prev/EXTERNAL_DATABASE" ]; then
    rollback_db=1
    [ -n "$bk" ] && [ -f "$bk/db.dump" ] || die "没有可回退的升级：升级前的备份 $bk 里没有 db.dump。"
  elif [ -n "$bk" ]; then
    [ -f "$bk/picus-data.tar" ] || die "没有可回退的升级：升级前的备份 $bk 里没有 picus-data.tar。"
  fi
  if [ -n "$bk" ]; then
    [ -f "$bk/VERSION" ] || die "备份 $bk 缺少 VERSION，来源版本未知，无法回退到 $to。"
    backup_version=$(head -n 1 "$bk/VERSION" | tr -d ' \r\n')
    [ "$backup_version" = "$to" ] || die "备份 $bk 来自 Picus ${backup_version:-未知版本}，回退目标是 $to，版本不符。"
    if [ -f "$bk/picus-data.tar" ]; then
      tar -tf "$bk/picus-data.tar" > /dev/null || die "备份 $bk 的 picus-data.tar 无法解析。"
    fi
  fi
}

cmd_rollback_check() {
  need_install
  [ ! -e "$DIR/.restore.lock" ] && [ ! -L "$DIR/.restore.lock" ] &&
    [ ! -e "$DIR/.restore-progress" ] && [ ! -L "$DIR/.restore-progress" ] ||
    die "发现恢复锁或未完成的恢复记录，请核实恢复状态后再预检。"
  [ -s "$DIR/application.yaml" ] && [ -s "$ENVF" ] ||
    die "安装配置缺失或为空，请核对 application.yaml 和 .compose.env。"
  check_rollback_files
  cmp -s "$DIR/application.yaml" "$prev/application.yaml" ||
    warn "当前 application.yaml 与升级前不同，请在正式回退时复核数据库配置。"
  say "Picus 回退预检：$current → $to"
  say "升级前的平台镜像 ID：$prev_image"
  say "升级备份路径：${bk:-未记录}"
  if [ -n "$rollback_db" ]; then
    say "按升级备份判断，数据库为内置 PostgreSQL。"
  else
    say "按升级备份判断，数据库为外置 PostgreSQL。请先停站并禁用自启动，自行还原升级前的数据库，再用当前镜像和 previous/application.yaml 执行 --prepare-restore 取得恢复编号。"
  fi
  if [ -n "$verified_backup" ]; then
    say "升级备份 SHA-256：与清单一致。"
  else
    say "升级备份 SHA-256：旧版快照无清单。"
    if [ -z "$bk" ] || [ ! -f "$bk/picus-data.tar" ]; then
      warn "旧版快照未留下平台数据卷归档，回退时将保留当前数据卷。"
    fi
  fi
  say "回退文件和本机镜像预检通过。未核对现场数据库配置，未试恢复。"
}

cmd_rollback() {
  need_install
  restore_lock
  # An interrupted switch may already have replaced the site's files. Report
  # recovery instructions even then, but don't start postgres or drop a scratch
  # database until the rollback target, image and data disk have been verified.
  check_restore_progress inspect
  check_rollback_files
  check_restore_progress
  if [ -n "$rollback_db" ]; then
    say "将用 $bk 恢复数据库，升级之后写入的数据会丢失。"
  else
    warn "数据库为外置，rollback 不会恢复数据库。"
    [ -n "${PICUS_RESTORE_ID:-}" ] || die "外置库回退需要 PICUS_RESTORE_ID。请先停止站点并禁用自启动，自行还原升级前的外置库，再用当前镜像和升级前的配置取得恢复编号：
  docker run --rm --pull never --network $(shell_quote "$(env_get COMPOSE_PROJECT_NAME)_default") --user 0 -v $(shell_quote "$prev/application.yaml:/etc/picus/application.yaml:ro") $(shell_quote "$restore_image") --prepare-restore='实际库名'
核对备份时间、未结审批和外部回执后，执行 PICUS_RESTORE_ID='恢复编号' sh $(shell_quote "$DIR/install.sh") rollback。"
    if [ -n "$bk" ]; then
      say "将用 $bk 还原平台数据卷。"
    else
      warn "这次升级未留下平台数据卷备份，将保留当前数据卷。"
    fi
  fi
  say "将把 Picus 从 $current 回退到 $to，换回旧版本的文件、升级前的 application.yaml 和 catalog.d。"
  if [ -n "$bk" ] && [ -f "$bk/picus-data.tar" ]; then
    say "数据卷仅精确恢复 /data/skills，其余内容按备份覆盖。升级后对原有技能的修改会被备份覆盖，skills 顶层普通文件不另行留存。"
  fi
  [ -n "$YES" ] || confirm "确定吗？" rollback
  check_backup_config

  FAIL_HINT="回退没有完成。处理好问题后重新执行 sh $DIR/install.sh rollback。"
  if [ -n "$rollback_db" ]; then
    # The current database may be what broke, so failing to save it does not stop the rollback.
    do_backup "$DIR/backups" || warn "回退前的保险备份失败，继续回退。"
    restore_db "$bk"
    restore_action=--reconcile-restore
  else
    running=$(dc ps --status running --services) || die "无法确认平台已停机，外置库回退中止。"
    if printf '%s\n' "$running" | grep -qx picus; then
      die "平台仍在运行。请先停止站点并禁用自启动，再按外置库恢复流程操作。"
    fi
    restore_action="--confirm-restore=$PICUS_RESTORE_ID"
  fi
  # The old image may predate the marker. Use the current binary with the restored version's
  # database configuration, without running its migrations or starting any workers.
  docker run --rm --pull never --network "$(env_get COMPOSE_PROJECT_NAME)_default" --user 0 \
    -v "$prev/application.yaml:/etc/picus/application.yaml:ro" "$restore_image" "$restore_action" ||
    die "恢复标记核对失败，未启动旧版本。请保持停机并核对恢复目标和恢复编号。"
  if [ -n "$bk" ] && [ -f "$bk/picus-data.tar" ]; then
    skills_kept=$(replace_data "$bk" rollback) || die "平台数据卷没能恢复。请查看上面的错误。"
    [ -z "$skills_kept" ] || say "升级后新增的自定义技能已留存于平台数据卷的 $skills_kept，Picus 不会加载该目录。"
  fi
  for f in "$prev"/compose*.yaml; do
    [ ! -e "$f" ] || put_file "$f" "$DIR/${f##*/}"
  done
  [ ! -d "$prev/config" ] || replace_config "$prev/config"
  # catalog.d of before the upgrade, absent if it was: what was saved after the upgrade (from the console
  # too) must not stay on disk for the old version, nor be picked up again by the next upgrade.
  if [ -d "$prev/catalog.d" ]; then
    put_catalog "$prev/catalog.d"
  elif [ -f "$prev/NO_CATALOG" ]; then
    put_catalog ""
  else
    warn "升级快照里没有记录升级前的 catalog.d，保留现有的 $DIR/catalog.d。"
  fi
  # The application.yaml of before the upgrade: the old version may not know keys added since.
  (umask 077 && put_file "$prev/application.yaml" "$DIR/application.yaml")
  put_file "$prev/.compose.env" "$ENVF"
  if [ -f "$prev/EDGE_VERSION" ]; then put_file "$prev/EDGE_VERSION" "$DIR/EDGE_VERSION"; else rm -f "$DIR/EDGE_VERSION"; fi
  point_tags "$prev_image" "$to" || die "无法把镜像标签 picus/picus:$to 指回升级前的镜像 $prev_image。"
  if [ "$verified_backup" = 2 ]; then restore_dependency_images "$bk"; fi
  up
  wait_healthy || exit 1
  if [ "$verified_backup" = 2 ]; then verify_dependency_images "$bk"; fi
  now_image=$(container_image) || now_image=""
  [ "$now_image" = "$prev_image" ] ||
    die "回退失败：数据和文件已换回 $to，但 picus 容器运行的镜像是 ${now_image:-未知}，不是升级前的 $prev_image。"
  [ -z "$rollback_db" ] || finish_restore
  copy_build_info "$prev" "$DIR"
  printf '%s\n' "$to" > "$DIR/VERSION"
  if [ -f "$prev/application.template.yaml" ]; then put_file "$prev/application.template.yaml" "$DIR/application.template.yaml"; fi
  if [ "$verified_backup" = 2 ] && [ -d "$prev/lib/images" ]; then
    install_site_images "$prev/lib/images"
  else
    remove_site_images
  fi
  if [ -d "$prev/bin" ]; then install_layout "$prev"; else remove_layout; fi
  put_file "$prev/install.sh" "$DIR/install.sh"
  FAIL_HINT=""
  # One upgrade, one rollback: keep the upgrade backup for rotation and remove previous/.
  rm -rf "$prev"
  say ""
  say "已回退到 Picus $to。访问地址：$(access_url)"
  [ -z "$CATALOG_KEPT" ] || say "升级后的 catalog.d 已另存为 $CATALOG_KEPT，不会再被加载；其中需要保留的修改请对照它重新做。"
  config_notice
}

cmd_backup() {
  need_install
  backup_target
  [ "$backup_db_host" = postgres ] || warn "数据库为外置，请通过外置 PostgreSQL 的备份工具另行备份数据库。"
  do_backup "${TO:-$DIR/backups}" "" "$backup_db_host" || die "备份失败。"
  [ -z "$KEEP" ] || prune_backups "$(dirname "$BACKUP_PATH")" "$KEEP" "$backup_db_host"
  size=$(du -sk "$BACKUP_PATH" | awk '{ printf "%.1f MB", $1 / 1024 }')
  say ""
  say "备份完成：$BACKUP_PATH（$size）"
  [ "$backup_db_host" != postgres ] || say "包含整个 PostgreSQL 数据库。"
  say "包含平台数据卷（含自定义技能 /data/skills）、catalog.d 和 application.yaml。指标、日志、调用链在 Prometheus / Loki / Tempo 各自的卷里，不在备份和恢复范围内。"
  say "备份里含数据库密码和主密钥，请妥善保管，并拷到别的机器上。"
}

cmd_restore() {
  need_install
  restore_lock
  check_restore_progress
  # A disaster recovery site may have neither a container nor the old config
  # volume. A stopped or removed container alone is not proof of that.
  applied_source=$(dc ps -aq picus 2> /dev/null) || die "无法确认平台容器状态，已停止恢复。"
  if [ -z "$applied_source" ]; then
    project=$(env_get COMPOSE_PROJECT_NAME) && [ -n "$project" ] &&
      volumes=$(docker volume ls -q 2> /dev/null) || die "无法核对配置卷，已停止恢复。"
    applied_source=$(printf '%s\n' "$volumes" | grep -Fx -- "${project}_picus-config" || true)
  fi
  if [ -n "$applied_source" ]; then
    backup_target
    restore_db_host=$backup_db_host
  else
    restore_db_host=$(database_host "$(installed_version)" "$DIR/application.yaml") || exit 1
  fi
  [ "$restore_db_host" = postgres ] || die "数据库为外置，请通过外置 PostgreSQL 的恢复工具还原数据库。"
  [ -n "$POS" ] || bad_usage "restore 需要备份目录，如：sh $0 restore $DIR/backups/picus-backup-<时间>"
  [ -f "$POS/db.dump" ] || die "$POS 里没有 db.dump，无法恢复数据库。"
  src=$(cd "$POS" && pwd -P)
  current=$(installed_version)
  if [ -n "$FULL" ]; then
    # Everything is checked before anything changes.
    check_full_backup "$src" "$current"
    say "将用 $src 完整恢复：数据库、平台数据卷（含自定义技能）和 catalog.d 都换成备份里的。"
    say "application.yaml 不动；Prometheus / Loki / Tempo 的指标、日志、调用链不在恢复范围内。"
  else
    backup_version=$(cat "$src/VERSION" 2> /dev/null || true)
    [ "$backup_version" = "$current" ] || warn "备份来自 Picus ${backup_version:-未知版本}，当前是 $current。"
    if [ -f "$src/application.yaml" ]; then
      theirs=$(picus_cli "$current" "$src/application.yaml" config get security.master_key 2> /dev/null || true)
      ours=$(picus_cli "$current" "$DIR/application.yaml" config get security.master_key)
      [ "$theirs" = "$ours" ] ||
        warn "备份里的 security.master_key 与当前 application.yaml 不同。恢复后需要把 $src/application.yaml 里的 security.master_key 写进 $DIR/application.yaml 并执行 sh $DIR/install.sh apply，否则解不开备份里加密保存的凭据。"
    fi
    say "将用 $src 覆盖当前数据库的全部内容（平台数据卷和 catalog.d 不动；换机恢复用 --full）。"
  fi
  [ -n "$YES" ] || confirm "确定吗？" restore
  if [ -n "$backup_config_sum" ]; then check_backup_config; fi

  if [ -z "$NO_SAFETY" ]; then
    do_backup "$DIR/backups" || die "恢复前的保险备份失败，已中止（确认不需要时可加 --no-safety-backup）。"
    undo="恢复前的数据在 $BACKUP_PATH，可用 sh $DIR/install.sh restore $BACKUP_PATH${FULL:+ --full} 还原。"
  else
    undo="处理好问题后重新执行 restore。"
  fi
  if [ -z "$FULL" ]; then
    FAIL_HINT="恢复没有完成，当前数据库没有被改动。"
    restore_db "$src" "恢复没有完成。"
    FAIL_HINT="$FAIL_HINT
$undo"
    up
    wait_healthy || exit 1
    finish_restore
    FAIL_HINT=""
    say "已从 $src 恢复数据库。"
    return 0
  fi

  FAIL_HINT="恢复没有完成，当前数据库、平台数据卷和 catalog.d 都没有被改动。"
  restore_db "$src" "恢复没有完成。"
  FAIL_HINT="$FAIL_HINT
$undo"
  say "用备份里的平台数据卷替换当前的……"
  replace_data "$src" || die "平台数据卷没能恢复。"
  replace_catalog "$src"
  [ -z "$CATALOG_KEPT" ] || say "原来的 catalog.d 与备份里的不同，已另存为 $CATALOG_KEPT。"
  refresh_config
  up
  wait_healthy || exit 1
  if ! verify_restore; then
    die "已从 $src 完整恢复，但恢复后验证没有通过：${VERIFY_FAILED# }（见上面）。$undo"
  fi
  finish_restore
  FAIL_HINT=""
  say "已从 $src 完整恢复，验证通过。访问地址：$(access_url)"
}

# A targeted command acts only on an existing long-running service in
# this installation. Disabled profiles, jobs and option-like names cannot
# accidentally activate another part of the stack.
select_service() {
  expected_services || exit 1
  printf '%s\n' "$expected" | grep -Fxq -- "$POS" || bad_usage "不是已启用的常驻服务：$POS"
  expected=$POS
}

cmd_service() {
  need_install
  select_service
  case $CMD in
    status)
      dc ps -a "$POS"
      check_services || exit 1
      [ -z "$pending" ] || die "$POS 未就绪。"
      report_readiness "$POS"
      ;;
    stop) dc stop "$POS" ;;
    start | restart)
      [ -n "$(dc ps -aq "$POS")" ] || die "没有 $POS 容器，请先启动整个服务栈。"
      if [ "$POS" = picus ] && [ -n "$data_root" ]; then check_site_database; fi
      if [ "$CMD" = start ]; then dc start "$POS"; else dc restart --no-deps "$POS"; fi
      wait_healthy "$POS" || exit 1
      ;;
  esac
}

cmd_logs() {
  need_install
  if [ -n "$POS" ]; then
    names=$(dc config --services) || die "无法读取 Compose 服务清单。"
    printf '%s\n' "$names" | grep -Fxq -- "$POS" || bad_usage "未知服务：$POS"
  fi
  if [ "$POS" = picus ] && [ -d "$DIR/logs/picus" ]; then
    # Read the actual running configuration first. After stop, use the
    # installed version's config reader. Older releases only have stdout.
    file_logging=$(dc exec -T picus picus config get logging.file.enabled 2>/dev/null ||
      picus_cli "$(installed_version)" "$DIR/application.yaml" config get logging.file.enabled 2>/dev/null || :)
    if [ "$file_logging" = true ]; then
      [ -z "$SINCE" ] || bad_usage "文件日志不支持 --since，请使用 --tail。"
      if [ "$TAIL" = all ]; then set -- -n +1; else set -- -n "$TAIL"; fi
      [ -z "$FOLLOW" ] || set -- "$@" -F
      # Never follow a link created by the service as root on the host.
      docker run --rm --pull never --network none --entrypoint tail \
        -v "$DIR/logs/picus:/var/log/picus:ro" "picus/picus:$(installed_version)" "$@" /var/log/picus/picus.log
      return
    fi
  fi
  set -- --tail "$TAIL"
  [ -z "$SINCE" ] || set -- "$@" --since "$SINCE"
  [ -z "$FOLLOW" ] || set -- "$@" -f
  [ -z "$POS" ] || set -- "$@" "$POS"
  dc logs "$@"
}

cmd_config_check() {
  need_install
  current=$(installed_version)
  # Keep secrets out of stdout/stderr and do not stage a new env file.
  next=$(picus_cli "$current" "$DIR/application.yaml" config compose-env --version "$current" 2>/dev/null) ||
    die "无法验证 application.yaml，请检查配置和本地平台镜像。"
  for pair in $FIXED; do
    key=${pair%%:*}
    if [ -f "$ENVF" ] && [ "$(env_get "$key")" != "$(printf '%s\n' "$next" | env_get "$key" -)" ]; then
      die "配置项 ${pair#*:} 仅首次安装时可设置。"
    fi
  done
  if [ -d "$DIR/catalog.d" ]; then
    picus_cli "$current" "$DIR/application.yaml" catalog check >/dev/null 2>&1 || die "catalog.d 校验失败。"
  fi
  say "application.yaml 和 catalog.d 校验通过。"
}

cmd_config_summary() (
  need_install
  proposed=$(picus_cli "$(installed_version)" "$DIR/application.yaml" config summary 2>/dev/null) ||
    die "无法读取待应用的配置摘要，请先执行 bin/picus config check。"
  if [ "$CMD" = config-show ]; then
    printf '%s\n' "$proposed"
    exit 0
  fi
  live=$(dc exec -T picus picus config summary 2>/dev/null) ||
    die "无法读取运行中的配置摘要，请先确认 picus 正在运行。"
  [ "$live" != "$proposed" ] || exit 0
  temp=$(mktemp -d)
  trap 'rm -f "$temp/running" "$temp/proposed"; rmdir "$temp"' EXIT
  printf '%s\n' "$live" > "$temp/running"
  printf '%s\n' "$proposed" > "$temp/proposed"
  cd "$temp"
  diff -u running proposed
)

cmd_status() {
  need_install
  say "版本：$(installed_version)    项目：$(env_get COMPOSE_PROJECT_NAME)    安装目录：$DIR"
  if [ -n "$data_root" ]; then
    LC_ALL=C df -Pk "$data_root" 2>/dev/null | awk '
      NR == 2 && $4 ~ /^-?[0-9]+$/ && $5 ~ /^[0-9]+%$/ {print "数据盘：可用 " $4 " KiB，已用 " $5; ok=1}
      END {exit !ok}' || die "无法读取数据盘容量。"
  fi
  dc ps
  say "访问地址：$(access_url)"
  expected_services || return 1
  check_services || return 1
  report_readiness
  if [ -n "$pending" ]; then
    say "就绪检查：不通过，未就绪的服务：$pending" >&2
    for s in $pending; do say "  sh $DIR/install.sh logs $s" >&2; done
    return 1
  fi
  delivery_notice
}

# A docker-group installer can read the catalog but only picus can remove files inside ui/.
# Transfer that subtree back to the installer only during the confirmed purge.
release_catalog_ui_for_purge() {
  [ "$(id -u)" -ne 0 ] || return 0
  for tree in "$DIR/catalog.d" "$DIR"/catalog.d.bak-*; do
    [ -d "$tree" ] && [ ! -L "$tree" ] || continue
    docker run --rm --pull never --network none --user 0 -v "$tree:/catalog:z" --entrypoint sh \
      "picus/picus:$(installed_version)" -ec '
        for category in /catalog/*/; do
          [ ! -L "${category%/}" ] && [ -d "${category}ui" ] && [ ! -L "${category}ui" ] || continue
          chown -hR "$1" "${category}ui"
        done' sh "$(id -u):$(id -g)" || die "无法收回 $tree 下界面目录的属主，未删除安装文件。"
  done
}

cmd_uninstall() {
  need_install
  project=$(env_get COMPOSE_PROJECT_NAME)
  if [ -n "$PURGE" ]; then
    say "将删除项目 $project 的容器和全部数据（数据库、平台数据、指标、日志、调用链）以及 application.yaml，无法恢复。$DIR/backups 会保留。"
    if [ -n "$CONFIRM_PURGE" ]; then
      [ "$CONFIRM_PURGE" = "$project" ] || die "--confirm-purge 给的是 $CONFIRM_PURGE，与项目名 $project 不一致。"
    else
      confirm "确定要彻底删除吗？" "$project"
    fi
    check_data_root
    check_existing_site_images
    dc down -v --remove-orphans
    root=$(env_get DATA_ROOT)
    if [ -n "$root" ]; then
      case $root in /*) ;; *) die "数据目录不是绝对路径（$root），没有删除数据目录。" ;; esac
      [ "$root" != / ] || die "数据目录是 /，没有删除数据目录。"
      for v in $VOLUMES; do
        rm -rf "${root:?}/$v" || warn "删不掉 $root/$v，请用 sudo 手工删除。"
      done
      rm -f "$root/.picus-volume" "$DIR/.picus-data"
    fi
    release_catalog_ui_for_purge
    remove_site_images
    remove_layout
    rm -rf "$DIR/application.yaml" "$DIR/catalog.d" "$DIR/application.template.yaml" "$DIR"/.compose.env* "$DIR"/compose*.yaml "$DIR/config" \
      "$DIR"/config.bak-* "$DIR"/catalog.d.bak-* "$DIR/VERSION" "$DIR/EDGE_VERSION" \
      "$DIR/BUILD_COMMIT" "$DIR/PACKAGE_MANIFEST_DIGEST" "$DIR/previous"
    say "已彻底删除。备份仍在 $DIR/backups，不需要时请手工删除。"
  else
    say "将停止并删除 Picus 的容器。数据卷、$DIR/application.yaml 和 $DIR/backups 都会保留。"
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
  name=$(basename "$out")
  edge_archive=""
  if [ -n "$EDGE_VERSION" ]; then
    edge_archive=picus-edge-$EDGE_VERSION-oci.tar
    [ -f "$PKG/edge/$edge_archive" ] || die "发布包里缺少 edge/$edge_archive，请从完整发布包运行 bundle。"
    case $name in
      "$edge_archive" | "$edge_archive.sha256") die "平台镜像包不能与 Edge 镜像包或其校验文件同名。" ;;
    esac
  fi
  set -- -f compose.yaml -f compose.release.yaml
  [ -z "$NO_OBS" ] || set -- "$@" -f compose.external-observability.yaml
  # The passwords are placeholders: only the image names are read.
  images=$(cd "$PKG" && POSTGRES_PASSWORD=x GRAFANA_ADMIN_PASSWORD=x IMAGE_TAG=$VERSION IMAGE_REGISTRY='' \
    docker compose "$@" config --images) || die "无法解析 compose 配置。"
  # The platform image is listed once per service that runs it.
  # shellcheck disable=SC2086
  images=$(printf '%s\n' $images | awk '!seen[$0]++')
  prepare_locked_bundle "$images"
  say "打包镜像到 $out ……"
  # Next to the output, so the final rename stays on one filesystem; removed on exit either way.
  CLEANUP=$(mktemp -d "$(dirname "$out")/.picus-bundle.XXXXXX") || die "无法在 $(dirname "$out") 里创建临时目录。"
  # POSIX sh has no pipefail: a marker file carries docker save's failure past gzip.
  # shellcheck disable=SC2086
  { docker save $images || : > "$CLEANUP/failed"; } | gzip > "$CLEANUP/part"
  [ ! -e "$CLEANUP/failed" ] || die "docker save 失败。"
  verify_saved_bundle "$CLEANUP/part"
  if [ -n "$edge_archive" ]; then
    cp "$PKG/edge/$edge_archive" "$CLEANUP/$edge_archive"
    mv "$CLEANUP/$edge_archive" "$(dirname "$out")/$edge_archive"
  fi
  mv "$CLEANUP/part" "$out"
  if command -v sha256sum > /dev/null 2>&1; then
    (
      cd "$(dirname "$out")"
      sha256sum "$name" | sed 's/ \*/  /' > "$name.sha256"
      if [ -n "$edge_archive" ]; then sha256sum "$edge_archive" | sed 's/ \*/  /' > "$edge_archive.sha256"; fi
    )
  else
    warn "找不到 sha256sum 命令，没有生成 $out.sha256。"
  fi
  say ""
  say "离线镜像包：$out（$(du -sk "$out" | awk '{ printf "%.1f MB", $1 / 1024 }')），包含："
  for img in $images; do say "  $img"; done
  say "在内网机器上：把发布包目录、这个文件和同目录的 $name.sha256 一起拷过去，然后执行"
  say "  sh install.sh install --bundle <这个文件>"
  if [ -n "$edge_archive" ]; then say "Edge 离线镜像包：$(dirname "$out")/$edge_archive（linux/amd64、linux/arm64）"; fi
}

CMD=${1:-help}
[ $# -eq 0 ] || shift
case $CMD in
  install) ALLOWED="--dir --port --grafana-port --otlp-grpc-port --otlp-http-port --data-dir --no-observability --registry --bundle --project --version --skip-checks --wait-timeout" ;;
  apply | start | restart) ALLOWED="--dir --wait-timeout" ;;
  upgrade-check) ALLOWED="--dir --bundle --min-free-mib" ;;
  upgrade) ALLOWED="--dir --bundle --min-free-mib --yes --wait-timeout" ;;
  rollback-check) ALLOWED="--dir" ;;
  rollback) ALLOWED="--dir --yes --wait-timeout" ;;
  backup) ALLOWED="--dir --to --keep" ;;
  restore) ALLOWED="--dir --full --yes --no-safety-backup --wait-timeout" ;;
  status | stop | config-check | config-show | config-diff | catalog-check | reset-password) ALLOWED="--dir" ;;
  logs) ALLOWED="--dir -f --tail --since" ;;
  uninstall) ALLOWED="--dir --yes --purge --confirm-purge" ;;
  bundle) ALLOWED="--output --no-observability" ;;
  help | -h | --help) usage; exit 0 ;;
  *) bad_usage "未知子命令：$CMD" ;;
esac

OPT_DIR="" PORT="" GRAFANA_PORT="" OTLP_GRPC_PORT="" OTLP_HTTP_PORT="" DATA_ROOT="" NO_OBS="" REGISTRY=""
BUNDLE="" VERSION="" SKIP_CHECKS="" YES="" TO="" NO_SAFETY="" FOLLOW="" PURGE="" CONFIRM_PURGE=""
OUTPUT="" POS="" HAVE_CONFIG="" KEEP="" CONFIG_KEPT="" WAIT_TIMEOUT=300 FULL="" CATALOG_SRC="" CATALOG_KEPT=""
RESTORED_COUNTS="" EXPECTED_SKILLS=0 VERIFY_FAILED="" MIN_FREE_MIB=1024
DATA_BOOTSTRAP="" disk_id="" PLATFORM_IMAGE_ID=""
TAIL=200 SINCE=""
unset PROJECT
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
    --full) FULL=1 ;;
    --purge) PURGE=1 ;;
    -f) FOLLOW=1 ;;
    *)
      [ $# -ge 2 ] || bad_usage "$1 需要一个参数"
      case $1 in
        --dir) OPT_DIR=$2 ;;
        --tail) TAIL=$2 ;;
        --since)
          case $2 in '' | -* | *[!a-zA-Z0-9.+:-]*) bad_usage "--since 应为相对时长或时间戳。" ;; esac
          SINCE=$2
          ;;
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
        --wait-timeout) WAIT_TIMEOUT=$2 ;;
        --min-free-mib) MIN_FREE_MIB=$2 ;;
      esac
      shift
      ;;
  esac
  shift
done

check_bind() { [ -z "$2" ] || valid_bind "$2" || bad_usage "$1 应为端口号或 IP:端口（不支持 IPv6 地址）：$2"; }
# Written into application.yaml between double quotes and .compose.env between single quotes.
_picus_cr=$(printf '\r')
_picus_nl='
'
check_text() {
  case $2 in
    *\"* | *\\* | *\'*) bad_usage "$1 不能含单引号、双引号或反斜杠：$2" ;;
    *"$_picus_cr"* | *"$_picus_nl"*) bad_usage "$1 不能含换行符：$2" ;;
  esac
}

case $TAIL in all) ;; '' | *[!0-9]*) bad_usage "--tail 应为非负整数或 all。" ;; esac
case $CMD in
  logs | start | stop | restart | status)
    case $POS in *[!a-zA-Z0-9._-]*) bad_usage '服务名无效。' ;; esac
    ;;
esac
case $CMD in restore | logs | start | stop | restart | status | reset-password) ;; *) [ -z "$POS" ] || bad_usage "$CMD 不接受参数 $POS" ;; esac
[ -z "$CONFIRM_PURGE" ] || [ -n "$PURGE" ] || bad_usage "--confirm-purge 要和 --purge 一起用"
check_bind --port "$PORT"
check_bind --grafana-port "$GRAFANA_PORT"
check_bind --otlp-grpc-port "$OTLP_GRPC_PORT"
check_bind --otlp-http-port "$OTLP_HTTP_PORT"
check_text --registry "$REGISTRY"
check_text --data-dir "$DATA_ROOT"
# A leading zero would read as octal in shell arithmetic.
case $KEEP in '') ;; 0* | *[!0-9]*) bad_usage "--keep 应为正整数：$KEEP" ;; esac
case $WAIT_TIMEOUT in '' | 0* | *[!0-9]*) bad_usage "--wait-timeout 应为正整数（秒）：$WAIT_TIMEOUT" ;; esac
case $MIN_FREE_MIB in
  '' | 0* | *[!0-9]* | ??????????*) bad_usage "--min-free-mib 应为最多 9 位且无前导零的正整数：$MIN_FREE_MIB" ;;
esac
if [ -n "${PROJECT:-}" ] && ! printf '%s\n' "$PROJECT" | grep -Eq '^[a-z0-9][a-z0-9_-]*$'; then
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
EDGE_VERSION=$(head -n 1 "$PKG/EDGE_VERSION" 2> /dev/null || true)

if [ -n "$OPT_DIR" ]; then
  DIR=$OPT_DIR
elif [ -f "$PKG/application.yaml" ]; then
  DIR=$PKG # run as <install dir>/install.sh
else
  DIR=/opt/picus
fi
case $DIR in /*) ;; *) DIR=$PWD/$DIR ;; esac
ENVF=$DIR/.compose.env

case $CMD in
  status | start | stop | restart)
    if [ -n "$POS" ]; then cmd_service; exit 0; fi
    ;;
esac
case $CMD in
  install) cmd_install ;;
  apply) cmd_apply ;;
  config-check) cmd_config_check ;;
  config-show | config-diff) cmd_config_summary ;;
  catalog-check)
    need_install
    check_catalog "$(installed_version)" || die "$DIR/catalog.d 有误（见上面），改正后重新执行。"
    ;;
  upgrade-check) cmd_upgrade_check ;;
  upgrade) cmd_upgrade ;;
  rollback-check) cmd_rollback_check ;;
  rollback) cmd_rollback ;;
  backup) cmd_backup ;;
  restore) cmd_restore ;;
  status) cmd_status ;;
  reset-password)
    need_install
    picus_ready || die "平台未就绪，请执行 sh $DIR/install.sh status 查看状态。"
    dc exec -T picus picus users reset-password "${POS:-admin}" || exit 1
    ;;
  logs) cmd_logs ;;
  start | restart)
    need_install
    refresh_config
    if [ "$CMD" = restart ]; then dc config -q; dc stop; fi
    up
    wait_healthy || exit 1
    say "访问地址：$(access_url)"
    ;;
  stop)
    need_install
    dc stop
    ;;
  uninstall) cmd_uninstall ;;
  bundle) cmd_bundle ;;
esac
