#!/usr/bin/env bash
# 打包 Obsidian Hub 数据与非秘密配置。默认不含令牌；Syncthing 设备身份单独打包并收紧权限。
# 用法：sudo ./scripts/backup.sh --config config/hub.env --out /path/to/backup-dir
set -euo pipefail
CONFIG=""; OUT=""
while [[ $# -gt 0 ]]; do
  case "$1" in
    --config) CONFIG="$2"; shift 2 ;;
    --out) OUT="$2"; shift 2 ;;
    *) echo "未知参数：$1" >&2; exit 2 ;;
  esac
done
[[ -f "$CONFIG" && -n "$OUT" ]] || { echo "需要 --config 与 --out" >&2; exit 2; }
# shellcheck disable=SC1090
source "$CONFIG"
: "${DATA_ROOT:=/srv/obsidian}"
STAMP="$(date +%Y%m%d-%H%M%S)"
mkdir -p "$OUT"
chmod 700 "$OUT"

# 数据包：笔记副本、快照、MCP 状态、审计、非秘密配置。
tar -czf "$OUT/obsidian-hub-data-$STAMP.tar.gz" \
  -C "$(dirname "$DATA_ROOT")" "$(basename "$DATA_ROOT")/vault" \
  "$(basename "$DATA_ROOT")/snapshots" "$(basename "$DATA_ROOT")/state" \
  "$(basename "$DATA_ROOT")/audit" \
  --exclude "$(basename "$DATA_ROOT")/state/syncthing" \
  -C / etc/obsidian-hub/hub.env

# 身份包：Syncthing 设备证书与配置（含 API Key），等同秘密，权限 600，单独安全转移。
if [[ -d "$DATA_ROOT/state/syncthing" ]]; then
  tar -czf "$OUT/obsidian-hub-identity-$STAMP.tar.gz" \
    -C "$(dirname "$DATA_ROOT")" "$(basename "$DATA_ROOT")/state/syncthing"
  chmod 600 "$OUT/obsidian-hub-identity-$STAMP.tar.gz"
fi

(cd "$OUT" && sha256sum obsidian-hub-*-"$STAMP".tar.gz > "SHA256SUMS-$STAMP.txt")
echo "备份完成：$OUT（数据包 + 身份包 + SHA256SUMS-$STAMP.txt）"
echo "注意：MCP 令牌不在备份内，迁移时单独安全转移 /etc/obsidian-hub/secrets.env 与 /etc/obsidian-hub/tokens.json（及 agent-tokens.txt 明文，如有）"
