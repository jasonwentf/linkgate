#!/usr/bin/env bash
set -euo pipefail

deploy_dir=$(cd "$(dirname "$0")" && pwd)
tmpdir=$(mktemp -d "${TMPDIR:-/tmp}/linkgate-packaging-test.XXXXXX")
trap 'rm -rf -- "$tmpdir"' EXIT
stub_dir=$tmpdir/bin
calls=$tmpdir/calls
mkdir "$stub_dir"

# Give the package scripts only mocks, never the host's privileged commands.
cat >"$tmpdir/mock" <<'MOCK'
#!/bin/sh
cmd=${0##*/}
case "$cmd" in
  id) exit 1 ;;
  mkdir|chown|chmod) exit 0 ;;
esac
printf '%s%s\n' "$cmd" "${*:+ $*}" >> "$CALLS"
case "$cmd:$1" in
  systemctl:is-enabled)
    printf '%s\n' "$ENABLED"
    [ "$ENABLED" = enabled ] || [ "$ENABLED" = enabled-runtime ]
    ;;
  systemctl:is-active) [ "$ACTIVE" = active ] ;;
  policy-rc.d:*) exit 101 ;;
esac
MOCK
chmod +x "$tmpdir/mock"
add_stub() {
  ln -s "$tmpdir/mock" "$stub_dir/$1"
}
for stub in systemctl id useradd mkdir chown chmod; do
  add_stub "$stub"
done

run_script() {
  local script=$1
  shift
  : >"$calls"
  PATH="$stub_dir" CALLS="$calls" ENABLED="${enabled:-disabled}" ACTIVE="${active:-inactive}" \
    /bin/sh "$deploy_dir/$script" "$@"
}

expect_calls() {
  local label=$1
  shift
  if ! { if (($#)); then printf '%s\n' "$@"; fi; } | diff -u - "$calls"; then
    printf 'FAIL: %s\n' "$label" >&2
    exit 1
  fi
  printf 'ok: %s\n' "$label"
}

run_script nfpm-preremove.sh upgrade 0.4.0
expect_calls 'deb prerm upgrade does not stop or disable'
run_script nfpm-preremove.sh deconfigure
expect_calls 'deb prerm deconfigure does not stop or disable'
run_script nfpm-preremove.sh 1
expect_calls 'rpm preun upgrade does not stop or disable'
run_script nfpm-preremove.sh failed-upgrade 0.3.0 0.4.0
expect_calls 'deb prerm failed-upgrade does not stop or disable'
for arg in remove 0; do
  run_script nfpm-preremove.sh "$arg"
  expect_calls "preremove $arg stops and disables" \
    'systemctl stop linkgate.service' 'systemctl disable linkgate.service'
done

provision='useradd --system --home /var/lib/linkgate --shell /usr/sbin/nologin linkgate'
enabled_query='systemctl is-enabled linkgate.service'
active_query='systemctl is-active --quiet linkgate.service'

run_script nfpm-postinstall.sh 1
expect_calls 'fresh rpm install enables and starts' \
  "$provision" 'systemctl daemon-reload' "$enabled_query" \
  'systemctl enable linkgate.service' 'systemctl start linkgate.service'

check_upgrade_states() {
  local package=$1 restart_call=$2
  shift 2

  enabled=enabled active=active run_script nfpm-postinstall.sh "$@"
  expect_calls "$package upgrade restarts an active enabled unit" \
    "$provision" 'systemctl daemon-reload' "$enabled_query" "$active_query" "$restart_call"

  enabled=enabled run_script nfpm-postinstall.sh "$@"
  expect_calls "$package upgrade leaves a stopped enabled unit stopped" \
    "$provision" 'systemctl daemon-reload' "$enabled_query" "$active_query"

  active=active run_script nfpm-postinstall.sh "$@"
  expect_calls "$package upgrade restarts an active disabled unit without enabling it" \
    "$provision" 'systemctl daemon-reload' "$enabled_query" "$active_query" "$restart_call"

  run_script nfpm-postinstall.sh "$@"
  expect_calls "$package upgrade leaves a stopped disabled unit alone" \
    "$provision" 'systemctl daemon-reload' "$enabled_query" "$active_query"
}

check_upgrade_states rpm 'systemctl restart linkgate.service' 2

add_stub policy-rc.d
enabled=enabled active=active run_script nfpm-postinstall.sh 2
expect_calls 'systemctl fallback honors policy-rc.d denial' \
  "$provision" 'systemctl daemon-reload' "$enabled_query" "$active_query" 'policy-rc.d linkgate.service restart'

add_stub deb-systemd-helper
add_stub deb-systemd-invoke
run_script nfpm-postinstall.sh configure ''
expect_calls 'fresh deb install enables and starts through Debian helpers' \
  "$provision" 'systemctl daemon-reload' "$enabled_query" \
  'deb-systemd-helper enable linkgate.service' 'deb-systemd-invoke start linkgate.service'

check_upgrade_states deb 'deb-systemd-invoke restart linkgate.service' configure 0.3.0

enabled=masked run_script nfpm-postinstall.sh configure 0.3.0
expect_calls 'deb upgrade never starts a masked unit' \
  "$provision" 'systemctl daemon-reload' "$enabled_query"

printf 'Linux packaging checks passed.\n'
