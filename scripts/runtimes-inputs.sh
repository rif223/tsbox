#!/usr/bin/env bash
# Prints the SHA-256 of everything the built-in runtimes are built from: the files of runtimes/ in git, without
# runtimes/prebuilt.env (which pins the result).
set -euo pipefail
cd "$(dirname "$0")/.."
git ls-files -z runtimes | grep -zv '^runtimes/prebuilt.env$' | sort -z | xargs -0 sha256sum | sha256sum | cut -d' ' -f1
