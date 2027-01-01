#!/usr/bin/env bash
# Git 快照：把同步副本快照到独立本地仓库。只备份，不参与同步，不推远程。
set -euo pipefail
CONFIG="${1:-/etc/obsidian-hub/hub.env}"
[[ -f "$CONFIG" ]] && source "$CONFIG"
: "${DATA_ROOT:=/srv/obsidian}"
SRC="$DATA_ROOT/vault"
DST="$DATA_ROOT/snapshots"
mkdir -p "$DST" "$DATA_ROOT/state"
[[ -d "$SRC/.stfolder" ]] || { echo "快照中止：$SRC 不是 Syncthing 文件夹（无 .stfolder）" >&2; exit 1; }
exec 9>"$DATA_ROOT/state/snapshot.lock"; flock -n 9 || { echo "快照已在运行，跳过"; exit 0; }

# 秘密扫描：命中文件名模式或私钥头则中止，只报文件名。
HITS="$(find "$SRC" \( -path "$SRC/密钥" -o -iname '*密码*' -o -iname '*口令*' -o -iname '*password*' \
  -o -iname '*passwd*' -o -iname '*secret*' -o -iname '*token*' -o -iname '*credential*' \
  -o -iname '.env' -o -iname 'id_rsa*' -o -iname 'id_ed25519*' \
  -o -iname '*.key' -o -iname '*.pem' -o -iname '*.p12' -o -iname '*.pfx' -o -iname '*.kdbx' -o -iname '*.ovpn' -o -iname '*.age' -o -iname '*.gpg' \) \
  -print 2>/dev/null | head -n 20)"
if [[ -n "$HITS" ]]; then
  echo "快照中止：发现疑似秘密文件（只列文件名）：" >&2
  echo "$HITS" >&2
  exit 1
fi
# 内容扫描（git add 前）：私钥头与常见 Token 格式，只报文件名。
# sk- 要求前置非词字符，避免 CSS 类名（如 task-sk-…）误报；插件代码不扫内容（文件名级检查保留）。
SECRET_RE='BEGIN [A-Z ]*PRIVATE KEY|AGE-SECRET-KEY-|gh[opusr]_[A-Za-z0-9]{20,}|github_pat_[A-Za-z0-9_]{20,}|glpat-[A-Za-z0-9_-]{20,}|(^|[^A-Za-z0-9_-])sk-[A-Za-z0-9_-]{20,}|AKIA[0-9A-Z]{16}|xox[baprs]-[A-Za-z0-9-]{10,}|AIza[0-9A-Za-z_-]{20,}'
# 内容扫描函数：插件目录仅代码类文件（js/css/map/wasm）免检，其余文件仍扫；
# 版本/回收站/.git 目录任意层级跳过。扫描出错 fail-closed（返回非零）。
scan_content() { # $1=根目录 $2=是否 NUL 分隔输出(1/0)
  local root="$1" nul="${2:-0}" list rc=0
  list="$(mktemp)"
  find "$root" \( -type d \( -name .stversions -o -name .trash -o -name .git \) -prune \) \
    -o \( -path "$root/.obsidian/plugins/*" \( -iname '*.js' -o -iname '*.css' -o -iname '*.map' -o -iname '*.wasm' \) -prune \) \
    -o -type f -print0 >"$list" 2>/dev/null || rc=$?
  if [[ "$rc" -ne 0 ]]; then rm -f "$list"; return 2; fi
  # grep 无命中(1)转 0，出错(>=2)保留，xargs 123 只代表真错误。
  if [[ "$nul" == 1 ]]; then
    xargs -0 -r -a "$list" sh -c 're=$1; shift; grep -lZE --binary-files=text -e "$re" -- "$@"; r=$?; [ "$r" -eq 1 ] && exit 0; exit "$r"' sh "$SECRET_RE" || rc=$?
  else
    xargs -0 -r -a "$list" sh -c 're=$1; shift; grep -lE --binary-files=text -e "$re" -- "$@"; r=$?; [ "$r" -eq 1 ] && exit 0; exit "$r"' sh "$SECRET_RE" || rc=$?
  fi
  rm -f "$list"
  return "$rc"
}
SCAN_RC=0
SCAN_HITS="$(scan_content "$SRC")" || SCAN_RC=$?
if [[ "$SCAN_RC" -ge 2 ]]; then echo "快照中止：内容扫描出错（rc=$SCAN_RC）" >&2; exit 1; fi
if [[ -n "$SCAN_HITS" ]]; then
  echo "快照中止：笔记中发现疑似秘密内容（只列文件名）：" >&2
  printf '%s\n' "$SCAN_HITS" | head -n 20 >&2
  exit 1
fi

rsync -a --delete \
  --exclude '.git' --exclude '.stfolder' --exclude '.stversions' --exclude '.trash' --exclude '*.tmp' \
  --exclude '密钥' --exclude '*密码*' --exclude '*口令*' --exclude '*password*' --exclude '*passwd*' \
  --exclude '*secret*' --exclude '*token*' --exclude '*credential*' --exclude '.env' \
  --exclude 'id_rsa*' --exclude 'id_ed25519*' --exclude '*.key' --exclude '*.KEY' --exclude '*.pem' --exclude '*.PEM' \
  --exclude '*.p12' --exclude '*.P12' --exclude '*.pfx' --exclude '*.PFX' --exclude '*.kdbx' --exclude '*.KDBX' \
  --exclude '*.ovpn' --exclude '*.OVPN' --exclude '*.age' --exclude '*.AGE' --exclude '*.gpg' --exclude '*.GPG' \
  --exclude '.obsidian/cache' \
  --exclude '.obsidian/workspace.json' --exclude '.obsidian/workspace-mobile.json' \
  --exclude '.obsidian/plugins/*/data.json' \
  "$SRC"/ "$DST"/

# 清理 DST 存量排除项（exclude 保护下 --delete 不会清，避免继续进 Git）。
find "$DST" -path "$DST/.git" -prune -o \( -name '密钥' -o -name '.stfolder' -o -name '.stversions' -o -name '.trash' \
  -o -path "$DST/.obsidian/cache" -o -path "$DST/.obsidian/workspace.json" -o -path "$DST/.obsidian/workspace-mobile.json" \
  -o -path "$DST/.obsidian/plugins/*/data.json" \) -exec rm -rf {} + 2>/dev/null || true
find "$DST" -path "$DST/.git" -prune -o -type d \( -iname '*密码*' -o -iname '*口令*' -o -iname '*password*' \
  -o -iname '*passwd*' -o -iname '*secret*' -o -iname '*token*' -o -iname '*credential*' \) \
  -exec rm -rf {} + 2>/dev/null || true
find "$DST" -path "$DST/.git" -prune -o \( -type f -o -type l \) \( -iname '*密码*' -o -iname '*口令*' -o -iname '*password*' \
  -o -iname '*passwd*' -o -iname '*secret*' -o -iname '*token*' -o -iname '*credential*' \
  -o -iname '.env' -o -iname 'id_rsa*' -o -iname 'id_ed25519*' -o -iname '*.key' -o -iname '*.pem' \
  -o -iname '*.p12' -o -iname '*.pfx' -o -iname '*.kdbx' -o -iname '*.ovpn' -o -iname '*.age' -o -iname '*.gpg' -o -iname '*.tmp' \) \
  -print0 2>/dev/null | xargs -0 -r rm -f
# DST 存量内容同扫：命中秘密内容的文件直接删除，绝不进 Git（插件代码除外）。
scan_content "$DST" 1 | xargs -0 -r rm -f
# 终局守卫：DST 仍残留秘密命名或秘密内容则中止，绝不提交。
RESIDUAL="$(find "$DST" -path "$DST/.git" -prune -o \( -name '密钥' -o -name '.stfolder' -o -name '.stversions' -o -name '.trash' \
  -o -path "$DST/.obsidian/cache" -o -path "$DST/.obsidian/workspace.json" -o -path "$DST/.obsidian/workspace-mobile.json" \
  -o -path "$DST/.obsidian/plugins/*/data.json" \
  -o -iname '*密码*' -o -iname '*口令*' -o -iname '*password*' \
  -o -iname '*passwd*' -o -iname '*secret*' -o -iname '*token*' -o -iname '*credential*' \
  -o -iname '.env' -o -iname 'id_rsa*' -o -iname 'id_ed25519*' -o -iname '*.key' -o -iname '*.pem' \
  -o -iname '*.p12' -o -iname '*.pfx' -o -iname '*.kdbx' -o -iname '*.ovpn' -o -iname '*.age' -o -iname '*.gpg' \) \
  -print 2>/dev/null)"
if [[ -n "$RESIDUAL" ]]; then
  echo "快照中止：快照目录仍残留秘密命名文件" >&2; exit 1
fi
DST_SCAN_RC=0
DST_HITS="$(scan_content "$DST")" || DST_SCAN_RC=$?
if [[ "$DST_SCAN_RC" -ge 2 || -n "$DST_HITS" ]]; then
  echo "快照中止：快照目录仍残留秘密内容" >&2; exit 1
fi
cd "$DST"
[[ -d .git ]] || { git init -q -b main; git config user.name "obsidian-hub"; git config user.email "hub@localhost"; }
git add -A -f
# 暂存区终检：staged 文件名或内容命中秘密模式则 reset 并中止，blob 不进历史。
STAGED_NAMES="$(git -c core.quotepath=false diff --cached --diff-filter=AM --name-only)"
shopt -s nocasematch
if [[ "$STAGED_NAMES" =~ (密钥|密码|口令|password|passwd|secret|token|credential|\.env($|$'\n')|id_rsa|id_ed25519|\.(key|pem|p12|pfx|kdbx|ovpn|age|gpg)($|$'\n')) ]]; then
  git reset -q; echo "快照中止：暂存区含秘密命名文件" >&2; exit 1
fi
STAGED_DIFF="$(git diff --cached --diff-filter=AM -U0 --no-color -- . ':(exclude).obsidian/plugins/**/*.js' ':(exclude).obsidian/plugins/**/*.css' ':(exclude).obsidian/plugins/**/*.map' ':(exclude).obsidian/plugins/**/*.wasm')"
STAGED_HITS="$(grep -cE "^\+.*($SECRET_RE)" <<<"$STAGED_DIFF" || true)"
if [[ "$STAGED_HITS" -gt 0 ]]; then
  git reset -q; echo "快照中止：暂存区含秘密内容" >&2; exit 1
fi
if git diff --cached --quiet; then
  echo "无变化，不产生空提交"
else
  git commit -q -m "snapshot $(date '+%Y-%m-%d %H:%M:%S %Z')"
  echo "快照提交完成：$(git rev-parse --short HEAD)"
fi
