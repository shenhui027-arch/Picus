#!/bin/sh
# Installs picus-edge on a Linux machine with systemd and connects it to the platform.
#   curl -fsSL <server>/api/v1/devices/edge/install.sh | sudo sh -s -- --server <server> --token <one-time token> [--insecure]
# The Edge only dials out to the server; nothing on this machine starts listening.
# The server replaces the two placeholders below with the SHA-256 of the binaries it ships
# (an empty string when it ships none for that architecture).
SHA256_AMD64="__SHA256_AMD64__"
SHA256_ARM64="__SHA256_ARM64__"
set -eu

SERVER=""
TOKEN=""
INSECURE=""
while [ $# -gt 0 ]; do
  case "$1" in
    --server) [ $# -ge 2 ] || { echo "--server 需要一个参数" >&2; exit 2; }; SERVER="$2"; shift 2 ;;
    --token) [ $# -ge 2 ] || { echo "--token 需要一个参数" >&2; exit 2; }; TOKEN="$2"; shift 2 ;;
    --insecure) INSECURE=1; shift ;;
    *) echo "未知参数：$1" >&2; exit 2 ;;
  esac
done
if [ -z "$SERVER" ] || [ -z "$TOKEN" ]; then
  echo "用法：install.sh --server <平台地址> --token <一次性令牌> [--insecure]" >&2
  exit 2
fi
SERVER=${SERVER%/}
case "$SERVER" in
  https://*) ;;
  http://*)
    if [ -z "$INSECURE" ]; then
      echo "平台地址是明文 http://：设备凭据会在网络上明文传输，应使用 https://。确在可信内网里演示时，才加 --insecure。" >&2
      exit 2
    fi
    ;;
  *) echo "平台地址不正确：$SERVER（应形如 https://picus.example.com）" >&2; exit 2 ;;
esac
if [ "$(id -u)" -ne 0 ]; then
  echo "请用 root 运行（在命令前加 sudo）。" >&2
  exit 1
fi
if ! command -v systemctl >/dev/null 2>&1; then
  echo "这台机器没有 systemd，安装脚本只支持 systemd。" >&2
  exit 1
fi
if ! command -v useradd >/dev/null 2>&1; then
  echo "找不到 useradd，无法创建专用用户 picus-edge。请先安装 shadow-utils（或 passwd）软件包。" >&2
  exit 1
fi

case "$(uname -m)" in
  x86_64 | amd64) ARCH=amd64; WANT=$SHA256_AMD64 ;;
  aarch64 | arm64) ARCH=arm64; WANT=$SHA256_ARM64 ;;
  *) echo "不支持的 CPU 架构：$(uname -m)（只支持 x86_64 和 aarch64）" >&2; exit 1 ;;
esac
if [ -z "$WANT" ]; then
  echo "这个平台没有附带 $ARCH 的 Edge，无法安装。" >&2
  exit 1
fi

if command -v sha256sum >/dev/null 2>&1; then
  sha256() { sha256sum "$1" | cut -d ' ' -f 1; }
elif command -v shasum >/dev/null 2>&1; then
  sha256() { shasum -a 256 "$1" | cut -d ' ' -f 1; }
else
  echo "找不到 sha256sum 或 shasum，无法校验下载的文件，已中止。" >&2
  exit 1
fi

BIN=/usr/local/bin/picus-edge
STATE=/var/lib/picus-edge
USER_NAME=picus-edge
TMP=$(mktemp)
trap 'rm -f "$TMP"' EXIT

echo "下载 picus-edge（$ARCH）"
curl -fsSL "$SERVER/api/v1/devices/edge/download/$ARCH" -o "$TMP"
GOT=$(sha256 "$TMP")
if [ "$GOT" != "$WANT" ]; then
  rm -f "$TMP"
  echo "下载的文件校验失败（SHA-256 不一致），已中止，没有安装任何东西。" >&2
  exit 1
fi

# Stop a running copy first so the binary can be replaced; a fresh install has nothing to stop.
systemctl stop picus-edge.service >/dev/null 2>&1 || true
install -m 0755 "$TMP" "$BIN"

if ! id -u "$USER_NAME" >/dev/null 2>&1; then
  useradd --system --user-group --no-create-home --shell /usr/sbin/nologin "$USER_NAME"
fi
install -d -m 0700 -o "$USER_NAME" -g "$USER_NAME" "$STATE"

# The token is spent here and never written to disk; the service starts from the stored credential.
if [ -f "$STATE/credential.json" ]; then
  echo "这台机器已经注册过（$STATE/credential.json），跳过注册。要重新接入，先删除这个文件。"
else
  echo "向平台注册"
  set -- enroll --server "$SERVER" --state-dir "$STATE"
  [ -z "$INSECURE" ] || set -- "$@" --insecure
  # Enroll as the service user so the credential file belongs to it. The token goes through the
  # environment (a shell builtin export), so it never shows up in any process argument list.
  export PICUS_EDGE_TOKEN="$TOKEN"
  if command -v runuser >/dev/null 2>&1; then
    runuser -u "$USER_NAME" -- "$BIN" "$@"
  elif command -v su >/dev/null 2>&1; then
    su -s /bin/sh "$USER_NAME" -c 'exec "$0" "$@"' -- "$BIN" "$@"
  else
    "$BIN" "$@"
    chown -R "$USER_NAME:$USER_NAME" "$STATE"
  fi
  unset PICUS_EDGE_TOKEN
fi

cat > /etc/systemd/system/picus-edge.service <<EOF
[Unit]
Description=Picus Edge
After=network-online.target
Wants=network-online.target

[Service]
User=$USER_NAME
Group=$USER_NAME
ExecStart=$BIN run --state-dir $STATE
Restart=always
RestartSec=5
# Exit status 3 means the platform no longer knows this machine; restarting would not help.
RestartPreventExitStatus=3
NoNewPrivileges=yes
ProtectSystem=strict
ReadWritePaths=$STATE
# read-only, not yes: yes replaces /home with an empty directory, so a separate /home partition's usage could not be read.
ProtectHome=read-only
PrivateTmp=yes
PrivateDevices=yes
ProtectKernelTunables=yes
ProtectKernelModules=yes
ProtectControlGroups=yes
RestrictSUIDSGID=yes
RestrictNamespaces=yes
LockPersonality=yes
CapabilityBoundingSet=
AmbientCapabilities=
# AF_NETLINK is how the network interfaces are listed.
RestrictAddressFamilies=AF_INET AF_INET6 AF_UNIX AF_NETLINK

[Install]
WantedBy=multi-user.target
EOF

systemctl daemon-reload
systemctl enable picus-edge.service
systemctl restart picus-edge.service
echo "完成。这台机器很快会出现在控制台的「全部设备」里。"
