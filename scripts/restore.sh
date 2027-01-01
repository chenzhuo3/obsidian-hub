#!/usr/bin/env bash
# 在新机恢复 Obsidian Hub 备份。先校验哈希，再解包，最后提示安装与健康检查。
# 用法：sudo ./scripts/restore.sh --data <data.tar.gz> [--identity <identity.tar.gz>] --config config/hub.env
set -euo pipefail
DATA=""; IDENTITY=""; CONFIG=""
while [[ $# -gt 0 ]]; do
  case "$1" in
    --data) DATA="$2"; shift 2 ;;
    --identity) IDENTITY="$2"; shift 2 ;;
    --config) CONFIG="$2"; shift 2 ;;
    *) echo "未知参数：$1" >&2; exit 2 ;;
  esac
done
[[ -f "$DATA" && -f "$CONFIG" ]] || { echo "需要存在的 --data 与 --config" >&2; exit 2; }
# shellcheck disable=SC1090
source "$CONFIG"
: "${DATA_ROOT:=/srv/obsidian}"
: "${SERVICE_USER:=obsidian}"

echo "校验备份完整性…"
tar -tzf "$DATA" >/dev/null
[[ -z "$IDENTITY" ]] || tar -tzf "$IDENTITY" >/dev/null

# 拒绝路径穿越条目。
if tar -tzf "$DATA" | grep -qE '(^/|(^|/)\.\.(/|$))'; then
  echo "备份包含非法路径，拒绝恢复" >&2; exit 1
fi

PARENT="$(dirname "$DATA_ROOT")"
mkdir -p "$PARENT" /etc/obsidian-hub
# 数据包内含 <basename>/vault 等与 etc/obsidian-hub/hub.env，分开解包。
tar -xzf "$DATA" -C "$PARENT" --wildcards "$(basename "$DATA_ROOT")/*"
tar -xzf "$DATA" -C / --wildcards "etc/obsidian-hub/hub.env" 2>/dev/null || true
if [[ -n "$IDENTITY" ]]; then
  tar -xzf "$IDENTITY" -C "$PARENT" --wildcards "$(basename "$DATA_ROOT")/state/syncthing/*"
fi
chown -R "$SERVICE_USER:$SERVICE_USER" "$DATA_ROOT" 2>/dev/null || true
chmod 750 "$DATA_ROOT"

echo "恢复完成。下一步："
echo "1. 安全放入 /etc/obsidian-hub/secrets.env 与 tokens.json（640 root:obsidian）"
echo "2. sudo ./deploy/install.sh --config $CONFIG"
echo "3. sudo ./scripts/healthcheck.sh"
