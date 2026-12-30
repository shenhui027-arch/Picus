#!/bin/sh
# Native Linux/systemd only. No daemon or database is started during installation.
set -eu
umask 077
unset CDPATH
die() { printf '错误：%s\n' "$*" >&2; exit 1; }
usage() {
  echo "用法：sh install.sh install [--dir /opt/picus] [--unit picus]"
  echo "已安装：bin/picus start|stop|restart|status|logs|version|config check|apply"
}
install_files() (
  cd "$pkg"
  if find . -type l | grep -q .; then die "安装文件不能为符号链接"; fi
  set -- VERSION bin/picus-server
  if [ -e BUILD_COMMIT ]; then set -- "$@" BUILD_COMMIT; fi
  for file do
    [ -f "$file" ] && [ -s "$file" ] &&
      grep -Eq "^[0-9a-fA-F]{64} [ *](\./)?$file$" SHA256SUMS || die "安装包缺少 $file 或其校验记录"
  done
  sha256sum -c SHA256SUMS >/dev/null || die "安装包校验失败"
  manifest_sum=$(sha256sum < SHA256SUMS)
  mkdir "$home"
  cp -R bin conf lib "$home/"
  cp install.sh NATIVE VERSION EDGE_VERSION LICENSE "$home/"
  if [ -f BUILD_COMMIT ]; then cp BUILD_COMMIT "$home/"; fi
  printf 'sha256:%s\n' "${manifest_sum%% *}" > "$home/PACKAGE_MANIFEST_DIGEST"
)
pkg=$(cd "$(dirname "$0")" && pwd -P)
cmd=${1:-help}
if [ "$#" -gt 0 ]; then shift; fi
home=$pkg
unit=picus
tail=200
follow=
since=
case "$cmd" in
  help|--help|-h) usage; exit 0 ;;
  install) home=/opt/picus ;;
  version) cat "$pkg/VERSION"; exit 0 ;;
  start|stop|status|restart|logs|config-check|config-show|config-diff|catalog-check|apply) ;;
  *) die "原生部署不支持此操作：$cmd" ;;
esac
while [ "$#" -gt 0 ]; do
  case "$1" in
    --dir) home=$2; shift ;;
    --unit) [ "$cmd" = install ] || die "仅安装时指定 --unit"; unit=$2; shift ;;
    --tail) [ "$cmd" = logs ] || die "--tail 仅用于 logs"; tail=$2; shift ;;
    --since) [ "$cmd" = logs ] || die "--since 仅用于 logs"; since=$2; shift ;;
    -f) [ "$cmd" = logs ] || die "-f 仅用于 logs"; follow=-f ;;
    picus|server) [ "$cmd" = logs ] || [ "$cmd" = restart ] || die "此命令不接受服务名" ;;
    *) die "原生部署不支持此参数：$1" ;;
  esac
  shift
done
case "$tail" in ''|*[!0-9]*) die "--tail 需要非负整数";; esac
case "$home" in /|/home/*|/root/*|/tmp/*|/var/tmp/*|*[!A-Za-z0-9._/-]*) die "请使用普通持久目录的绝对路径";; esac
[ "$(realpath -m "$home")" = "$home" ] || die "请使用规范化的绝对路径，不能包含符号链接"
[ "$(id -u)" = 0 ] || die "请使用 sudo 执行"
if [ "$cmd" != install ]; then
  [ "$pkg" = "$home" ] && [ -f "$home/run/unit" ] || die "请从已安装目录执行"
  unit=$(cat "$home/run/unit")
fi
case "$unit" in picus|picus-?*) ;; *) die "单元名必须为 picus 或 picus-<名称>" ;; esac
case "$unit" in *[!a-z0-9_-]*) die "单元名含无效字符" ;; esac
service=$unit.service
unitfile=/etc/systemd/system/$service
config=$home/conf/application.yaml
export PICUS_NATIVE_HOME="$home"

if [ "$cmd" = install ]; then
  [ ! -e "$home" ] && [ ! -L "$home" ] || die "安装目录已存在，不覆盖：$home"
  case "$(uname -m):$(cat "$pkg/NATIVE")" in
    x86_64:amd64|aarch64:arm64) ;;
    *) die "安装包与主机架构不匹配" ;;
  esac
  [ -d /run/systemd/system ] || die "需要运行 systemd 的 Linux 主机"
  for tool in systemctl runuser useradd curl openssl sha256sum; do
    command -v "$tool" >/dev/null || die "缺少命令 $tool"
  done
  [ ! -e "$unitfile" ] && [ ! -L "$unitfile" ] &&
    [ "$(systemctl show "$service" -p LoadState)" = "LoadState=not-found" ] || die "已有同名服务或无法检查 systemd"
  if getent passwd "$unit" >/dev/null || getent group "$unit" >/dev/null; then
    die "同名账号或组已存在，请换用 --unit picus-<名称>"
  fi
  [ -d "$(dirname "$home")" ] || die "请先创建安装目录的父目录"
  install_files
  mkdir "$home/run" "$home/logs" "$home/logs/picus" "$home/data" "$home/skills"
  chmod 755 "$home/bin/"* "$home/install.sh"
  chmod -R a+rX "$home/lib" "$home/conf/catalog.d"
  printf '%s\n' "$unit" > "$home/run/unit"
  # Secrets are streamed to sed, never placed in process arguments.
  master=$(openssl rand -hex 32)
  admin=$(openssl rand -hex 18)
  token=$(openssl rand -hex 32)
  sed -f - "$home/conf/application.example.yaml" > "$config" <<EOF
s|@HOME@|$home|g
s|@MASTER_KEY@|$master|
s|@ADMIN_PASSWORD@|$admin|
s|@ALERT_WEBHOOK_TOKEN@|$token|
EOF
  unset master admin token
  useradd --system --user-group --no-create-home --home-dir "$home/data" --shell /sbin/nologin "$unit"
  chgrp "$unit" "$home" "$home/bin" "$home/conf" "$home/logs" "$config"
  chmod 750 "$home" "$home/bin" "$home/conf" "$home/logs"
  chmod 640 "$config"
  for category in "$home/conf/catalog.d/"*/; do
    [ -d "$category" ] || continue
    mkdir "$category/ui"
    chown "$unit:$unit" "$category/ui"
  done
  chown "$unit:$unit" "$home/data" "$home/logs/picus" "$home/skills"
  sed "s|@HOME@|$home|g; s|@UNIT@|$unit|g" "$home/lib/picus.service" > "$home/run/$service"
  install -m 644 "$home/run/$service" "$unitfile"
  systemctl daemon-reload
  echo "已安装，尚未启动。配置 $config 中的 PostgreSQL 连接后执行 sudo $home/bin/picus start。"
  echo "管理员初始密码见配置文件。需要开机启动时执行 sudo systemctl enable $service。"
  exit 0
fi

[ -f "$unitfile" ] && cmp -s "$home/run/$service" "$unitfile" || die "systemd 单元与安装记录不一致"
server() { runuser -u "$unit" -- "$home/bin/picus-server" "$@"; }
get() { server config get --config "$config" "$1"; }
check() {
  server config check --config "$config"
  server catalog check --config "$config"
}
summary() { server config summary --config "$config"; }
readiness_url() {
  bind=$(get deploy.ports.http)
  case "$bind" in
    0.0.0.0:*) bind=127.0.0.1:${bind#*:} ;;
    *:*) ;;
    *) bind=127.0.0.1:$bind ;;
  esac
  url="http://$bind/readyz"
}
probe() {
  reply=$(curl -q --noproxy '*' -fs --max-time 3 -w ' %{http_code}' "$url") || return 1
  [ "${reply##* }" = 200 ] || return 1
  case "$(printf '%s' "${reply% *}")" in
    '{"status":"ready"}') ;;
    '{"status":"degraded"}') echo '[DEGRADED] Picus 已就绪，部分可选数据源不可用。' ;;
    *) return 1 ;;
  esac
}
snapshot=$home/run/config.summary
case "$cmd" in
  config-check) check ;;
  config-show) summary ;;
  config-diff)
    [ -f "$snapshot" ] || die "尚无成功启动的配置快照"
    next=$(mktemp "$home/run/summary.XXXXXX")
    trap 'rm -f "$next"' EXIT
    summary > "$next"
    diff -u "$snapshot" "$next"
    ;;
  catalog-check) server catalog check --config "$config" ;;
  stop) systemctl stop "$service" ;;
  status)
    systemctl --no-pager --lines=0 status "$service"
    readiness_url
    probe || die "Picus 未就绪"
    ;;
  start|restart|apply)
    check
    readiness_url
    action=restart
    if [ "$cmd" = start ]; then
      if systemctl is-active --quiet "$service"; then
        probe || die "服务已启动，Picus 未就绪"
        exit 0
      fi
      action=start
    fi
    next=$(mktemp "$home/run/summary.XXXXXX")
    trap 'rm -f "$next"' EXIT
    summary > "$next"
    systemctl "$action" "$service"
    n=0
    until systemctl is-active --quiet "$service" && probe; do
      n=$((n + 1)); [ "$n" -lt 60 ] || die "未就绪，请查看 journalctl -u $service"
      sleep 1
    done
    mv "$next" "$snapshot"
    echo "$service 已就绪"
    ;;
  logs)
    if [ "$(get logging.file.enabled 2>/dev/null || true)" = true ]; then
      [ -z "$since" ] || die "文件日志不支持 --since"
      # Reopen by name when rotation replaces the file.
      runuser -u "$unit" -- tail -n "$tail" ${follow:+-F} "$home/logs/picus/picus.log"
    else
      set -- --no-pager -u "$service" -n "$tail"
      if [ -n "$since" ]; then
        if printf '%s\n' "$since" | grep -Eq '^[0-9]+[smhd]$'; then since="-$since"; fi
        set -- "$@" --since "$since"
      fi
      journalctl "$@" $follow
    fi
    ;;
esac
