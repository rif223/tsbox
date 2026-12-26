#!/usr/bin/env bash
# Downloads the prebuilt runtimes of runtimes/prebuilt.env to out/runtimes (or $1) and checks them: the archive's
# SHA-256, the SHA256SUMS inside, and that they were built from the runtimes/ of this checkout.
set -euo pipefail
REPO="$(cd "$(dirname "$0")/.." && pwd)"
# shellcheck source=../runtimes/prebuilt.env
source "$REPO/runtimes/prebuilt.env"
OUT=${1:-$REPO/out/runtimes}
URL=${RUNTIMES_URL:-https://github.com/rif223/tsbox/releases/download/runtimes-$RUNTIMES_RELEASE/$RUNTIMES_ARCHIVE}
[ -n "$RUNTIMES_SHA256" ] || { echo "runtimes/prebuilt.env pins no archive yet: publish one (.github/workflows/runtimes.yml) and set RUNTIMES_SHA256" >&2; exit 1; }
tmp=$(mktemp -d); trap 'rm -rf "$tmp"' EXIT
curl -fsSL --retry 3 -o "$tmp/a.tar.gz" "$URL"
echo "$RUNTIMES_SHA256  $tmp/a.tar.gz" | sha256sum -c --quiet - || { echo "$URL: checksum mismatch" >&2; exit 1; }
mkdir -p "$tmp/x" && tar -xzf "$tmp/a.tar.gz" -C "$tmp/x" --no-same-owner
dir=$(find "$tmp/x" -mindepth 1 -maxdepth 1 -type d)
(cd "$dir" && sha256sum -c --quiet SHA256SUMS) || { echo "$URL: SHA256SUMS mismatch" >&2; exit 1; }
want=$(bash "$REPO/scripts/runtimes-inputs.sh")
[ "$(cat "$dir/inputs.sha256")" = "$want" ] || {
  echo "runtimes-$RUNTIMES_RELEASE was built from other runtimes/ sources than this checkout: build and publish a new release (runtimes.yml), then update runtimes/prebuilt.env" >&2; exit 1; }
rm -rf "$OUT" && mkdir -p "$(dirname "$OUT")" && mv "$dir" "$OUT"
echo "runtimes-$RUNTIMES_RELEASE in $OUT"
