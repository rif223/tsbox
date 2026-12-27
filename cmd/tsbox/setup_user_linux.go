package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"

	"github.com/rif223/tsbox"
	"github.com/rif223/tsbox/internal/daemon"
	"github.com/rif223/tsbox/internal/driver/firecracker"
	"github.com/rif223/tsbox/internal/driver/gvisor"
	"github.com/rif223/tsbox/internal/profile"
)

// daemonUser runs tsboxd (systemd unit of "tsbox setup"); its group "tsbox" gives clients the socket.
const daemonUser = "tsbox"

const apparmorProfile = "/etc/apparmor.d/tsbox"

type stepFunc func(desc string, cmd ...string) error

// setupDaemonUser prepares what tsboxd needs to run without root (docs/rootless-daemon.md): the user tsbox
// (group tsbox, member of /dev/kvm's group), subordinate UIDs/GIDs for the jails of the Firecracker VMMs
// plus /dev/kvm's group among the subordinate GIDs, and on Ubuntu >= 23.10 an AppArmor profile that allows
// tsbox and runsc to create user namespaces.
func setupDaemonUser(step stepFunc, dry bool, exe string) error {
	if _, err := user.Lookup(daemonUser); err != nil {
		if err := step("create the user tsbox: tsboxd runs as it instead of root", "useradd", "--system", "--gid", "tsbox",
			"--home-dir", tsbox.SystemStateDir, "--no-create-home", "--shell", "/usr/sbin/nologin", "--comment", "tsbox daemon", daemonUser); err != nil {
			return err
		}
	}
	uid := ""
	var groups []string
	if u, err := user.Lookup(daemonUser); err == nil {
		uid = u.Uid
		groups, _ = u.GroupIds()
	}
	kvm := kvmGroup()
	if kvm >= 0 && !slices.Contains(groups, strconv.Itoa(kvm)) {
		name := strconv.Itoa(kvm)
		if g, err := user.LookupGroupId(name); err == nil {
			name = g.Name
		}
		if err := step("add tsbox to the group "+name+" (/dev/kvm)", "usermod", "-aG", name, daemonUser); err != nil {
			return err
		}
	}
	ids := fmt.Sprintf("%d-%d", firecracker.JailUID, firecracker.JailUID+firecracker.JailSlots-1)
	if !subIDCovered("/etc/subuid", uid, firecracker.JailUID, firecracker.JailSlots) {
		if err := step("subordinate UIDs "+ids+" for tsbox (the UIDs of the jailed Firecracker VMMs)", "usermod", "--add-subuids", ids, daemonUser); err != nil {
			return err
		}
	}
	if !subIDCovered("/etc/subgid", uid, firecracker.JailUID, firecracker.JailSlots) {
		if err := step("subordinate GIDs "+ids+" for tsbox (the GIDs of the jailed Firecracker VMMs)", "usermod", "--add-subgids", ids, daemonUser); err != nil {
			return err
		}
	}
	if kvm >= 0 && !subIDCovered("/etc/subgid", uid, kvm, 1) {
		k := fmt.Sprintf("%d-%d", kvm, kvm)
		if err := step("subordinate GID "+k+" for tsbox (/dev/kvm's group in the jail of a VMM)", "usermod", "--add-subgids", k, daemonUser); err != nil {
			return err
		}
	}
	for _, tool := range []string{"newuidmap", "newgidmap"} {
		if _, err := exec.LookPath(tool); err != nil {
			fmt.Printf("   note: %s is missing (package uidmap); Firecracker boxes of tsboxd need it\n", tool)
		}
	}
	return setupAppArmor(step, dry, exe)
}

// kvmGroup is the group /dev/kvm needs (-1: no /dev/kvm, or usable for everyone).
func kvmGroup() int {
	st, err := os.Stat(firecracker.KVMDevice)
	if err != nil || st.Mode().Perm()&0o006 == 0o006 {
		return -1
	}
	return int(st.Sys().(*syscall.Stat_t).Gid)
}

// subIDCovered reports whether /etc/subuid or /etc/subgid gives the daemon user [start, start+count).
func subIDCovered(file, uid string, start, count int) bool {
	f, err := os.Open(file)
	if err != nil {
		return false
	}
	defer f.Close()
	s := bufio.NewScanner(f)
	for s.Scan() {
		p := strings.Split(strings.TrimSpace(s.Text()), ":")
		if len(p) != 3 || p[0] != daemonUser && (uid == "" || p[0] != uid) {
			continue
		}
		a, err1 := strconv.Atoi(p[1])
		n, err2 := strconv.Atoi(p[2])
		if err1 == nil && err2 == nil && a <= start && start+count <= a+n {
			return true
		}
	}
	return false
}

// setupAppArmor: Ubuntu >= 23.10 allows unprivileged user namespaces only to programs whose AppArmor
// profile says so. tsboxd needs them for runsc --rootless and the jails of the Firecracker VMMs.
func setupAppArmor(step stepFunc, dry bool, exe string) error {
	b, err := os.ReadFile("/proc/sys/kernel/apparmor_restrict_unprivileged_userns")
	if err != nil || strings.TrimSpace(string(b)) != "1" {
		return nil
	}
	profile := "# Written by \"tsbox setup\": tsboxd runs without root and creates user namespaces (rootless runsc,\n" +
		"# the jails of the Firecracker VMMs); this host allows them only to programs whose profile says so.\n" +
		"abi <abi/4.0>,\ninclude <tunables/global>\n\n" + apparmorEntry("tsbox", exe)
	if runsc, err := exec.LookPath("runsc"); err == nil {
		if runsc, err = filepath.EvalSymlinks(runsc); err == nil {
			profile += "\n" + apparmorEntry("tsbox-runsc", runsc)
		}
	}
	if old, _ := os.ReadFile(apparmorProfile); string(old) == profile {
		fmt.Println("== AppArmor profile up to date:", apparmorProfile)
		return nil
	}
	if err := step("write the AppArmor profile " + apparmorProfile + " (user namespaces for tsbox and runsc)"); err != nil {
		return err
	}
	if !dry {
		if err := os.WriteFile(apparmorProfile, []byte(profile), 0o644); err != nil {
			return err
		}
	}
	return step("load it", "apparmor_parser", "-r", apparmorProfile)
}

func apparmorEntry(name, path string) string {
	return fmt.Sprintf("profile %s %s flags=(unconfined) {\n  userns,\n  include if exists <local/%s>\n}\n", name, path, name)
}

// prepareState hands the state directory to the daemon user. Read-only inputs stay root's: the rootfs and
// the profiles (made readable instead, readableRootFS).
func prepareState(step stepFunc, dry bool, rootfs string) error {
	u, err := user.Lookup(daemonUser)
	if dry || err != nil {
		return step("hand " + tsbox.SystemStateDir + " to tsbox (except rootfs and profiles) and make the rootfs readable for it")
	}
	uid, _ := strconv.Atoi(u.Uid)
	gid, _ := strconv.Atoi(u.Gid)
	if err := os.MkdirAll(tsbox.SystemStateDir, 0o755); err != nil {
		return err
	}
	keep := map[string]bool{filepath.Join(tsbox.SystemStateDir, "rootfs"): true, filepath.Join(tsbox.SystemStateDir, "profiles"): true}
	n := 0
	err = filepath.WalkDir(tsbox.SystemStateDir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if keep[p] {
			return filepath.SkipDir
		}
		if st, ok := statOwner(p); ok && st == [2]int{uid, gid} {
			return nil
		}
		n++
		return os.Lchown(p, uid, gid)
	})
	if err != nil {
		return err
	}
	if n > 0 {
		fmt.Printf("== %s: %d files and directories handed to tsbox\n", tsbox.SystemStateDir, n)
	}
	return readableRootFS(rootfs)
}

func statOwner(p string) ([2]int, bool) {
	var st syscall.Stat_t
	if err := syscall.Lstat(p, &st); err != nil {
		return [2]int{}, false
	}
	return [2]int{int(st.Uid), int(st.Gid)}, true
}

// readableRootFS also creates the mount points rootless runsc cannot create (gvisor.MountPoints).
//
// tsboxd builds the ext4 image of a Firecracker VM from the rootfs with mkfs.ext4 -d, which
// must read every file. A Debian rootfs has a few files only root may read (shadow, gshadow, lock files, the
// ldconfig cache, /root); nothing in a box needs them, so they are removed and directories opened for
// reading. build-rootfs.sh does the same for new rootfs directories and profiles.
func readableRootFS(dir string) error {
	if !profile.Exists(dir) {
		return nil // not built (yet)
	}
	for _, m := range gvisor.MountPoints {
		if err := os.MkdirAll(filepath.Join(dir, m), 0o755); err != nil {
			return err
		}
	}
	var removed []string
	opened := 0
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		perm := info.Mode().Perm()
		switch {
		case d.IsDir() && perm&0o005 != 0o005:
			opened++
			return os.Chmod(p, perm|0o005)
		case d.Type().IsRegular() && perm&0o004 == 0:
			removed = append(removed, strings.TrimPrefix(p, dir))
			return os.Remove(p)
		}
		return nil
	})
	if len(removed) > 0 || opened > 0 {
		fmt.Printf("== rootfs readable for tsboxd: removed %s; opened %d directories\n", strings.Join(removed, " "), opened)
	}
	return err
}

// daemonUserProblems lists what keeps the unprivileged tsboxd from running isolated boxes (doctor).
func daemonUserProblems(rootfs string) (problems []string) {
	u, err := user.Lookup(daemonUser)
	if err != nil {
		return []string{"user tsbox missing (tsbox setup)"}
	}
	groups, _ := u.GroupIds()
	if kvm := kvmGroup(); kvm >= 0 {
		if !slices.Contains(groups, strconv.Itoa(kvm)) {
			problems = append(problems, "tsbox is not in the group of /dev/kvm")
		}
		if !subIDCovered("/etc/subgid", u.Uid, kvm, 1) {
			problems = append(problems, "/dev/kvm's group is not a subordinate GID of tsbox")
		}
	}
	if !subIDCovered("/etc/subuid", u.Uid, firecracker.JailUID, 1) || !subIDCovered("/etc/subgid", u.Uid, firecracker.JailUID, 1) {
		problems = append(problems, "no subordinate UIDs/GIDs for the Firecracker jails")
	}
	if _, err := exec.LookPath("newuidmap"); err != nil {
		problems = append(problems, "newuidmap missing (package uidmap)")
	}
	if b, err := os.ReadFile("/proc/sys/kernel/apparmor_restrict_unprivileged_userns"); err == nil && strings.TrimSpace(string(b)) == "1" {
		if _, err := os.Stat(apparmorProfile); err != nil {
			problems = append(problems, "AppArmor restricts user namespaces and "+apparmorProfile+" is missing")
		}
	}
	unreadable := ""
	_ = filepath.WalkDir(rootfs, func(p string, d fs.DirEntry, err error) error {
		if err != nil || unreadable != "" {
			return filepath.SkipAll
		}
		if info, err := d.Info(); err == nil && d.Type().IsRegular() && info.Mode().Perm()&0o004 == 0 {
			unreadable = p
		}
		return nil
	})
	if unreadable != "" {
		problems = append(problems, "rootfs not readable for tsbox (Firecracker images): "+unreadable)
	}
	return problems
}

// noteUploads names the boxes tsboxd as the user tsbox cannot start again: they are from before 0.9.0, so it
// reads their scripts by path, and the user has no access to them (e.g. in a home directory).
func noteUploads() {
	names := unreadableBoxes(filepath.Join(tsbox.SystemStateDir, "boxes"), func(p string) bool {
		return exec.Command("runuser", "-u", daemonUser, "--", "test", "-r", p).Run() == nil
	})
	if len(names) > 0 {
		fmt.Printf("\nThese boxes do not run yet: tsboxd runs as the user tsbox now and cannot read their scripts.\n"+
			"Upload them as the user who owns the scripts (not as root):\n  tsbox start %s\n", strings.Join(names, " "))
	}
}

// unreadableBoxes lists the boxes below dir that tsboxd would start on its own but for a script without
// uploaded context which readable denies.
func unreadableBoxes(dir string, readable func(string) bool) []string {
	files, _ := filepath.Glob(filepath.Join(dir, "*", "tsboxd.json"))
	var out []string
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		var p struct {
			Spec    tsbox.BoxSpec `json:"spec"`
			Desired string        `json:"desired"`
		}
		if json.Unmarshal(b, &p) != nil || !daemon.Restores(p.Spec, p.Desired) {
			continue
		}
		if slices.ContainsFunc(p.Spec.Scripts, func(s tsbox.ScriptSpec) bool {
			return s.Entry != "" && s.Context == "" && !readable(s.Entry)
		}) {
			out = append(out, p.Spec.Name)
		}
	}
	return out
}
