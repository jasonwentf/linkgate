#!/bin/sh
set -e

# dpkg: remove; rpm: zero instances remain. Never stop on upgrade/deconfigure.
case "${1:-}" in
  remove | 0) ;;
  *) exit 0 ;;
esac

if command -v systemctl >/dev/null 2>&1; then
  systemctl stop linkgate.service >/dev/null 2>&1 || true
  systemctl disable linkgate.service >/dev/null 2>&1 || true
fi
