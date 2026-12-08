package main

import (
	"regexp"
	"strings"
	"testing"
)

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
