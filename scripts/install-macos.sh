#!/bin/bash
# 在当前用户的 macOS 图形会话运行；配置和程序保留在指定目录。
set -euo pipefail
if [[ $(uname -s) != Darwin || $# -gt 1 ]]; then
  printf '%s\n' '用法（macOS）：install-macos.sh [主目录内的安装目录]' >&2
  exit 2
fi
ROOT="$(cd "$(dirname "$0")/.." && pwd)"
PREFIX="${1:-$HOME/.linkgate}"
[[ "$PREFIX" = /* ]] || PREFIX="$PWD/$PREFIX"
umask 077
STAGE="$(mktemp -d "${TMPDIR:-/tmp}/linkgate-install.XXXXXXXX")"
# Only remove the exact files generated in this private staging directory.
cleanup_stage() {
  local f
  for f in "$STAGE/linkgate" "$STAGE/linkgate-tray"; do
    if [[ -f "$f" ]]; then /bin/rm -- "$f"; fi
  done
  /bin/rmdir -- "$STAGE"
}
trap cleanup_stage EXIT
cd "$ROOT"
CGO_ENABLED=0 go build -trimpath -o "$STAGE/linkgate" ./cmd/linkgate
args=()
if CGO_ENABLED=1 go build -trimpath -o "$STAGE/linkgate-tray" ./cmd/linkgate-tray; then
  args=(-script-tray "$STAGE/linkgate-tray")
else
  printf '%s\n' '未构建托盘；仅在不存在托盘登记时允许安装内核。' >&2
fi
if [[ ${#args[@]} -gt 0 ]]; then
  "$STAGE/linkgate" -install -script-prefix "$PREFIX" "${args[@]}"
else
  "$STAGE/linkgate" -install -script-prefix "$PREFIX"
fi
printf '%s\n' '安装登记已提交；尚未验证管理接口或实际转发。'
