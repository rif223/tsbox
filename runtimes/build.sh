#!/usr/bin/env bash
# Builds the built-in JavaScript runtimes of tsbox (Linux x86_64, as a normal user; needs git, curl, gcc, python3,
# binutils, pkg-config, the glib headers (libglib2.0-dev), about 40 GB and 1-2 hours for the first V8 build):
#
#   runtimes/build.sh [v8|quickjs|typescript|all]   (default: all; make runtimes)
#
#   OUT   result, default <repo>/out/runtimes: v8/tsbox-js, quickjs/tsbox-js + tsbox-js.cwasm, typescript/ (tsc,
#         its lib files and <runtime>.d.ts for the type check), runtime.json, SHA256SUMS, build-info.txt. scripts/build-rootfs.sh installs it to /opt/tsbox/rt in the box image.
#   WORK  toolchains, sources and caches, default ${XDG_CACHE_HOME:-~/.cache}/tsbox-runtimes
#
# Every input is pinned in versions.env (tag plus commit, or download plus SHA-256); Cargo.lock pins the crates.
# The V8 runtime is built from source with the V8 sandbox and --jitless compiled in; QuickJS-ng is compiled to
# wasm32-wasip1 and precompiled with Cranelift on the build machine, the box only gets wasmtime's runtime.
set -euo pipefail
HERE="$(cd "$(dirname "$0")" && pwd)"
REPO="$(dirname "$HERE")"
WHAT=${1:-all}
OUT=${OUT:-$REPO/out/runtimes}
WORK=${WORK:-${XDG_CACHE_HOME:-$HOME/.cache}/tsbox-runtimes}
# shellcheck source=versions.env
source "$HERE/versions.env"
mkdir -p "$WORK/dl" "$OUT"
log() { echo "== $*" >&2; }

fetch() { # fetch <url> <sha256> <file>
  if [ ! -f "$3" ] || ! echo "$2  $3" | sha256sum -c --quiet - 2>/dev/null; then
    curl -sSfL --retry 3 -o "$3.part" "$1"
    echo "$2  $3.part" | sha256sum -c --quiet - || { echo "checksum mismatch: $1" >&2; exit 1; }
    mv "$3.part" "$3"
  fi
}

checkout() { # checkout <url> <tag> <commit> <dir> [--recurse-submodules]
  if [ ! -f "$4/.tsbox-checkout-$3" ]; then
    rm -rf "$4"
    git -c advice.detachedHead=false clone -q --depth 1 --branch "$2" ${5:+--recurse-submodules --shallow-submodules -j 8} "$1" "$4"
    touch "$4/.tsbox-checkout-$3"
  fi
  [ "$(git -C "$4" rev-parse HEAD)" = "$3" ] || { echo "$1 $2 is not commit $3" >&2; exit 1; }
}

rust() { # pinned toolchain in $WORK/rust (no change to ~/.cargo or ~/.rustup)
  export RUSTUP_HOME=$WORK/rust/rustup CARGO_HOME=$WORK/rust/cargo
  export PATH=$CARGO_HOME/bin:$PATH
  if [ ! -x "$CARGO_HOME/bin/rustup" ]; then
    fetch https://static.rust-lang.org/rustup/archive/1.29.0/x86_64-unknown-linux-gnu/rustup-init "$RUSTUP_INIT_SHA256" "$WORK/dl/rustup-init"
    chmod +x "$WORK/dl/rustup-init"
    "$WORK/dl/rustup-init" -y -q --no-modify-path --profile minimal --default-toolchain "$RUST_VERSION"
  fi
  rustup toolchain install --profile minimal "$RUST_VERSION" >/dev/null 2>&1
  rustup default "$RUST_VERSION" >/dev/null
  rustup target add wasm32-wasip1 >/dev/null 2>&1
}

glibc_check() { # the box image is Debian 12 (glibc 2.36)
  if objdump -T "$1" 2>/dev/null | grep -qE 'GLIBC_2\.(3[7-9]|[4-9][0-9])'; then echo "$1 needs glibc > 2.36" >&2; exit 1; fi
}

build_v8() {
  log "v8: rusty_v8 $RUSTY_V8_TAG from source with the V8 sandbox (first build: 1-2 h)"
  rust
  local src=$WORK/rusty_v8 snap=$WORK/v8-snapshot.bin
  checkout https://github.com/denoland/rusty_v8.git "$RUSTY_V8_TAG" "$RUSTY_V8_COMMIT" "$src" submodules
  mkdir -p "$WORK/bin" && ln -sf "$(command -v python3)" "$WORK/bin/python"
  export PATH=$WORK/bin:$PATH CARGO_TARGET_DIR=$WORK/v8-target V8_FROM_SOURCE=1 NINJA_JOBS=${NINJA_JOBS:-8}
  # bindgen needs a libclang that understands V8's bundled libc++: the one rusty_v8's build fetches itself
  export LIBCLANG_PATH=$src/third_party/llvm-libclang/lib TSBOX_JITLESS=1
  # the build directories do not end up in the binary (panic locations); with the startup snapshot made with
  # fixed seeds (main.rs) the same sources in the same paths give the same bytes
  local remap="[\"--remap-path-prefix=$WORK=/work\",\"--remap-path-prefix=$CARGO_HOME=/cargo\",\"--remap-path-prefix=$HERE=/src\"]"
  local args=(--release --locked --no-default-features --features sandbox --config "patch.crates-io.v8.path=\"$src\"" --config "build.rustflags=$remap")
  # 1. without snapshot, 2. make the startup snapshot (same flags as at run time), 3. with the snapshot embedded
  (cd "$HERE/v8" && unset TSBOX_SNAPSHOT && nice -n 10 cargo build -q "${args[@]}")
  "$CARGO_TARGET_DIR/release/tsbox-js" --make-snapshot "$snap.new" && mv "$snap.new" "$snap"
  (cd "$HERE/v8" && TSBOX_SNAPSHOT=$snap nice -n 10 cargo build -q "${args[@]}")
  local bin=$CARGO_TARGET_DIR/release/tsbox-js
  glibc_check "$bin"
  "$bin" --info | grep -q "snapshot=$(stat -c %s "$snap") bytes" || { echo "v8: snapshot not embedded" >&2; exit 1; }
  "$bin" --info | grep -q "sandbox=true jitless=true" || { echo "v8: not a sandbox/jitless build" >&2; exit 1; }
  install -D -m 0755 "$bin" "$OUT/v8/tsbox-js"
  echo "v8: $("$bin" --info | head -1); rustc $RUST_VERSION" > "$OUT/v8/build-info.txt"
}

build_quickjs() {
  log "quickjs: QuickJS-ng $QJS_TAG for wasm32-wasip1, wasmtime $WASMTIME_VERSION"
  rust
  local qjs=$WORK/quickjs b=$WORK/quickjs-build sdk=$WORK/wasi-sdk-$WASI_SDK_VERSION src=$HERE/quickjs/src
  checkout https://github.com/quickjs-ng/quickjs.git "$QJS_TAG" "$QJS_COMMIT" "$qjs"
  if [ ! -x "$sdk/bin/clang" ]; then
    fetch "https://github.com/WebAssembly/wasi-sdk/releases/download/wasi-sdk-${WASI_SDK_VERSION%%.*}/wasi-sdk-$WASI_SDK_VERSION-x86_64-linux.tar.gz" \
      "$WASI_SDK_SHA256" "$WORK/dl/wasi-sdk.tgz"
    rm -rf "$sdk.tmp" && mkdir -p "$sdk.tmp" && tar xzf "$WORK/dl/wasi-sdk.tgz" -C "$sdk.tmp" --strip-components=1 && mv "$sdk.tmp" "$sdk"
  fi
  mkdir -p "$b/obj"
  local cflags=(-O2 -g0 -D_GNU_SOURCE -fwrapv -fno-strict-aliasing -funsigned-char -I"$qjs" -Wno-implicit-fallthrough)
  # 1. host qjsc compiles the JavaScript part of the runtime to bytecode
  (cd "$qjs" && ${CC:-gcc} "${cflags[@]}" -o "$b/qjsc" qjsc.c quickjs-libc.c quickjs.c libregexp.c libunicode.c dtoa.c -lm -lpthread)
  { echo '(function (native, config) {'; echo '"use strict";'
    for p in rt-core.js rt-streams.js rt-web.js rt-end.js; do echo "// ---- $p"; cat "$src/$p"; done; echo '})'; } > "$b/runtime.js"
  (cd "$b" && ./qjsc -C -s -N qjsc_runtime -o runtime_js.c runtime.js)
  # 2. patched copy of quickjs.c: Math.random state and the Map hash seed from WASI random_get, not the clock
  { printf '#include <stdint.h>\nextern uint64_t tsbox_seed64(void);\n#line 1 "quickjs.c"\n'
    sed -e 's/ctx->random_state = js__gettimeofday_us();/ctx->random_state = tsbox_seed64();/' "$qjs/quickjs.c"
    printf '\nvoid JS_TsboxReseed(JSContext *ctx, uint64_t s) { ctx->random_state = s ? s : 1; }\n'; } > "$b/quickjs-tsbox.c"
  grep -q 'ctx->random_state = tsbox_seed64();' "$b/quickjs-tsbox.c" || { echo "quickjs: seed patch did not apply" >&2; exit 1; }
  # 3. guest module
  local stack=$((8 << 20)) objs=()
  local wcc=("$sdk/bin/clang" --target=wasm32-wasip1 --sysroot="$sdk/share/wasi-sysroot")
  for f in "$b/quickjs-tsbox.c" "$qjs/libregexp.c" "$qjs/libunicode.c" "$qjs/dtoa.c" "$b/runtime_js.c" "$src/sha.c" "$src/tsbox-js.c"; do
    local o
    o=$b/obj/$(basename "$f" .c).o
    "${wcc[@]}" "${cflags[@]}" -I"$src" -DTSBOX_WASM_STACK=$stack -D_WASI_EMULATED_SIGNAL -D_WASI_EMULATED_PROCESS_CLOCKS \
      -DTSBOX_JS_VERSION="\"$QJS_TAG+tsbox\"" -c -o "$o" "$f"
    objs+=("$o")
  done
  "${wcc[@]}" -o "$b/tsbox-js.wasm" "${objs[@]}" -Wl,-z,stack-size=$stack -Wl,--strip-debug \
    -lwasi-emulated-signal -lwasi-emulated-process-clocks -lm
  # 4. AOT (Cranelift, build machine only) and the launcher (wasmtime runtime only, static)
  export CARGO_TARGET_DIR=$WORK/quickjs-target
  (cd "$HERE/quickjs/aot" && nice -n 10 cargo build -q --release --locked)
  "$CARGO_TARGET_DIR/release/tsbox-js-aot" "$b/tsbox-js.wasm" "$b/tsbox-js.cwasm"
  (cd "$HERE/quickjs/launcher" && TSBOX_WASMTIME_VERSION=$WASMTIME_VERSION \
    RUSTFLAGS="-C target-feature=+crt-static -C relocation-model=static" \
    nice -n 10 cargo build -q --release --locked --target x86_64-unknown-linux-gnu)
  install -D -m 0755 "$CARGO_TARGET_DIR/x86_64-unknown-linux-gnu/release/tsbox-js" "$OUT/quickjs/tsbox-js"
  install -m 0644 "$b/tsbox-js.cwasm" "$OUT/quickjs/tsbox-js.cwasm"
  echo "quickjs: QuickJS-ng $QJS_TAG ($QJS_COMMIT), wasi-sdk $WASI_SDK_VERSION, wasmtime $WASMTIME_VERSION, rustc $RUST_VERSION" \
    > "$OUT/quickjs/build-info.txt"
}

build_typescript() {
  log "typescript: tsc $TS_VERSION and the declarations of the runtimes' globals (runtimes/types)"
  local tgz=$WORK/dl/typescript-linux-x64-$TS_VERSION.tgz dir=$WORK/typescript-$TS_VERSION
  fetch "https://registry.npmjs.org/@typescript/typescript-linux-x64/-/typescript-linux-x64-$TS_VERSION.tgz" "$TS_LINUX_X64_SHA256" "$tgz"
  rm -rf "$dir" && mkdir -p "$dir" && tar -xzf "$tgz" -C "$dir" --no-same-owner
  "$dir/package/lib/tsc" --version | grep -qx "Version $TS_VERSION" || { echo "typescript: not tsc $TS_VERSION" >&2; exit 1; }
  grep -q "\"version\": \"$TS_VERSION\"" "$HERE/runtime.json" || { echo "runtime.json: typescript version is not $TS_VERSION" >&2; exit 1; }
  rm -rf "$OUT/typescript" && install -d "$OUT/typescript"
  install -m 0755 "$dir/package/lib/tsc" "$OUT/typescript/tsc"
  install -m 0644 "$dir/package/lib/"*.d.ts "$dir/package/LICENSE" "$dir/package/NOTICE.txt" "$OUT/typescript/"
  for r in v8 quickjs; do
    python3 "$HERE/types/gen.py" "$dir/package/lib" "$HERE/types/$r-globals.txt" > "$OUT/typescript/$r.d.ts"
  done
  echo "typescript: tsc $TS_VERSION (@typescript/typescript-linux-x64, sha256 $TS_LINUX_X64_SHA256)" > "$OUT/typescript/build-info.txt"
}

case $WHAT in
  v8) build_v8 ;;
  quickjs) build_quickjs ;;
  typescript) build_typescript ;;
  all) build_v8; build_quickjs; build_typescript ;;
  *) echo "usage: $0 [v8|quickjs|typescript|all]" >&2; exit 2 ;;
esac
install -m 0644 "$HERE/runtime.json" "$OUT/runtime.json"
sums=$(cd "$OUT" && find . -type f ! -name SHA256SUMS ! -name build-info.txt ! -path '*/build-info.txt' | sort | xargs sha256sum)
echo "$sums" > "$OUT/SHA256SUMS"
cat "$OUT"/*/build-info.txt > "$OUT/build-info.txt" 2>/dev/null || true
log "done: $OUT"
cat "$OUT/SHA256SUMS"
