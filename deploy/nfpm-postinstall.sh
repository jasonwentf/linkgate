#!/bin/sh
set -e

# Create the linkgate system user (no login) and its state dir.
if ! id linkgate >/dev/null 2>&1; then
  useradd --system --home /var/lib/linkgate --shell /usr/sbin/nologin linkgate 2>/dev/null || true
fi
mkdir -p /etc/linkgate /var/lib/linkgate
chown linkgate:linkgate /var/lib/linkgate 2>/dev/null || true
if [ -f /etc/linkgate/config.yaml ]; then
  chown root:linkgate /etc/linkgate/config.yaml 2>/dev/null || true
  chmod 0640 /etc/linkgate/config.yaml 2>/dev/null || true
fi

if ! command -v systemctl >/dev/null 2>&1; then
  exit 0
fi
systemctl daemon-reload >/dev/null 2>&1 || true

# dpkg passes the last configured version; rpm passes the number of instances.
case "${1:-}" in
  configure)
    if [ -n "${2:-}" ]; then
      action=restart
    else
      action=start
    fi
    ;;
  1) action=start ;;
  '' | *[!0-9]*) exit 0 ;;
  *)
    [ "$1" -gt 1 ] || exit 0
    action=restart
    ;;
esac

unit=linkgate.service
enabled_state=$(systemctl is-enabled "$unit" 2>/dev/null || true)
case "$enabled_state" in
  masked | masked-runtime) exit 0 ;;
esac

if [ "$action" = start ]; then
  if command -v deb-systemd-helper >/dev/null 2>&1; then
    deb-systemd-helper enable "$unit" >/dev/null || true
  else
    systemctl enable "$unit" >/dev/null 2>&1 || true
  fi
elif ! systemctl is-active --quiet "$unit"; then
  # Boot enablement does not mean the administrator wants it running now.
  exit 0
fi

if command -v deb-systemd-invoke >/dev/null 2>&1; then
  deb-systemd-invoke "$action" "$unit" || true
elif ! command -v policy-rc.d >/dev/null 2>&1 || policy-rc.d "$unit" "$action"; then
  systemctl "$action" "$unit" || true
fi
