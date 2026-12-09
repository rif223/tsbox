#!/bin/bash
# Checks the hardened systemd unit of "tsbox setup" on a real Linux host (issue #8): installs the unit,
# restarts tsboxd under systemd as the user tsbox (no root, docs/rootless-daemon.md) and runs a box with
# every isolating driver that is set up (no process of a box may run as root), plus a build and the
# dev-driver refusal of the system daemon. Run as root on a test machine (it replaces the unit):
#   sudo bash scripts/test-systemd-unit.sh            # uses tsbox from PATH
#   sudo TSBOX=./tsbox bash scripts/test-systemd-unit.sh
#   sudo REQUIRE="gvisor firecracker" bash scripts/test-systemd-unit.sh   # fail instead of skipping these
set -uo pipefail
TSBOX="${TSBOX:-$(command -v tsbox)}"
[ "$(id -u)" = 0 ] || { echo "run as root" >&2; exit 2; }
[ -x "$TSBOX" ] || { echo "tsbox not found (TSBOX=…)" >&2; exit 2; }
cd "$(dirname "$0")/.." || exit 2
# Talk to the systemd-managed daemon only, never to an autostarted user daemon.
export TSBOX_HOST="${TSBOX_HOST:-unix:///run/tsbox/tsboxd.sock}" TSBOX_NO_AUTOSTART=1
fail=0
# The scripts go to a temporary directory (the CLI uploads a script's directory, so tsbox needs no access).
tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT
chmod 0755 "$tmp"
cp examples/hello.ts "$tmp/hello.ts"
check() { if "$@"; then echo "ok   $*"; else echo "FAIL $*"; fail=1; fi; }

echo "== install the unit"
"$TSBOX" setup --no-rootfs --force >"$tmp/setup.log" 2>&1 || { cat "$tmp/setup.log"; echo "tsbox setup failed" >&2; exit 1; }
# runsc's debug logs (TSBOX_RUNSC_DEBUG), printed when a box fails; the drop-in goes away at the end.
dbg=/var/lib/tsbox/runsc-debug
rm -rf "$dbg" && install -d -o tsbox -g tsbox "$dbg"
mkdir -p /etc/systemd/system/tsboxd.service.d
printf '[Service]
Environment=TSBOX_RUNSC_DEBUG=%s
' "$dbg" >/etc/systemd/system/tsboxd.service.d/test-debug.conf
trap 'rm -rf "$tmp" "$dbg" /etc/systemd/system/tsboxd.service.d/test-debug.conf; systemctl daemon-reload' EXIT
systemctl daemon-reload
systemctl restart tsboxd
sleep 2
check systemctl is-active --quiet tsboxd
pid="$(systemctl show -p MainPID --value tsboxd)"
user="$(ps -o user= -p "$pid" | tr -d ' ')"
echo "     tsboxd runs as: $user"
check test "$user" = tsbox
for p in User Delegate ProtectSystem PrivateTmp ProtectHome ProtectProc DevicePolicy SystemCallFilter \
  RestrictAddressFamilies CapabilityBoundingSet; do
  echo "     $(systemctl show tsboxd -p "$p" | cut -c1-150)"
done
systemd-analyze security tsboxd 2>/dev/null | tail -n 1

# rootuids lists the host UIDs of the box processes of the daemon that are 0 (sentry, gofer, VMM).
rootuids() {
  local cg
  cg="/sys/fs/cgroup$(sed -n 's/^0:://p' "/proc/$pid/cgroup" | sed 's#/daemon$##')"
  find "$cg" -mindepth 2 -name cgroup.procs -not -path "*/daemon/*" -exec cat {} + 2>/dev/null |
    while read -r p; do ps -o uid=,comm= -p "$p"; done | awk '$1 == 0'
}

doctor="$("$TSBOX" doctor 2>/dev/null)"
for drv in gvisor firecracker; do
  label=gVisor
  [ "$drv" = firecracker ] && label=Firecracker
  if grep -q "isolation.*$label usable" <<<"$doctor"; then
    echo "== $drv: build and run"
    check "$TSBOX" run --driver "$drv" --name "unit-test-$drv" "$tmp/hello.ts"
    if [ "$drv" = gvisor ] && [ "$fail" = 1 ]; then
      echo "     runsc debug logs (errors, last lines):"
      grep -hiE "error|fatal|panic|denied|not permitted|failed" "$dbg"/* 2>/dev/null | tail -n 40 | cut -c1-300
    fi
    "$TSBOX" rm -f "unit-test-$drv" >/dev/null 2>&1
    echo "== $drv: no box process runs as root"
    printf 'await new Promise((r) => setTimeout(r, 15000));\n' >"$tmp/wait.ts"
    "$TSBOX" run --driver "$drv" --name "unit-wait-$drv" "$tmp/wait.ts" >/dev/null 2>&1 &
    sleep 8
    root="$(rootuids)"
    if [ -z "$root" ]; then echo "ok   no root process in the box cgroups"; else echo "FAIL root processes: $root"; fail=1; fi
    wait
    "$TSBOX" rm -f "unit-wait-$drv" >/dev/null 2>&1
  elif grep -qw "$drv" <<<"${REQUIRE:-}"; then
    echo "FAIL $drv is required but not usable:"; grep -E "isolation|$label|fc |e2fsprogs|KVM" <<<"$doctor"; fail=1
  else
    echo "== $drv: not set up, skipped"
  fi
done

echo "== the system daemon refuses the dev driver"
if "$TSBOX" run --driver dev --name unit-test-dev "$tmp/hello.ts" >/dev/null 2>&1; then
  echo "FAIL dev driver was accepted"; fail=1
else
  echo "ok   dev driver refused"
fi
"$TSBOX" rm -f unit-test-dev >/dev/null 2>&1

echo "== a script in a directory tsbox may not read runs: the CLI uploads the directory"
mkdir -m 0700 "$tmp/private" && cp examples/hello.ts "$tmp/private/"
check "$TSBOX" run --driver gvisor --name unit-test-private "$tmp/private/hello.ts"
"$TSBOX" rm -f unit-test-private >/dev/null 2>&1

echo "== the system daemon reads no script by path (create without an uploaded context)"
spec='{"spec":{"name":"unit-test-path","driver":"gvisor","scripts":[{"name":"main","entry":"'"$tmp"'/hello.ts"}]}}'
out="$(curl -s --unix-socket /run/tsbox/tsboxd.sock -X POST -H 'Content-Type: application/json' -d "$spec" http://tsboxd/v1/boxes)"
if grep -q "reads no script by path" <<<"$out"; then echo "ok   refused"; else echo "FAIL $out"; fail=1; fi
"$TSBOX" rm -f unit-test-path >/dev/null 2>&1

echo "== tsboxd log (warnings and errors)"
journalctl -u tsboxd --since "-5 min" --no-pager | grep -Ei "warn|error|denied|read-only" | tail -n 20
if [ "$fail" = 0 ]; then echo "== all checks passed"; else echo "== some checks FAILED"; fi
exit "$fail"
