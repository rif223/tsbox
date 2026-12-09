//go:build linux

package firecracker

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"strings"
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
			if _, err := d.cachedCopy(kernel, "kernels", ".vmlinux", 0o644); err != nil {
				errs <- err
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}
	p, err := d.cachedCopy(kernel, "kernels", ".vmlinux", 0o644)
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

func TestSubIDs(t *testing.T) {
	in := "other:100000:65536\ntsbox:63000:1000\n993:5000:10\ntsbox:992:1\nbroken\ntsbox:x:1\n"
	got := parseSubIDs(bufio.NewScanner(strings.NewReader(in)), "tsbox", "993")
	want := []idRange{{63000, 1000}, {5000, 10}, {992, 1}}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("parseSubIDs = %v, want %v", got, want)
	}
}

// The mappings: UID/GID 0 are the daemon's (for __fcjail's setup only), 1 the VM's; GID 2 is the KVM group.
func TestUserNSMaps(t *testing.T) {
	ns := &userNS{own: 993, ownGID: 985, uid: 63000, gid: 63000, slots: 1000, kvmGID: 992}
	if got := strings.Join(ns.uidMap(4242, 7), " "); got != "4242 0 993 1 1 63007 1" {
		t.Errorf("uidMap = %s", got)
	}
	if got := strings.Join(ns.gidMap(4242, 7), " "); got != "4242 0 985 1 1 63007 1 2 992 1" {
		t.Errorf("gidMap = %s", got)
	}
	ns.kvmGID = -1
	if got := strings.Join(ns.gidMap(4242, 7), " "); got != "4242 0 985 1 1 63007 1" {
		t.Errorf("gidMap without KVM group = %s", got)
	}
}
