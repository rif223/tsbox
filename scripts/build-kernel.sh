#!/bin/bash
# Builds the Firecracker guest kernel of tsbox reproducibly, natively on x86_64 or aarch64:
#   - Linux source pinned by SHA-256 (from kernel.org's signed sha256sums.asc)
#   - configuration: Firecracker's CI config of the pinned release for the architecture, pinned by SHA-256;
#     tsbox checks the options it needs (see fcKernelOptions in cmd/tsbox/setup_fc.go)
#   - fixed build path, timestamp, user and host, so the same compiler gives the same kernel
#     (the configs have no modules, no debug info and no struct randomization)
#   - output: x86_64 the ELF vmlinux, aarch64 the arm64 Image (what Firecracker boots on each)
#   OUT=dist-kernel bash scripts/build-kernel.sh
# The kernel workflow (.github/workflows/kernel.yml) runs it twice per architecture and compares the results.
set -euo pipefail

LINUX=6.1.155
LINUX_SHA256=c29387aeee085fbcbd91236224b9df805063bac43615e75cea2c6b29604a5c73
FC_TAG=v1.18.0
# Options tsbox needs built in (cmd/tsbox/setup_fc.go, fcKernelOptions).
NEED="CONFIG_VIRTIO_VSOCKETS CONFIG_VIRTIO_BLK CONFIG_EXT4_FS CONFIG_CGROUPS CONFIG_MEMCG CONFIG_CGROUP_PIDS
CONFIG_DEVTMPFS CONFIG_TMPFS CONFIG_SERIAL_8250_CONSOLE"

ARCH_FC="$(uname -m)"
case "$ARCH_FC" in
x86_64)
  FC_CONFIG=microvm-kernel-ci-x86_64-6.1.config
  FC_CONFIG_SHA256=153ca1b40f3312bfb40b7587b471ea548a915f98f480f0d0892a1537957a2147
  TARGET=vmlinux
  RESULT=vmlinux
  ;;
aarch64)
  FC_CONFIG=microvm-kernel-ci-aarch64-6.1.config
  FC_CONFIG_SHA256=5c73202d00b5591ad987d9f808208a318e317fd32dbc17de613c5a93fabe2939
  TARGET=Image
  RESULT=arch/arm64/boot/Image
  ;;
*)
  echo "build-kernel.sh: $ARCH_FC is not supported (x86_64, aarch64)" >&2
  exit 1
  ;;
esac

OUT="$(mkdir -p "${OUT:-dist-kernel}" && cd "${OUT:-dist-kernel}" && pwd)"
SRC=/tmp/tsbox-kernel # fixed path: it ends up in the build
rm -rf "$SRC" && mkdir -p "$SRC"

echo "== Linux $LINUX ($ARCH_FC)"
curl -fsSL -o "$SRC/linux.tar.xz" "https://cdn.kernel.org/pub/linux/kernel/v6.x/linux-$LINUX.tar.xz"
echo "$LINUX_SHA256  $SRC/linux.tar.xz" | sha256sum -c -
echo "== config $FC_CONFIG of firecracker $FC_TAG"
curl -fsSL -o "$SRC/fc.config" \
  "https://raw.githubusercontent.com/firecracker-microvm/firecracker/$FC_TAG/resources/guest_configs/$FC_CONFIG"
echo "$FC_CONFIG_SHA256  $SRC/fc.config" | sha256sum -c -

tar -C "$SRC" -xf "$SRC/linux.tar.xz"
cd "$SRC/linux-$LINUX" || exit 1
cp "$SRC/fc.config" .config
make -s olddefconfig
for opt in $NEED; do
  grep -qx "$opt=y" .config || { echo "build-kernel.sh: $opt is not built in" >&2; exit 1; }
done

export KBUILD_BUILD_TIMESTAMP="2026-01-01 00:00:00 UTC" KBUILD_BUILD_USER=tsbox KBUILD_BUILD_HOST=tsbox \
  KBUILD_BUILD_VERSION=1 SOURCE_DATE_EPOCH=1767225600 LC_ALL=C TZ=UTC
echo "== make $TARGET ($(gcc --version | head -n 1))"
make -s -j"$(nproc)" "$TARGET"

name="vmlinux-$LINUX-$ARCH_FC"
cp "$RESULT" "$OUT/$name"
cp .config "$OUT/$name.config"
gcc --version | head -n 1 > "$OUT/$name.toolchain"
(cd "$OUT" && sha256sum "$name" "$name.config" > "$name.sha256")
cat "$OUT/$name.sha256"
