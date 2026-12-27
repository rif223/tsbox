package main

import (
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// An existing image is rebuilt only with --force and --runtimes or --deno, not by --force alone (which replaces
// the systemd unit) or by --runtimes alone.
func TestSetupRebuildsImage(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("images exist only on Linux")
	}
	root := t.TempDir()
	deno := filepath.Join(root, "usr/local/bin/deno")
	if err := os.MkdirAll(filepath.Dir(deno), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(deno, nil, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TSBOX_ROOTFS", root)
	t.Setenv("TSBOX_RUNTIMES", "")
	for _, k := range []string{"OUT", "DENO", "RUNTIMES"} { // setup sets them for the script
		t.Setenv(k, "")
	}
	for _, c := range []struct {
		args    []string
		rebuild bool
	}{
		{nil, false},
		{[]string{"--force"}, false},
		{[]string{"--runtimes", "/rt"}, false},
		{[]string{"--force", "--runtimes", "/rt"}, true},
	} {
		out := captureStdout(t, func() {
			if code := setupCmd(append([]string{"--dry-run", "--no-systemd"}, c.args...)); code != 0 {
				t.Errorf("setup %v: exit code %d", c.args, code)
			}
		})
		if got := strings.Contains(out, "build the rootfs"); got != c.rebuild {
			t.Errorf("setup %v: rebuild %v, want %v\n%s", c.args, got, c.rebuild, out)
		}
		if got := strings.Contains(out, "deno is removed"); got != c.rebuild {
			t.Errorf("setup %v: note about deno %v, want %v\n%s", c.args, got, c.rebuild, out)
		}
	}
}

func captureStdout(t *testing.T, f func()) string {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	old := os.Stdout
	os.Stdout = w
	done := make(chan string)
	go func() { b, _ := io.ReadAll(r); done <- string(b) }()
	func() { defer func() { os.Stdout = old; w.Close() }(); f() }()
	return <-done
}
