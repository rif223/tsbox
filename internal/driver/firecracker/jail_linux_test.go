//go:build linux

package firecracker

import (
	"os"
	"path/filepath"
	"sync"
	"testing"
)

// TestJailKernelConcurrent: builds and boxes prepare their jail at the same time. With one shared temporary
// file, the second rename failed ("rename ….vmlinux.tmp …: no such file or directory").
func TestJailKernelConcurrent(t *testing.T) {
	dir := t.TempDir()
	kernel := filepath.Join(dir, "vmlinux")
	if err := os.WriteFile(kernel, make([]byte, 4<<20), 0o600); err != nil {
		t.Fatal(err)
	}
	d := &Driver{cfg: Config{Kernel: kernel, StateDir: filepath.Join(dir, "state")}}
	var wg sync.WaitGroup
	errs := make(chan error, 16)
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := d.jailKernel(); err != nil {
				errs <- err
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}
	p, err := d.jailKernel()
	if err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	if st.Mode().Perm() != 0o644 || st.Size() != 4<<20 {
		t.Fatalf("kernel copy: mode %v, size %d", st.Mode().Perm(), st.Size())
	}
	left, _ := filepath.Glob(filepath.Join(filepath.Dir(p), "*.tmp"))
	if len(left) > 0 {
		t.Fatalf("temporary files left: %v", left)
	}
}
