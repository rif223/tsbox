#!/bin/bash
# Checks the hardened systemd unit of "tsbox setup" on a real Linux host (issue #8): installs the unit,
# restarts tsboxd under systemd and runs a box with every isolating driver that is set up, plus a build and
# the dev-driver refusal of the system daemon. Run as root on a test machine (it replaces the unit):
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
check() { if "$@"; then echo "ok   $*"; else echo "FAIL $*"; fail=1; fi; }

echo "== install the unit"
"$TSBOX" setup --no-rootfs --force >/dev/null || { echo "tsbox setup failed" >&2; exit 1; }
systemctl restart tsboxd
sleep 2
check systemctl is-active --quiet tsboxd
for p in NoNewPrivileges ProtectSystem ProtectKernelModules ProtectKernelLogs ProtectClock RestrictRealtime \
  RestrictSUIDSGID LockPersonality SystemCallArchitectures ProtectKernelTunables ProtectHostname \
  RestrictAddressFamilies CapabilityBoundingSet; do
  echo "     $(systemctl show tsboxd -p "$p")"
done
systemd-analyze security tsboxd 2>/dev/null | tail -n 1

doctor="$("$TSBOX" doctor 2>/dev/null)"
for drv in gvisor firecracker; do
  label=gVisor
  [ "$drv" = firecracker ] && label=Firecracker
  if grep -q "isolation.*$label usable" <<<"$doctor"; then
    echo "== $drv: build and run"
    check "$TSBOX" run --driver "$drv" --name "unit-test-$drv" examples/hello.ts
    "$TSBOX" rm -f "unit-test-$drv" >/dev/null 2>&1
  elif grep -qw "$drv" <<<"${REQUIRE:-}"; then
    echo "FAIL $drv is required but not usable:"; grep -E "isolation|$label|fc |e2fsprogs|KVM" <<<"$doctor"; fail=1
  else
    echo "== $drv: not set up, skipped"
  fi
done

echo "== the system daemon refuses the dev driver"
if "$TSBOX" run --driver dev --name unit-test-dev examples/hello.ts >/dev/null 2>&1; then
  echo "FAIL dev driver was accepted"; fail=1
else
  echo "ok   dev driver refused"
fi
"$TSBOX" rm -f unit-test-dev >/dev/null 2>&1

echo "== tsboxd log (warnings and errors)"
journalctl -u tsboxd --since "-5 min" --no-pager | grep -Ei "warn|error|denied|read-only" | tail -n 20
if [ "$fail" = 0 ]; then echo "== all checks passed"; else echo "== some checks FAILED"; fi
exit "$fail"
