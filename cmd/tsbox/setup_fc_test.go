package main

import (
	"regexp"
	"strings"
	"testing"
)

// TestKernelFormat: x86_64 boots an ELF vmlinux, aarch64 the arm64 Image (the CI kernels of Firecracker for
// aarch64 are Images, which an ELF check wrongly refused).
func TestKernelFormat(t *testing.T) {
	elf := append([]byte("\x7fELF"), make([]byte, 60)...)
	arm := make([]byte, 64)
	copy(arm, "MZ")
	copy(arm[56:], "ARM\x64")
	for _, c := range []struct {
		img  []byte
		arch string
		want bool
	}{
		{elf, "x86_64", true}, {arm, "x86_64", false},
		{arm, "aarch64", true}, {elf, "aarch64", false}, {arm[:40], "aarch64", false},
	} {
		if got := kernelFormatOK(c.img, c.arch); got != c.want {
			t.Errorf("kernelFormatOK(%q…, %s) = %v", c.img[:4], c.arch, got)
		}
	}
}

// TestFirecrackerPins: the pinned downloads are complete and well-formed for every architecture.
func TestFirecrackerPins(t *testing.T) {
	hexSHA := regexp.MustCompile(`^[0-9a-f]{64}$`)
	if !regexp.MustCompile(`^v\d+\.\d+\.\d+$`).MatchString(fcPinnedVersion) {
		t.Fatalf("fcPinnedVersion %q", fcPinnedVersion)
	}
	for _, arch := range []string{"x86_64", "aarch64"} {
		if !hexSHA.MatchString(fcPinnedArchive[arch]) {
			t.Errorf("%s: archive hash %q", arch, fcPinnedArchive[arch])
		}
		k := fcPinnedKernel[arch]
		if !hexSHA.MatchString(k.sha256) || !strings.HasPrefix(k.url, "https://") || !strings.Contains(k.url, "vmlinux-") ||
			!strings.Contains(k.url, arch) {
			t.Errorf("%s: kernel %+v", arch, k)
		}
	}
	if sha256Hex([]byte("abc")) != "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad" {
		t.Fatal("sha256Hex")
	}
}
