package initbox

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"

	"golang.org/x/sys/unix"
)

// FCJailMain is "tsbox __fcjail <oom_score_adj> <chroot> <kvm-group:0|1> -- /firecracker …", the jail of a
// Firecracker VMM when tsbox runs without root (Firecracker's jailer needs root). The daemon starts it in new
// user, mount, PID, IPC, UTS and network namespaces (firecracker driver, userns_linux.go).
//
// Stage 1 starts with no ID mapped yet, so the kernel cleared its capabilities at exec. It sets
// oom_score_adj, waits on fd 3 until the daemon has written the mappings with newuidmap/newgidmap (UID 0 =
// the daemon, 1 = the VM; GID 0 = the daemon, 1 = the VM, 2 = the group of /dev/kvm) and executes itself
// again: now UID 0 of the namespace with its capabilities there (stage 2, "mapped"). Stage 2 makes the
// mounts private, binds
// /dev/kvm and /dev/urandom into the chroot, hands the chroot to the VM's group, pivot_roots into it, drops
// to UID/GID 1 with /dev/kvm's group as its only supplementary group (losing every capability) and sets
// no_new_privs before it executes the firecracker copy in the chroot. A VMM escape ends up as a UID of its
// own without capabilities, in a directory with nothing but its kernel, image and sockets.
func FCJailMain(args []string) int {
	mapped := len(args) > 0 && args[0] == "mapped"
	if mapped {
		args = args[1:]
	}
	if len(args) < 5 || args[3] != "--" || (args[2] != "0" && args[2] != "1") {
		fmt.Fprintln(os.Stderr, "usage: tsbox __fcjail <oom_score_adj> <chroot> <kvm-group:0|1> -- cmd...")
		return 2
	}
	fail := func(what string, err error) int {
		fmt.Fprintf(os.Stderr, "tsbox __fcjail: %s: %v\n", what, err)
		return 1
	}
	adj, root, kvm, cmd := args[0], args[1], args[2] == "1", args[4:]
	if !mapped {
		if adj != "0" {
			if err := os.WriteFile("/proc/self/oom_score_adj", []byte(adj), 0); err != nil {
				return fail("oom_score_adj", err)
			}
		}
		sync := os.NewFile(3, "sync")
		b := make([]byte, 1)
		if n, _ := sync.Read(b); n != 1 {
			return fail("sync", errors.New("the daemon did not map the IDs"))
		}
		sync.Close()
		err := syscall.Exec("/proc/self/exe", append([]string{"tsbox", "__fcjail", "mapped"}, args...), []string{})
		return fail("exec", err)
	}
	if os.Geteuid() != 0 {
		return fail("user namespace", fmt.Errorf("UID %d instead of 0 after the mapping", os.Geteuid()))
	}
	if err := unix.Mount("", "/", "", unix.MS_REC|unix.MS_PRIVATE, ""); err != nil {
		return fail("mount private", err)
	}
	if err := unix.Mount(root, root, "", unix.MS_BIND|unix.MS_REC, ""); err != nil {
		return fail("bind "+root, err)
	}
	for _, dev := range []string{"kvm", "urandom"} {
		if err := unix.Mount("/dev/"+dev, filepath.Join(root, "dev", dev), "", unix.MS_BIND, ""); err != nil {
			return fail("bind /dev/"+dev, err)
		}
	}
	// The daemon owns the chroot (UID 0 here); the VM's group may create its vsock socket in it.
	if err := os.Lchown(root, -1, 1); err != nil {
		return fail("chown "+root, err)
	}
	if err := os.Chmod(root, 0o770); err != nil {
		return fail("chmod "+root, err)
	}
	if err := unix.Chdir(root); err != nil {
		return fail("chdir", err)
	}
	if err := unix.PivotRoot(".", "."); err != nil {
		return fail("pivot_root", err)
	}
	if err := unix.Unmount(".", unix.MNT_DETACH); err != nil {
		return fail("umount old root", err)
	}
	if err := unix.Chdir("/"); err != nil {
		return fail("chdir /", err)
	}
	groups := []int{}
	if kvm {
		groups = []int{2}
	}
	if err := syscall.Setgroups(groups); err != nil {
		return fail("setgroups", err)
	}
	if err := syscall.Setresgid(1, 1, 1); err != nil {
		return fail("setgid", err)
	}
	if err := syscall.Setresuid(1, 1, 1); err != nil {
		return fail("setuid", err)
	}
	if os.Getuid() != 1 || os.Geteuid() != 1 {
		return fail("uid", errors.New("UID switch had no effect"))
	}
	if err := unix.Prctl(unix.PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0); err != nil {
		return fail("no_new_privs", err)
	}
	err := syscall.Exec(cmd[0], cmd, []string{})
	return fail("exec "+cmd[0], err)
}
