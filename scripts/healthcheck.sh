#!/usr/bin/env bash
# Obsidian Hub 健康检查：进程、监听地址、磁盘、冲突文件。只报状态，不改任何东西。
set -uo pipefail
CONFIG="${1:-/etc/obsidian-hub/hub.env}"
[[ -f "$CONFIG" ]] && source "$CONFIG"
: "${DATA_ROOT:=/srv/obsidian}"
: "${SYNCTHING_PORT:=22000}"
: "${MCP_PORT:=27125}"
: "${SYNCTHING_GUI_PORT:=8384}"
FAIL=0

for svc in obsidian-syncthing.service; do
  if systemctl is-active --quiet "$svc"; then echo "OK   $svc 运行中"; else echo "FAIL $svc 未运行"; FAIL=1; fi
done
if systemctl is-active --quiet obsidian-mcp.service; then
  echo "OK   obsidian-mcp.service 运行中"
else
  echo "WARN obsidian-mcp.service 未运行（MCP 未部署阶段可接受）"
fi

echo "监听检查（应只见 Tailscale 100.x 与 127.0.0.1）："
ss -lntup | grep -E ":($SYNCTHING_PORT|$MCP_PORT|$SYNCTHING_GUI_PORT)\b" || echo "WARN 未发现预期监听"
# 白名单判定：监听地址只允许 100.x（Tailscale）与 127.0.0.1，其余 FAIL。
BAD="$(ss -lntu | awk -v p=":($SYNCTHING_PORT|$MCP_PORT|$SYNCTHING_GUI_PORT)$" '$5 ~ p {print $5}' | grep -vE '^(100\.(6[4-9]|[7-9][0-9]|1[01][0-9]|12[0-7])\.|127\.0\.0\.1:)' || true)"
if [[ -n "$BAD" ]]; then
  echo "FAIL 发现非内网监听：$BAD"; FAIL=1
fi

DISK_USE="$(df --output=pcent "$DATA_ROOT" 2>/dev/null | tail -n1 | tr -dc '0-9')"
echo "数据盘使用率：${DISK_USE:-未知}%"
[[ -n "$DISK_USE" && "$DISK_USE" -ge 90 ]] && { echo "FAIL 磁盘使用率 ≥90%"; FAIL=1; }

CONFLICTS="$(find "$DATA_ROOT/vault" -name '*.sync-conflict-*' 2>/dev/null | wc -l)"
echo "同步冲突文件：$CONFLICTS"
[[ "$CONFLICTS" -gt 0 ]] && echo "WARN 存在冲突副本，需要人工处理"

exit "$FAIL"
