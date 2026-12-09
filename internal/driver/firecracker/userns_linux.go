//go:build linux

package firecracker

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"strconv"
	"strings"
	"syscall"
)

// User-namespace jail (tsbox without root, docs/rootless-daemon.md). Firecracker's jailer needs root
// (chroot, mknod, setuid), so an unprivileged daemon builds the same jail itself with "tsbox __fcjail"
// (package initbox): every VMM runs in user, mount, PID, IPC, UTS and network namespaces of its own,
// pivot_root'ed into its chroot (the same directory the jailer would use) and as a UID/GID of its own from
// the daemon user's subordinate IDs (/etc/subuid, /etc/subgid). newuidmap/newgidmap (package uidmap, setuid
// root) write the mappings:
//
//	UID 0 → the daemon (only until __fcjail switches), UID 1 → the VM's UID
//	GID 0 → the daemon's group, GID 1 → the VM's GID, GID 2 → the group of /dev/kvm (the VMM's only
//	supplementary group)
//
// The daemon's IDs are mapped so that __fcjail may hand the chroot (owned by the daemon) to the VM's group;
// the kernel allows that only for files whose owner and group are both mapped.
type userNS struct {
	newuidmap, newgidmap string
	own, ownGID          int // the daemon's UID and GID
	uid, gid             int // first subordinate UID and GID of the VMs (slot n: uid+n, gid+n)
	slots                int
	kvmGID               int // -1: /dev/kvm is usable without its group
}

type idRange struct{ start, count int }

// detectUserNS checks what the jail needs and finds the ID ranges of the daemon user.
func detectUserNS() (*userNS, error) {
	ns := &userNS{own: os.Geteuid(), ownGID: os.Getegid(), kvmGID: -1}
	for _, b := range []struct {
		name string
		p    *string
	}{{"newuidmap", &ns.newuidmap}, {"newgidmap", &ns.newgidmap}} {
		p, err := lookPath(b.name)
		if err != nil {
			return nil, fmt.Errorf("%s not found (package uidmap): without root every VMM runs in a user-namespace jail and needs it", b.name)
		}
		*b.p = p
	}
	u, err := user.LookupId(strconv.Itoa(ns.own))
	if err != nil {
		return nil, err
	}
	uids, err := subIDs("/etc/subuid", u.Username, u.Uid)
	if err != nil {
		return nil, err
	}
	gids, err := subIDs("/etc/subgid", u.Username, u.Uid)
	if err != nil {
		return nil, err
	}
	var st syscall.Stat_t
	if err := syscall.Stat(KVMDevice, &st); err != nil {
		return nil, fmt.Errorf("%s: %w", KVMDevice, err)
	}
	if st.Mode&0o006 != 0o006 {
		ns.kvmGID = int(st.Gid)
	}
	hint := fmt.Sprintf("run \"tsbox setup\" (it adds them) or: usermod --add-subuids %d-%d --add-subgids %d-%d %s",
		defaultJailUID, defaultJailUID+jailSlots-1, defaultJailUID, defaultJailUID+jailSlots-1, u.Username)
	if len(uids) == 0 {
		return nil, fmt.Errorf("user %s has no subordinate UIDs in /etc/subuid for the VMMs: %s", u.Username, hint)
	}
	ns.uid, ns.slots = uids[0].start, min(uids[0].count, jailSlots)
	ns.gid = -1
	kvmOK := ns.kvmGID < 0
	for _, r := range gids {
		inKVM := ns.kvmGID >= r.start && ns.kvmGID < r.start+r.count
		kvmOK = kvmOK || inKVM
		if ns.gid < 0 && !inKVM {
			ns.gid, ns.slots = r.start, min(ns.slots, r.count)
		}
	}
	if ns.gid < 0 {
		return nil, fmt.Errorf("user %s has no subordinate GIDs in /etc/subgid for the VMMs: %s", u.Username, hint)
	}
	if !kvmOK {
		return nil, fmt.Errorf("the group of %s (GID %d) is not among the subordinate GIDs of %s, so a jailed VMM cannot open it: run \"tsbox setup\" or: usermod --add-subgids %d-%d %s",
			KVMDevice, ns.kvmGID, u.Username, ns.kvmGID, ns.kvmGID, u.Username)
	}
	return ns, nil
}

// lookPath also searches /usr/bin and /bin: the service's PATH may be short.
func lookPath(name string) (string, error) {
	if p, err := exec.LookPath(name); err == nil {
		return p, nil
	}
	for _, dir := range []string{"/usr/bin", "/bin"} {
		if st, err := os.Stat(dir + "/" + name); err == nil && !st.IsDir() {
			return dir + "/" + name, nil
		}
	}
	return "", exec.ErrNotFound
}

// subIDs reads the ranges of a user (by name or UID) from /etc/subuid or /etc/subgid.
func subIDs(file, name, uid string) ([]idRange, error) {
	f, err := os.Open(file)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return parseSubIDs(bufio.NewScanner(f), name, uid), nil
}

func parseSubIDs(s *bufio.Scanner, name, uid string) []idRange {
	var out []idRange
	for s.Scan() {
		f := strings.Split(strings.TrimSpace(s.Text()), ":")
		if len(f) != 3 || f[0] != name && f[0] != uid {
			continue
		}
		start, err1 := strconv.Atoi(f[1])
		count, err2 := strconv.Atoi(f[2])
		if err1 == nil && err2 == nil && start > 0 && count > 0 {
			out = append(out, idRange{start, count})
		}
	}
	return out
}

// uidMap and gidMap are the arguments of newuidmap/newgidmap for the VM in slot.
func (ns *userNS) uidMap(pid, slot int) []string {
	return []string{strconv.Itoa(pid), "0", strconv.Itoa(ns.own), "1", "1", strconv.Itoa(ns.uid + slot), "1"}
}

func (ns *userNS) gidMap(pid, slot int) []string {
	args := []string{strconv.Itoa(pid), "0", strconv.Itoa(ns.ownGID), "1", "1", strconv.Itoa(ns.gid + slot), "1"}
	if ns.kvmGID >= 0 {
		args = append(args, "2", strconv.Itoa(ns.kvmGID), "1")
	}
	return args
}

// mapIDs writes the mappings of the user namespace of pid (the waiting "tsbox __fcjail").
func (ns *userNS) mapIDs(pid, slot int) error {
	if out, err := exec.Command(ns.newuidmap, ns.uidMap(pid, slot)...).CombinedOutput(); err != nil {
		return fmt.Errorf("newuidmap: %v: %s", err, strings.TrimSpace(string(out)))
	}
	if out, err := exec.Command(ns.newgidmap, ns.gidMap(pid, slot)...).CombinedOutput(); err != nil {
		return fmt.Errorf("newgidmap: %v: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}
