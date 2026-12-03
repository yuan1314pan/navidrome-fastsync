#!/usr/bin/env bash
set -euo pipefail

# Navidrome FastSync 幂等一键安装 / 升级 / 卸载脚本（systemd）
# 重复执行只会覆盖更新二进制并重启服务，不会产生重复进程。

REPO="${REPO:-yuan1314pan/navidrome-fastsync}"
VERSION="${VERSION:-latest}"
LISTEN_ADDR="${LISTEN_ADDR:-:4534}"
UPSTREAM_URL="${UPSTREAM_URL:-http://127.0.0.1:4533}"
NAVIDROME_DB_PATH="${NAVIDROME_DB_PATH:-/var/lib/navidrome/navidrome.db}"
REFRESH_SECONDS="${REFRESH_SECONDS:-60}"
AUTH_CACHE_SECONDS="${AUTH_CACHE_SECONDS:-300}"

BIN_PATH="/usr/local/bin/navidrome-fastsync"
SERVICE_PATH="/etc/systemd/system/navidrome-fastsync.service"

if [[ "${1:-}" == "--uninstall" ]]; then
  echo "正在卸载 navidrome-fastsync..."
  systemctl disable --now navidrome-fastsync 2>/dev/null || true
  rm -f "$SERVICE_PATH" "$BIN_PATH"
  systemctl daemon-reload
  echo "✅ 已卸载完成"
  exit 0
fi

if [[ "$EUID" -ne 0 ]]; then
  echo "❌ 请使用 root 或 sudo 运行此脚本"
  exit 1
fi

ARCH_RAW="$(uname -m)"
case "$ARCH_RAW" in
  x86_64|amd64) ARCH="amd64" ;;
  aarch64|arm64) ARCH="arm64" ;;
  *) echo "❌ 不支持的架构: $ARCH_RAW"; exit 1 ;;
esac

if [[ "$VERSION" == "latest" ]]; then
  DOWNLOAD_URL="https://github.com/${REPO}/releases/latest/download/navidrome-fastsync-linux-${ARCH}"
else
  DOWNLOAD_URL="https://github.com/${REPO}/releases/download/${VERSION}/navidrome-fastsync-linux-${ARCH}"
fi

echo "📦 下载 navidrome-fastsync (linux/${ARCH})..."
curl -fsSL "$DOWNLOAD_URL" -o "${BIN_PATH}.tmp"
chmod +x "${BIN_PATH}.tmp"
mv -f "${BIN_PATH}.tmp" "$BIN_PATH"

cat <<EOF > "$SERVICE_PATH"
[Unit]
Description=Navidrome FastSync Gateway
After=network.target

[Service]
Type=simple
Environment="LISTEN_ADDR=${LISTEN_ADDR}"
Environment="UPSTREAM_URL=${UPSTREAM_URL}"
Environment="NAVIDROME_DB_PATH=${NAVIDROME_DB_PATH}"
Environment="REFRESH_SECONDS=${REFRESH_SECONDS}"
Environment="AUTH_CACHE_SECONDS=${AUTH_CACHE_SECONDS}"
ExecStart=${BIN_PATH}
Restart=always
RestartSec=3

[Install]
WantedBy=multi-user.target
EOF

systemctl daemon-reload
systemctl enable navidrome-fastsync
systemctl restart navidrome-fastsync

echo "✅ navidrome-fastsync 已启动（监听 ${LISTEN_ADDR} → 上游 ${UPSTREAM_URL}）"
systemctl status navidrome-fastsync --no-pager -l | head -n 15
