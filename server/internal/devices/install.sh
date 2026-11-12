#!/bin/sh
# Installs picus-edge on a Linux machine with systemd and connects it to the platform.
#   curl -fsSL <server>/api/v1/devices/edge/install.sh | sudo sh -s -- --server <server> --token <one-time token>
# The Edge only dials out to the server; nothing on this machine starts listening.
set -eu

SERVER=""
TOKEN=""
while [ $# -gt 0 ]; do
  case "$1" in
    --server) SERVER="$2"; shift 2 ;;
    --token) TOKEN="$2"; shift 2 ;;
    *) echo "未知参数：$1" >&2; exit 2 ;;
  esac
done
if [ -z "$SERVER" ] || [ -z "$TOKEN" ]; then
  echo "用法：install.sh --server <平台地址> --token <一次性令牌>" >&2
  exit 2
fi
if [ "$(id -u)" -ne 0 ]; then
  echo "请用 root 运行（在命令前加 sudo）。" >&2
  exit 1
fi
if ! command -v systemctl >/dev/null 2>&1; then
  echo "这台机器没有 systemd，安装脚本只支持 systemd。" >&2
  exit 1
fi

case "$(uname -m)" in
  x86_64 | amd64) ARCH=amd64 ;;
  aarch64 | arm64) ARCH=arm64 ;;
  *) echo "不支持的 CPU 架构：$(uname -m)（只支持 x86_64 和 aarch64）" >&2; exit 1 ;;
esac

SERVER=${SERVER%/}
BIN=/usr/local/bin/picus-edge
STATE=/var/lib/picus-edge
TMP=$(mktemp)
trap 'rm -f "$TMP"' EXIT

echo "下载 picus-edge（$ARCH）"
curl -fsSL "$SERVER/api/v1/devices/edge/download/$ARCH" -o "$TMP"
install -m 0755 "$TMP" "$BIN"
install -d -m 0700 "$STATE"

# The token is spent here and never written to disk; the service starts from the stored credential.
echo "向平台注册"
"$BIN" enroll --server "$SERVER" --token "$TOKEN" --state-dir "$STATE"

cat > /etc/systemd/system/picus-edge.service <<EOF
[Unit]
Description=Picus Edge
After=network-online.target
Wants=network-online.target

[Service]
ExecStart=$BIN run --state-dir $STATE
Restart=always
RestartSec=5
# Exit status 3 means the platform no longer knows this machine; restarting would not help.
RestartPreventExitStatus=3

[Install]
WantedBy=multi-user.target
EOF

systemctl daemon-reload
systemctl enable --now picus-edge.service
echo "完成。这台机器很快会出现在控制台的「全部设备」里。"
