#!/usr/bin/env bash
# 旧机到新机一键迁移：停写 → 备份 → rsync 传输 → 新机恢复/安装 → 健康检查。
# 前置：新机已加入 Tailscale、已 clone 本仓库、SSH 可达（走 Tailscale）。
# 用法：sudo ./scripts/migrate.sh --to <新机Tailscale名或100.x IP> --config config/hub.env [--remote-repo ~/obsidian-hub]
set -euo pipefail
TO=""; CONFIG=""; REMOTE_REPO="~/obsidian-hub"
while [[ $# -gt 0 ]]; do
  case "$1" in
    --to) TO="$2"; shift 2 ;;
    --config) CONFIG="$2"; shift 2 ;;
    --remote-repo) REMOTE_REPO="$2"; shift 2 ;;
    *) echo "未知参数：$1" >&2; exit 2 ;;
  esac
done
[[ -n "$TO" && -f "$CONFIG" ]] || { echo "需要 --to 与存在的 --config" >&2; exit 2; }
REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT

echo "[1/6] 停 MCP 写入（Syncthing 保持运行做最终同步）"
systemctl stop obsidian-mcp.service 2>/dev/null || true
echo "请确认电脑/手机已同步完成（Syncthing 界面无待同步项）后按回车继续…"
read -r _

echo "[2/6] 停 Syncthing 并打包"
systemctl stop obsidian-syncthing.service 2>/dev/null || true
"$REPO_ROOT/scripts/backup.sh" --config "$CONFIG" --out "$TMP/backup"

echo "[3/6] 传输到新机 $TO"
ssh "$TO" "mkdir -p ~/obsidian-hub-backup"
rsync -a "$TMP/backup"/ "$TO":~/obsidian-hub-backup/

echo "[4/6] 新机恢复数据"
ssh "$TO" "cd $REMOTE_REPO && sudo ./scripts/restore.sh --data ~/obsidian-hub-backup/obsidian-hub-data-*.tar.gz --identity ~/obsidian-hub-backup/obsidian-hub-identity-*.tar.gz --config config/hub.env"

echo "[5/6] 新机安装服务"
ssh "$TO" "cd $REMOTE_REPO && sudo ./deploy/install.sh --config config/hub.env"

echo "[6/6] 新机健康检查"
ssh "$TO" "cd $REMOTE_REPO && sudo ./scripts/healthcheck.sh"

cat <<'EOF'
迁移主体完成，还差人工两步：
1. 把 /etc/obsidian-hub/secrets.env 与 tokens.json 安全转移到新机（不要走聊天/邮件明文），然后在新机启用 MCP：
   sudo systemctl enable --now obsidian-mcp.service
2. 在 Tailscale 后台把新机改名为 obsidian-hub（旧机先改名或下线），
   Agent 与电脑/手机的 Syncthing 设备地址更新为新机 Tailscale 地址。
确认新机同步与 MCP 都正常后，再停用旧机服务。旧机数据先保留一周作回滚。
EOF
