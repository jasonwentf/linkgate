#!/bin/bash
# 只卸载本脚本管理的登记；不删除程序、配置、令牌或日志。
set -euo pipefail
if [[ $(uname -s) != Darwin || $# -gt 1 ]]; then
  printf '%s\n' '用法（macOS）：uninstall-macos.sh [主目录内的安装目录]' >&2
  exit 2
fi
ROOT="$(cd "$(dirname "$0")/.." && pwd)"
PREFIX="${1:-$HOME/.linkgate}"
[[ "$PREFIX" = /* ]] || PREFIX="$PWD/$PREFIX"
# Build a fresh helper rather than executing a possibly foreign or old target.
umask 077
STAGE="$(mktemp -d "${TMPDIR:-/tmp}/linkgate-uninstall.XXXXXXXX")"
trap 'if [[ -f "$STAGE/linkgate" ]]; then /bin/rm -- "$STAGE/linkgate"; fi; /bin/rmdir -- "$STAGE"' EXIT
cd "$ROOT"
CGO_ENABLED=0 go build -trimpath -o "$STAGE/linkgate" ./cmd/linkgate
"$STAGE/linkgate" -uninstall -script-prefix "$PREFIX"
printf '%s\n' '本脚本登记已卸载或不存在；程序、配置、令牌和日志保留。'
