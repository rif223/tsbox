package firecracker

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// The image must be clean: the guest kernel answers readdir of a directory with a bad entry (e.g. a name
// with "/") with EIO, which broke esbuild in the build VM.
func TestBuildImage(t *testing.T) {
	for _, console := range []bool{false, true} {
		testBuildImage(t, console)
	}
}

func testBuildImage(t *testing.T, console bool) {
	for _, tool := range []string{"mkfs.ext4", "debugfs", "e2fsck"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip(tool, "not installed")
		}
	}
	dir := t.TempDir()
	root := filepath.Join(dir, "rootfs")
	for _, d := range []string{"dev", "etc", "tmp"} {
		if err := os.MkdirAll(filepath.Join(root, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if console { // a rootfs from debootstrap has the node already (only root can create it, a file will do)
		if err := os.WriteFile(filepath.Join(root, "dev/console"), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	initBin := filepath.Join(dir, "tsbox")
	if err := os.WriteFile(initBin, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	img := filepath.Join(dir, "img.ext4")
	if err := buildImage(context.Background(), root, initBin, img); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command("debugfs", "-R", "ls -l /dev", img).CombinedOutput()
	if err != nil || !strings.Contains(string(out), "console") {
		t.Fatalf("no /dev/console: %v %s", err, out)
	}
	out, _ = exec.Command("debugfs", "-R", "ls /", img).CombinedOutput()
	if strings.Contains(string(out), "/dev/console") {
		t.Fatalf("entry with a slash in the root directory: %s", out)
	}
}
