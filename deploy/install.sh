#!/usr/bin/env bash
# Obsidian Hub 通用安装/升级：Debian/Ubuntu + systemd + Tailscale，云厂商无关。
# 用法：sudo ./deploy/install.sh --config config/hub.env [--dry-run]
set -euo pipefail

CONFIG=""
DRY_RUN=0
while [[ $# -gt 0 ]]; do
  case "$1" in
    --config) CONFIG="$2"; shift 2 ;;
    --dry-run) DRY_RUN=1; shift ;;
    *) echo "未知参数：$1" >&2; exit 2 ;;
  esac
done
[[ -n "$CONFIG" && -f "$CONFIG" ]] || { echo "必须提供存在的 --config 文件" >&2; exit 2; }

# shellcheck disable=SC1090
source "$CONFIG"
: "${HUB_NAME:=obsidian-hub}"
: "${DATA_ROOT:=/srv/obsidian}"
: "${INSTALL_ROOT:=/opt/obsidian-hub}"
: "${SERVICE_USER:=obsidian}"
: "${SYNCTHING_PORT:=22000}"
: "${SYNCTHING_GUI_PORT:=8384}"
: "${MCP_PORT:=27125}"
: "${SNAPSHOT_SCHEDULE:=hourly}"
: "${SYNCTHING_MEMORY_MAX:=220M}"
: "${MCP_MEMORY_MAX:=160M}"

# Tailscale IP：配置优先，否则自动探测；探测不到就停，绝不改绑公网。
if [[ -z "${HUB_TS_IP:-}" ]]; then
  if command -v tailscale >/dev/null 2>&1; then
    HUB_TS_IP="$(tailscale ip -4 2>/dev/null | head -n1 || true)"
  fi
fi
if [[ -z "${HUB_TS_IP:-}" ]]; then
  echo "无法确定 Tailscale IPv4：请先加入 Tailscale，或在配置中填写 HUB_TS_IP（必须是 100.x 内网地址）" >&2
  exit 1
fi
case "$HUB_TS_IP" in
  100.*) ;;
  *) echo "HUB_TS_IP=$HUB_TS_IP 不是 Tailscale 100.x 地址，拒绝安装" >&2; exit 1 ;;
esac

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
VERSION="${VERSION:-$(git -C "$REPO_ROOT" rev-parse --short HEAD 2>/dev/null || echo dev)}"
[[ "$VERSION" =~ ^[A-Za-z0-9][A-Za-z0-9._-]*$ ]] || { echo "VERSION 不合法：$VERSION" >&2; exit 2; }
RELEASE_DIR="$INSTALL_ROOT/releases/$VERSION"

run() {
  if [[ "$DRY_RUN" == "1" ]]; then
    echo "[dry-run] $*"
  else
    "$@"
  fi
}

echo "中枢名称：$HUB_NAME"
echo "Tailscale IP：$HUB_TS_IP"
echo "数据目录：$DATA_ROOT"
echo "安装版本：$VERSION -> $RELEASE_DIR"

if [[ "$DRY_RUN" != "1" && "$(id -u)" != "0" ]]; then
  echo "请用 sudo 运行（--dry-run 除外）" >&2; exit 1
fi

# 依赖检查（只装软件包，不擅自改网络/防火墙）。
command -v systemctl >/dev/null 2>&1 || { echo "缺少 systemd" >&2; exit 1; }
MISSING=()
for cmd in git curl rsync syncthing python3 flock ss; do
  if ! command -v "$cmd" >/dev/null 2>&1; then
    case "$cmd" in flock) MISSING+=(util-linux);; ss) MISSING+=(iproute2);; *) MISSING+=("$cmd");; esac
  fi
done
if [[ ${#MISSING[@]} -gt 0 ]]; then
  echo "缺少依赖 ${MISSING[*]}：将通过 apt 安装（需要网络）"
  run apt-get update
  run env DEBIAN_FRONTEND=noninteractive apt-get install -y "${MISSING[@]}"
fi

# 服务用户与目录。
if ! id "$SERVICE_USER" >/dev/null 2>&1; then
  run useradd --system --home-dir "$DATA_ROOT" --shell /usr/sbin/nologin "$SERVICE_USER"
fi
run mkdir -p "$DATA_ROOT"/{vault,snapshots,state,audit} "$INSTALL_ROOT/releases" /etc/obsidian-hub
run chown "root:$SERVICE_USER" /etc/obsidian-hub
run chmod 750 /etc/obsidian-hub
run chown -R "$SERVICE_USER:$SERVICE_USER" "$DATA_ROOT"
run chmod 750 "$DATA_ROOT" "$DATA_ROOT"/{vault,snapshots,state,audit}

# 发布版本目录 + current 软链（升级/回滚不动数据）。
run mkdir -p "$RELEASE_DIR"
if [[ "$DRY_RUN" != "1" ]]; then
  SECRET_IN_REPO="$(find "$REPO_ROOT" -path "$REPO_ROOT/.git" -prune -o \( -iname '*密码*' -o -iname '*口令*' -o -name '密钥' -o -iname '*password*' -o -iname '*passwd*' -o -iname '*secret*' -o -iname '*token*' -o -iname '*credential*' -o -iname '.env' -o -iname '*.env' -o -iname 'id_rsa*' -o -iname 'id_ed25519*' -o -iname '*.key' -o -iname '*.pem' -o -iname '*.p12' -o -iname '*.pfx' -o -iname '*.kdbx' -o -iname '*.ovpn' -o -iname '*.age' -o -iname '*.gpg' \) -print | grep -vE '/(vault|state|snapshots|backup-[^/]*)/|/config/hub\.env$' || true)"
  if [[ -n "$SECRET_IN_REPO" ]]; then echo "拒绝安装：仓库内含秘密命名文件（只列文件名）：" >&2; printf '%s\n' "$SECRET_IN_REPO" >&2; exit 1; fi
  rsync -a --delete --exclude .git --exclude config/hub.env \
    --exclude 'secrets.env' --exclude 'tokens.json' --exclude 'agent-tokens.txt' \
    --exclude '.env' --exclude '*.key' --exclude '*.pem' --exclude '*.p12' --exclude '*.pfx' \
    --exclude 'vault/' --exclude 'state/' --exclude 'snapshots/' --exclude 'backup-*/' \
    "$REPO_ROOT"/ "$RELEASE_DIR"/
  chown -R "root:$SERVICE_USER" "$RELEASE_DIR"
  chmod -R u+rwX,g+rX,o-rwx "$RELEASE_DIR"
  chown "root:$SERVICE_USER" "$INSTALL_ROOT" "$INSTALL_ROOT/releases"
  chmod 750 "$INSTALL_ROOT" "$INSTALL_ROOT/releases"
  [[ -f "$RELEASE_DIR/bin/obsidian-mcp" ]] && chmod 755 "$RELEASE_DIR/bin/obsidian-mcp"
  ln -sfn "$RELEASE_DIR" "$INSTALL_ROOT/current"
fi

# 渲染 systemd 单元。
render() {
  local src="$1" dst="$2"
  if [[ "$DRY_RUN" == "1" ]]; then
    echo "[dry-run] 渲染 $src -> $dst"
    return
  fi
  sed -e "s|__HUB_NAME__|$HUB_NAME|g" \
      -e "s|__HUB_TS_IP__|$HUB_TS_IP|g" \
      -e "s|__DATA_ROOT__|$DATA_ROOT|g" \
      -e "s|__INSTALL_ROOT__|$INSTALL_ROOT|g" \
      -e "s|__SERVICE_USER__|$SERVICE_USER|g" \
      -e "s|__SYNCTHING_PORT__|$SYNCTHING_PORT|g" \
      -e "s|__SYNCTHING_GUI_PORT__|$SYNCTHING_GUI_PORT|g" \
      -e "s|__MCP_PORT__|$MCP_PORT|g" \
      -e "s|__SNAPSHOT_SCHEDULE__|$SNAPSHOT_SCHEDULE|g" \
      -e "s|__SYNCTHING_MEMORY_MAX__|$SYNCTHING_MEMORY_MAX|g" \
      -e "s|__MCP_MEMORY_MAX__|$MCP_MEMORY_MAX|g" \
      "$src" > "$dst"
}
for unit in "$REPO_ROOT"/deploy/systemd/*.service "$REPO_ROOT"/deploy/systemd/*.timer; do
  render "$unit" "/etc/systemd/system/$(basename "$unit")"
done

# 非秘密配置落盘；秘密文件不存在时生成空模板并收紧权限（令牌人工填入）。
run install -m 644 "$CONFIG" /etc/obsidian-hub/hub.env
if [[ ! -f /etc/obsidian-hub/secrets.env ]]; then
  if [[ "$DRY_RUN" != "1" ]]; then
    cat > /etc/obsidian-hub/secrets.env <<'EOF'
# Syncthing API Key（MCP 读取）。MCP 令牌哈希在 tokens.json。不要提交到 Git，不要贴到聊天。
OBSIDIAN_SYNCTHING_API_KEY=
EOF
    chown "root:$SERVICE_USER" /etc/obsidian-hub/secrets.env
    chmod 640 /etc/obsidian-hub/secrets.env
  else
    echo "[dry-run] 生成 /etc/obsidian-hub/secrets.env 模板（640）"
  fi
fi

# MCP 令牌文件模板（只存哈希；真实令牌在服务器上生成后填入哈希）。
if [[ ! -f /etc/obsidian-hub/tokens.json && "$DRY_RUN" != "1" ]]; then
  echo '{"agents":[]}' > /etc/obsidian-hub/tokens.json
  chown "root:$SERVICE_USER" /etc/obsidian-hub/tokens.json
  chmod 640 /etc/obsidian-hub/tokens.json
fi

# 旧骨架 secrets.env 变量迁移 + 既有秘密文件权限修复。
if [[ "$DRY_RUN" != "1" && -f /etc/obsidian-hub/secrets.env ]]; then
  if ! grep -q '^OBSIDIAN_SYNCTHING_API_KEY=' /etc/obsidian-hub/secrets.env && grep -q '^SYNCTHING_API_KEY=' /etc/obsidian-hub/secrets.env; then
    echo "OBSIDIAN_SYNCTHING_API_KEY=$(grep '^SYNCTHING_API_KEY=' /etc/obsidian-hub/secrets.env | cut -d= -f2-)" >> /etc/obsidian-hub/secrets.env
  fi
  chown "root:$SERVICE_USER" /etc/obsidian-hub/secrets.env; chmod 640 /etc/obsidian-hub/secrets.env
fi
if [[ "$DRY_RUN" != "1" && -f /etc/obsidian-hub/tokens.json ]]; then
  chown "root:$SERVICE_USER" /etc/obsidian-hub/tokens.json; chmod 640 /etc/obsidian-hub/tokens.json
fi

run systemctl daemon-reload
run systemctl enable obsidian-snapshot.timer
# Syncthing 配置先离线生成并硬化（只绑 Tailscale、关发现/中继/NAT），硬化成功才启动；失败 fail-closed。
if [[ "$DRY_RUN" != "1" ]]; then
  systemctl stop obsidian-syncthing.service 2>/dev/null || true
  systemctl disable obsidian-syncthing.service 2>/dev/null || true
  if [[ ! -f "$DATA_ROOT/state/syncthing/config.xml" ]]; then
    runuser -u "$SERVICE_USER" -- syncthing generate --home="$DATA_ROOT/state/syncthing" --skip-port-probing --no-default-folder >/dev/null
  fi
  HUB_TS_IP="$HUB_TS_IP" SYNCTHING_PORT="$SYNCTHING_PORT" DATA_ROOT="$DATA_ROOT" python3 - <<'PYEOF'
import os, xml.etree.ElementTree as ET
cfg=os.path.join(os.environ['DATA_ROOT'],'state/syncthing/config.xml')
tree=ET.parse(cfg); opts=tree.getroot().find('options')
for e in opts.findall('listenAddress'): opts.remove(e)
la=ET.Element('listenAddress'); la.text=f"tcp://{os.environ['HUB_TS_IP']}:{os.environ['SYNCTHING_PORT']}"; opts.insert(0,la)
for k in ['globalAnnounceEnabled','localAnnounceEnabled','relaysEnabled','natEnabled','crashReportingEnabled']:
    e=opts.find(k)
    if e is None: e=ET.SubElement(opts,k)
    e.text='false'
tree.write(cfg,xml_declaration=True,encoding='UTF-8')
PYEOF
  chown "$SERVICE_USER:$SERVICE_USER" "$DATA_ROOT/state/syncthing/config.xml"
  grep -q "<listenAddress>tcp://$HUB_TS_IP:$SYNCTHING_PORT</listenAddress>" "$DATA_ROOT/state/syncthing/config.xml" \
    || { systemctl disable obsidian-syncthing.service 2>/dev/null || true; echo "Syncthing 硬化校验失败，拒绝启动并禁用自启" >&2; exit 1; }
fi
run systemctl enable obsidian-syncthing.service
run systemctl restart obsidian-syncthing.service obsidian-snapshot.timer
if [[ -x "$INSTALL_ROOT/current/bin/obsidian-mcp" ]]; then
  run systemctl enable obsidian-mcp.service
  run systemctl restart obsidian-mcp.service
  echo "Syncthing 与 MCP 已启用并重启（升级生效）。"
else
  echo "Syncthing 已启用。MCP 二进制未就位（$INSTALL_ROOT/current/bin/obsidian-mcp），就位后启用：systemctl enable --now obsidian-mcp.service"
fi
echo "安装完成。下一步：sudo ./scripts/healthcheck.sh"
