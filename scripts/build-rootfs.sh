#!/usr/bin/env bash
# Builds the rootfs for the gVisor and Firecracker drivers (as root, Linux):
#   Debian (minbase) + the built-in runtimes v8 and quickjs at /opt/tsbox/rt (runtimes/build.sh, make runtimes)
#   + /etc/tsbox/runtime.json; optionally Deno at /usr/local/bin/deno (runtime "deno", only with
#   tsbox daemon --allow-runtime deno), without further packages.
#
#   sudo scripts/build-rootfs.sh                 # to /var/lib/tsbox/rootfs, runtimes from out/runtimes
#   RUNTIMES=/path/to/runtimes sudo -E scripts/build-rootfs.sh
#   DENO=$(command -v deno) sudo -E scripts/build-rootfs.sh     # also the runtime deno
#   RUNTIMES=none DENO=... sudo -E scripts/build-rootfs.sh    # Deno only (the image of earlier releases)
#   OUT=/srv/tsbox/rootfs DENO=/opt/deno sudo -E scripts/build-rootfs.sh
#   PROFILE=deno-next DENO=/opt/deno-next sudo -E scripts/build-rootfs.sh   # named profile at
#                                                 /var/lib/tsbox/profiles/deno-next (TSBOX_PROFILES)
#   PACKAGES=ca-certificates,tzdata …             # additional Debian packages (debootstrap --include)
#
# tsbox itself copies its (static) binary to <state>/gvisor/init when a box starts and mounts it
# read-only; it does not have to be in the rootfs.
set -euo pipefail

PROFILE="${PROFILE:-default}"
if [ "$PROFILE" = default ]; then
  OUT="${OUT:-/var/lib/tsbox/rootfs}"
else
  echo "$PROFILE" | grep -Eq '^[a-z0-9][a-z0-9_.-]{0,31}$' || { echo "invalid profile name $PROFILE" >&2; exit 1; }
  OUT="${OUT:-${TSBOX_PROFILES:-/var/lib/tsbox/profiles}/$PROFILE}"
fi
PACKAGES="${PACKAGES:-}"
SUITE="${SUITE:-bookworm}"
MIRROR="${MIRROR:-http://deb.debian.org/debian}"
DENO="${DENO:-}"
RUNTIMES="${RUNTIMES:-$(cd "$(dirname "$0")/.." && pwd)/out/runtimes}"

[ "$(id -u)" -eq 0 ] || { echo "please run as root" >&2; exit 1; }
command -v debootstrap >/dev/null || { echo "debootstrap missing: apt-get install debootstrap" >&2; exit 1; }
if [ -n "$DENO" ]; then
  [ -x "$DENO" ] || { echo "Deno not found at $DENO" >&2; exit 1; }
  head -c 4 "$DENO" | grep -q ELF || { echo "$DENO is not a binary (npm wrapper?)" >&2; exit 1; }
fi
if [ "$RUNTIMES" != none ]; then
  [ -f "$RUNTIMES/SHA256SUMS" ] || { echo "no built runtimes in $RUNTIMES (make runtimes, or RUNTIMES=none DENO=...)" >&2; exit 1; }
  (cd "$RUNTIMES" && sha256sum -c --quiet SHA256SUMS) || { echo "$RUNTIMES: checksum mismatch" >&2; exit 1; }
elif [ -z "$DENO" ]; then
  echo "neither runtimes nor Deno: set RUNTIMES or DENO" >&2; exit 1
fi

if [ ! -x "$OUT/bin/sh" ]; then
  echo "== debootstrap $SUITE (minbase) to $OUT"
  mkdir -p "$(dirname "$OUT")"
  debootstrap --variant=minbase ${PACKAGES:+--include="$PACKAGES"} "$SUITE" "$OUT" "$MIRROR"
fi
rm -rf "$OUT/opt/tsbox/rt" "$OUT/opt/tsbox/typescript"
rm -f "$OUT/etc/tsbox/runtime.json"
if [ "$RUNTIMES" != none ]; then
  echo "== runtimes from $RUNTIMES"
  for r in v8 quickjs; do
    [ -d "$RUNTIMES/$r" ] || continue
    install -d -m 0755 "$OUT/opt/tsbox/rt/$r"
    find "$RUNTIMES/$r" -maxdepth 1 -type f -name 'tsbox-js*' -exec install -m 0755 {} "$OUT/opt/tsbox/rt/$r/" \;
  done
  # the type check of v8/quickjs boxes (tsbox refuses to build them without it)
  [ -x "$RUNTIMES/typescript/tsc" ] || { echo "$RUNTIMES has no typescript/tsc (runtimes/build.sh typescript)" >&2; exit 1; }
  install -d -m 0755 "$OUT/opt/tsbox/typescript"
  install -m 0755 "$RUNTIMES/typescript/tsc" "$OUT/opt/tsbox/typescript/tsc"
  find "$RUNTIMES/typescript" -maxdepth 1 -type f ! -name tsc -exec install -m 0644 {} "$OUT/opt/tsbox/typescript/" \;
  # runtime list: the runtimes built, deno only if installed
  python3 - "$RUNTIMES/runtime.json" "$OUT" "${DENO:+deno}" > "$OUT/runtime.json.tmp" <<'PYEOF'
import json, os, sys
spec, out, deno = json.load(open(sys.argv[1])), sys.argv[2], sys.argv[3] == "deno"
keep = [r for r in spec["runtimes"] if (r.get("builtin") == "deno" and deno) or
        (r.get("argv") and os.path.exists(out + r["argv"][0]))]
names = [r["name"] for r in keep]
if spec.get("default") not in names:
    spec["default"] = names[0]
spec["runtimes"] = keep
print(json.dumps(spec, indent=2))
PYEOF
  install -D -m 0644 "$OUT/runtime.json.tmp" "$OUT/etc/tsbox/runtime.json"
  rm -f "$OUT/runtime.json.tmp"
  echo "== runtime list: $(python3 -c 'import json,sys; f=json.load(open(sys.argv[1])); print(", ".join(r["name"] for r in f["runtimes"]), "(default", f["default"] + ")")' "$OUT/etc/tsbox/runtime.json")"
fi
if [ -n "$DENO" ]; then
  echo "== Deno $("$DENO" --version | head -1)"
  install -m 0755 "$DENO" "$OUT/usr/local/bin/deno"
else
  rm -f "$OUT/usr/local/bin/deno"
fi
# Empty mount targets of boxes and build sandboxes (gvisor.MountPoints). runsc as root would create missing
# ones in the rootfs; rootless runsc (tsboxd as the user tsbox) cannot.
for m in artifacts .tsbox denodir work core src sdk; do mkdir -p "$OUT/$m" && chmod 0755 "$OUT/$m"; done
chmod 0755 "$OUT"
# tsboxd runs as the user tsbox and builds Firecracker images from the rootfs (mkfs.ext4 -d reads every
# file): remove the few files only root may read (shadow, gshadow, lock files, ldconfig cache; nothing in a
# box needs them) and open directories such as /root for reading.
find "$OUT" -xdev -type f ! -perm -o=r -delete
find "$OUT" -xdev -type d ! -perm -o=rx -exec chmod o+rx {} +
if [ "$PROFILE" = default ]; then
  echo "== done: $OUT ($(du -sh "$OUT" | cut -f1)). Usage: TSBOX_ROOTFS=$OUT or the default path /var/lib/tsbox/rootfs"
else
  echo "== done: profile $PROFILE in $OUT ($(du -sh "$OUT" | cut -f1)). Usage: tsbox run --profile $PROFILE …"
fi
