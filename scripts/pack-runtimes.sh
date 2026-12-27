#!/usr/bin/env bash
# Packs built runtimes (runtimes/build.sh) into a reproducible archive for the release runtimes-<n>:
#   scripts/pack-runtimes.sh [<runtimes dir> [<archive>]]     (default out/runtimes, out/<RUNTIMES_ARCHIVE>)
# The archive also holds inputs.sha256, the hash of runtimes/ it was built from (scripts/fetch-runtimes.sh).
set -euo pipefail
REPO="$(cd "$(dirname "$0")/.." && pwd)"
# shellcheck source=../runtimes/prebuilt.env
source "$REPO/runtimes/prebuilt.env"
DIR=${1:-$REPO/out/runtimes}
ARCHIVE=${2:-$REPO/out/$RUNTIMES_ARCHIVE}
(cd "$DIR" && sha256sum -c --quiet SHA256SUMS) || { echo "$DIR: checksum mismatch" >&2; exit 1; }
bash "$REPO/scripts/runtimes-inputs.sh" > "$DIR/inputs.sha256"
name=$(basename "$ARCHIVE" .tar.gz)
tar -C "$DIR" --sort=name --mtime=@0 --owner=0 --group=0 --numeric-owner --transform "s|^\\.|$name|" -cf - . | gzip -n -9 > "$ARCHIVE"
sha256sum "$ARCHIVE"
