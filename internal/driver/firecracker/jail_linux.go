//go:build linux

package firecracker

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"

	"github.com/rif223/tsbox/internal/fsutil"
)

// Jailer (opt-in, Config.Jailer): Firecracker's jailer starts the VMM in a chroot of its own, in its own
// mount namespace and as an unprivileged UID/GID of its own per VM (Config.JailUID + slot). The chroot only
// contains what the VM needs: kernel and rootfs image (hard links), vm.json, the vsock sockets and the
// device nodes the jailer creates (/dev/kvm). A VMM escape then ends up as an unprivileged user in an
// almost empty directory instead of as root on the host.
//
// Without root the jailer cannot run; the daemon builds the same chroot and starts the VMM with
// "tsbox __fcjail" in namespaces of its own instead, as a subordinate UID/GID of the daemon user
// (userns_linux.go). The chroot then also holds a copy of the firecracker binary (the jailer copies it as
// well) and the mount points for /dev/kvm and /dev/urandom.
const (
	defaultJailUID = JailUID
	jailSlots      = JailSlots
)

type jailState struct {
	mu   sync.Mutex
	used map[int]bool
}

// jail is the chroot of one VM.
type jail struct {
	slot int
	uid  int    // jailer: the VMM's UID and GID; user namespace: its UID (GID: userNS.gid+slot)
	dir  string // <state>/jail/firecracker/<id> (removed afterwards)
	root string // dir/root: the chroot
}

func (d *Driver) jailBase() string { return filepath.Join(d.cfg.StateDir, "jail") }

// newJail prepares the chroot for id: hard links of kernel and image; for the jailer owned by the jail
// UID, for the user-namespace jail plus the firecracker binary and the device mount points (__fcjail hands
// the directory to the VM's group).
func (d *Driver) newJail(id, image string) (*jail, error) {
	slot, err := d.allocSlot()
	if err != nil {
		return nil, err
	}
	uid := d.jailUID() + slot
	if d.userns != nil {
		uid = d.userns.uid + slot
	}
	j := &jail{slot: slot, uid: uid, dir: filepath.Join(d.jailBase(), filepath.Base(d.cfg.Firecracker), id)}
	j.root = filepath.Join(j.dir, "root")
	_ = os.RemoveAll(j.dir)
	ok := false
	defer func() {
		if !ok {
			d.freeJail(j)
		}
	}()
	if err := os.MkdirAll(j.root, 0o700); err != nil {
		return nil, err
	}
	kernel, err := d.cachedCopy(d.cfg.Kernel, "kernels", ".vmlinux", 0o644)
	if err != nil {
		return nil, err
	}
	links := map[string]string{kernel: "vmlinux", image: "rootfs.ext4"}
	if d.userns == nil {
		if err := os.Chown(j.root, uid, uid); err != nil {
			return nil, err
		}
	} else {
		fc, err := d.cachedCopy(d.cfg.Firecracker, "bin", ".firecracker", 0o755)
		if err != nil {
			return nil, err
		}
		links[fc] = "firecracker"
		if err := os.Mkdir(filepath.Join(j.root, "dev"), 0o755); err != nil {
			return nil, err
		}
		for _, dev := range jailDevices {
			if err := os.WriteFile(filepath.Join(j.root, "dev", dev), nil, 0o600); err != nil {
				return nil, err
			}
		}
	}
	for src, name := range links {
		if err := linkOrCopy(src, filepath.Join(j.root, name)); err != nil {
			return nil, fmt.Errorf("firecracker jail: %w", err)
		}
	}
	ok = true
	return j, nil
}

// jailDevices are bind-mounted into the user-namespace jail (the jailer creates the same nodes).
var jailDevices = []string{"kvm", "urandom"}

// cachedCopy is a content-addressed copy of src (guest kernel, firecracker binary) in the state directory,
// so that it can be hard-linked into the chroots (src may live on another file system).
func (d *Driver) cachedCopy(src, sub, suffix string, mode os.FileMode) (string, error) {
	h, err := fsutil.FileSHA256(src)
	if err != nil {
		return "", err
	}
	dst := filepath.Join(d.cfg.StateDir, sub, h[:16]+suffix)
	if _, err := os.Stat(dst); err == nil {
		return dst, nil
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return "", err
	}
	// A temporary file of its own per call: builds and boxes start concurrently, and with one shared
	// "<dst>.tmp" the second rename found the file already moved away.
	tmp, err := os.CreateTemp(filepath.Dir(dst), filepath.Base(dst)+".*.tmp")
	if err != nil {
		return "", err
	}
	tmp.Close()
	// CreateTemp makes the file 0600; the jailed VMM (an unprivileged UID) must read the hard link.
	if err := os.Chmod(tmp.Name(), mode); err != nil {
		os.Remove(tmp.Name())
		return "", err
	}
	if err := copyFile(src, tmp.Name()); err != nil {
		os.Remove(tmp.Name())
		return "", err
	}
	if err := os.Rename(tmp.Name(), dst); err != nil {
		os.Remove(tmp.Name())
		return "", err
	}
	return dst, nil
}

// allocSlot reserves a free slot: the VM's UID is the first jail UID plus the slot.
func (d *Driver) allocSlot() (int, error) {
	d.jails.mu.Lock()
	defer d.jails.mu.Unlock()
	if d.jails.used == nil {
		d.jails.used = map[int]bool{}
	}
	slots := jailSlots
	if d.userns != nil {
		slots = d.userns.slots
	}
	for i := 0; i < slots; i++ {
		if !d.jails.used[i] {
			d.jails.used[i] = true
			return i, nil
		}
	}
	return 0, fmt.Errorf("firecracker jail: all %d UIDs are in use", slots)
}

func (d *Driver) jailUID() int {
	if d.cfg.JailUID > 0 {
		return d.cfg.JailUID
	}
	return defaultJailUID
}

func (d *Driver) freeJail(j *jail) {
	_ = os.RemoveAll(j.dir)
	d.jails.mu.Lock()
	delete(d.jails.used, j.slot)
	d.jails.mu.Unlock()
}

// jailerArgs: jailer --id … -- <firecracker arguments>; paths inside are relative to the chroot.
func (d *Driver) jailerArgs(id string, j *jail, fcArgs []string) []string {
	uid := fmt.Sprint(j.uid)
	return append([]string{"--id", id, "--exec-file", d.cfg.Firecracker, "--uid", uid, "--gid", uid,
		"--chroot-base-dir", d.jailBase(), "--"}, fcArgs...)
}

func linkOrCopy(src, dst string) error {
	if err := os.Link(src, dst); err == nil {
		return nil
	}
	return copyFile(src, dst)
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}
