// Package gvisor starts boxes with runsc (gVisor). The only channel is the stdin/stdout of "runsc run"
// (--host-uds=none, no socket mount, no writable host path). Linux with cgroup v2 only; runsc runs as
// root. Measurements and background: docs/gvisor-spike.md.
package gvisor

import (
	"bytes"
	"context"
	"crypto/sha256"
	"debug/elf"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/rif223/tsbox/internal/driver"
	"github.com/rif223/tsbox/internal/driver/cgroup"
	"github.com/rif223/tsbox/internal/profile"
)

// Paths in the box.
const (
	dirArtifacts = "/artifacts"
	dirInit      = "/.tsbox"
	sandboxDeno  = "/usr/local/bin/deno"
)

// Config of the driver.
type Config struct {
	Runsc        string // default: runsc from PATH (sidecars in gvisor-bin/ next to it)
	RootFS       string // read-only rootfs with a runtime list or Deno
	StateDir     string // bundles, runsc state, copies of tsbox-init
	CgroupParent string // default cgroup.DefaultParent: /tsbox/<hash of StateDir>, below the delegated cgroup without root
	// Platform is "systrap" or "kvm". Empty: systrap, or kvm if systrap cannot start a sandbox on this host
	// (found: WSL2 kernel 6.6) and kvm can.
	Platform string

	// rootless: tsbox runs without root, runsc with --rootless (set by New). Sentry and gofer then run as
	// the daemon's UID instead of host UID 0, and the daemon creates the sandbox cgroups (rootlessCgroup).
	rootless bool
}

type Driver struct {
	cfg  Config
	note string // why the platform was chosen, if not the default
	init string // tsbox binary for builds with esbuild (SetInit)
}

// SetInit sets the tsbox binary the build sandbox runs for esbuild builds (the engine's init binary).
func (d *Driver) SetInit(p string) { d.init = p }

func New(cfg Config) (*Driver, error) {
	if cfg.Runsc == "" {
		cfg.Runsc = "runsc"
	}
	auto := cfg.Platform == ""
	if auto {
		cfg.Platform = "systrap"
	}
	if err := checkPlatform(cfg.Platform); err != nil {
		return nil, err
	}
	if err := driver.CheckArch("gvisor"); err != nil {
		return nil, err
	}
	if cfg.RootFS == "" || cfg.StateDir == "" {
		return nil, errors.New("gvisor: RootFS and StateDir are required")
	}
	p, err := exec.LookPath(cfg.Runsc)
	if err != nil {
		return nil, fmt.Errorf("gvisor: runsc not found (%w). Install gVisor or use --driver dev (no isolation)", err)
	}
	cfg.Runsc = p
	if !profile.Exists(cfg.RootFS) {
		return nil, fmt.Errorf("gvisor: rootfs %s has neither a runtime list (/%s) nor /%s", cfg.RootFS, profile.RuntimeList, profile.Deno)
	}
	if err := checkMountPoints(cfg.RootFS); err != nil {
		return nil, err
	}
	// Without root runsc runs rootless: in a user namespace of its own that maps only the daemon's UID, in
	// cgroups below the one systemd delegated to the daemon (docs/rootless-daemon.md).
	cfg.rootless = os.Geteuid() != 0
	if cfg.CgroupParent == "" {
		if cfg.CgroupParent, err = cgroup.DefaultParent(cfg.StateDir); err != nil {
			return nil, fmt.Errorf("gvisor: without root: %w", err)
		}
	}
	d := &Driver{cfg: cfg}
	if d.cfg.Platform, d.note, err = choosePlatform(cfg, auto); err != nil {
		return nil, err
	}
	return d, nil
}

// choosePlatform checks with a test sandbox that the platform works. Without an explicit platform it falls back
// from systrap to kvm when only kvm works; the note says why.
func choosePlatform(cfg Config, auto bool) (platform, note string, err error) {
	err = probe(cfg, cfg.Platform)
	if err == nil {
		return cfg.Platform, "", nil
	}
	if !auto || checkPlatform("kvm") != nil || probe(cfg, "kvm") != nil {
		return "", "", err
	}
	why := strings.TrimPrefix(err.Error(), "gvisor: runsc cannot start a sandbox with platform systrap: ")
	return "kvm", "platform kvm, systrap fails here: " + why, nil
}

// Note explains a platform choice that differs from the default ("" otherwise).
func (d *Driver) Note() string { return d.note }

var probes struct {
	sync.Mutex
	done map[string]error
}

// probe checks once per runsc binary and platform that runsc really starts a sandbox: runsc being installed
// is not enough (found: systrap fails with "out of memory" on a WSL2 kernel 6.6 with 31 GiB free).
// TSBOX_GVISOR_PROBE=0 skips it.
func probe(cfg Config, platform string) error {
	if os.Getenv("TSBOX_GVISOR_PROBE") == "0" {
		return nil
	}
	key := cfg.Runsc + "|" + platform
	if st, err := os.Stat(cfg.Runsc); err == nil {
		key += fmt.Sprintf("|%d|%d", st.Size(), st.ModTime().UnixNano())
	}
	probes.Lock()
	defer probes.Unlock()
	if err, ok := probes.done[key]; ok {
		return err
	}
	root, err := "", os.MkdirAll(cfg.StateDir, 0o700)
	if err == nil {
		root, err = os.MkdirTemp(cfg.StateDir, "probe-")
	}
	if err == nil {
		defer os.RemoveAll(root)
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		args := []string{"--root=" + root, "--network=none", "--platform=" + platform}
		if cfg.rootless {
			args = append(args, "--rootless")
		}
		var out []byte
		out, err = exec.CommandContext(ctx, cfg.Runsc, append(args, "do", "/bin/true")...).CombinedOutput()
		if err != nil {
			msg := strings.TrimSpace(string(out))
			if i := strings.LastIndexByte(msg, '\n'); i >= 0 {
				msg = msg[i+1:]
			}
			if msg == "" {
				msg = err.Error()
			}
			err = fmt.Errorf("gvisor: runsc cannot start a sandbox with platform %s: %s", platform, msg)
		}
	}
	if probes.done == nil {
		probes.done = map[string]error{}
	}
	probes.done[key] = err
	return err
}

func (d *Driver) Name() string   { return "gvisor" }
func (d *Driver) Isolated() bool { return true }

func (d *Driver) globalFlags() []string {
	flags := []string{
		"--root=" + filepath.Join(d.cfg.StateDir, "runsc"),
		"--network=none",
		"--platform=" + d.cfg.Platform,
		"--directfs",
		"--host-uds=none", // channel over stdio, no host sockets (spike a)
		// No overlay: otherwise runsc puts a writable layer (in memory) over the rootfs, and the rootfs's /tmp
		// would be writable for all scripts – despite root.readonly (found by the escape simulation).
		"--overlay2=none",
	}
	if d.cfg.rootless {
		flags = append(flags, "--rootless")
	}
	// Diagnosis only (e.g. CI): runsc writes its debug logs (one file per command and sandbox) into this
	// directory. They can be large and contain script output; never set in production.
	if dir := os.Getenv("TSBOX_RUNSC_DEBUG"); dir != "" {
		flags = append(flags, "--debug", "--debug-log="+strings.TrimSuffix(dir, "/")+"/", "--panic-log="+strings.TrimSuffix(dir, "/")+"/panic-%ID%.log")
	}
	return flags
}

type box struct {
	*driver.Process
	stdout  io.Reader // after a restore: the hello read by resume, then the pipe
	d       *Driver
	id      string
	cgDir   string
	oomBase int // oom_kill of the parent cgroup at the start (Err)
}

// Close removes the cgroup parent of this state directory once it is empty (driver.Closer). Without it,
// every engine with a state directory of its own (tests) left an empty /sys/fs/cgroup/tsbox/<hash>.
func (d *Driver) Close() error {
	cgroup.RemoveParent(d.cfg.CgroupParent)
	return nil
}

func (d *Driver) Start(ctx context.Context, spec driver.Spec) (driver.Box, error) {
	if err := spec.Validate(); err != nil {
		return nil, err
	}
	if spec.RootFS != "" {
		if _, err := os.Stat(filepath.Join(spec.RootFS, "usr/local/bin/deno")); err != nil {
			return nil, fmt.Errorf("gvisor: rootfs %s contains no /usr/local/bin/deno", spec.RootFS)
		}
		if err := checkMountPoints(spec.RootFS); err != nil {
			return nil, err
		}
	}
	initDir, err := d.installInit(spec.Init)
	if err != nil {
		return nil, err
	}
	bundle := filepath.Join(d.cfg.StateDir, "bundles", spec.ID)
	if err := os.MkdirAll(bundle, 0o700); err != nil {
		return nil, err
	}
	b, err := json.MarshalIndent(ociSpec(d.cfg, spec, initDir), "", "  ")
	if err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(bundle, "config.json"), b, 0o600); err != nil {
		return nil, err
	}
	// Remove leftovers of an earlier run with the same ID (e.g. after tsbox crashed).
	_ = exec.Command(d.cfg.Runsc, append(d.globalFlags(), "delete", "-force", spec.ID)...).Run()
	if err := cgroup.EnsureParent(d.cfg.CgroupParent); err != nil {
		return nil, fmt.Errorf("gvisor: %w", err)
	}

	bx := &box{d: d, id: spec.ID, cgDir: filepath.Join(cgroup.Root, d.cfg.CgroupParent, spec.ID)}
	bx.oomBase = cgroup.OOMKills(filepath.Dir(bx.cgDir))
	cleanup := func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = exec.CommandContext(ctx, d.cfg.Runsc, append(d.globalFlags(), "delete", "-force", spec.ID)...).Run()
		_ = os.RemoveAll(bundle)
		if d.cfg.rootless {
			cgroup.Remove(bx.cgDir)
		}
	}
	// "run" without -detach: runsc lives as long as the box, stdin/stdout are the channel to init.
	args := append(d.globalFlags(), "run", "--bundle", bundle, spec.ID)
	if spec.Snapshot != "" {
		// rtbench: restore a prewarmed template instead of booting. The new bundle's mounts (this box's
		// artifacts), cgroup and limits apply; stdin/stdout are the new pipes.
		args = append(d.globalFlags(), "restore", "--image-path", spec.Snapshot, "--bundle", bundle, spec.ID)
	}
	cmd := exec.Command(d.cfg.Runsc, args...)
	if spec.OOMScoreAdj != 0 {
		// Via "tsbox __oomexec" all processes of the box (sentry, gofer, systrap stubs) inherit the value from
		// the start. Via the OCI spec only sentry and gofer would get it, not the stubs – then the cgroup OOM
		// would hit the sentry (the whole box) instead of the largest script (found by TestBoxOOM).
		cmd = exec.Command(spec.Init, append([]string{"__oomexec", strconv.Itoa(spec.OOMScoreAdj), "--", d.cfg.Runsc}, args...)...)
	}
	cmd.Env = []string{"PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"}
	cgDone, err := d.rootlessCgroup(cmd, bx.cgDir, spec.Limits.MemoryBytes, spec.Limits.CPUCores, spec.Limits.PIDs)
	if err != nil {
		cleanup()
		return nil, fmt.Errorf("gvisor: %w", err)
	}
	p, err := driver.StartProcess(cmd, spec.Stderr, cleanup)
	cgDone()
	if err != nil {
		return nil, err
	}
	bx.Process = p
	go p.Wait(nil)
	if spec.Snapshot != "" {
		// The restored init must answer resume with its hello; it is read here (and handed on), so a failed
		// restore is a failed Start and the engine falls back to a cold start.
		if err := bx.resume(ctx); err != nil {
			_ = bx.Kill()
			<-bx.Done()
			_ = bx.Close()
			return nil, fmt.Errorf("gvisor: restore: %w", err)
		}
	}
	return bx, nil
}

// MountPoints are the directories every rootfs needs for the mounts of boxes and build sandboxes. As root,
// runsc creates missing ones in the host rootfs; rootless runsc may not (the rootfs belongs to root), so
// build-rootfs.sh and "tsbox setup" create them.
var MountPoints = []string{"artifacts", ".tsbox", "denodir", "work", "core", "src", "sdk"}

func checkMountPoints(rootfs string) error {
	if os.Geteuid() == 0 {
		return nil
	}
	var missing []string
	for _, m := range MountPoints {
		if st, err := os.Stat(filepath.Join(rootfs, m)); err != nil || !st.IsDir() {
			missing = append(missing, "/"+m)
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("gvisor: rootfs %s lacks the mount points %s (rootless runsc cannot create them): run \"sudo tsbox setup\" or mkdir them as root",
			rootfs, strings.Join(missing, " "))
	}
	return nil
}

// installInit stores a copy of the (static) tsbox binary content-addressed. Running boxes keep their
// version even when tsbox is updated. The hash is cached (driver.FileHash): before, every start read and
// hashed the whole binary.
func (d *Driver) installInit(src string) (string, error) {
	h, err := driver.FileHash(src)
	if err != nil {
		return "", err
	}
	dir := filepath.Join(d.cfg.StateDir, "init", h[:16])
	dst := filepath.Join(dir, "tsbox")
	if _, err := os.Stat(dst); err == nil {
		return dir, nil
	}
	if err := requireStatic(src); err != nil {
		return "", err
	}
	b, err := os.ReadFile(src)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(b) // the content as read (in case the file changed after FileHash)
	dir = filepath.Join(d.cfg.StateDir, "init", hex.EncodeToString(sum[:8]))
	dst = filepath.Join(dir, "tsbox")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	tmp := dst + ".tmp"
	if err := os.WriteFile(tmp, b, 0o555); err != nil {
		return "", err
	}
	if err := os.Rename(tmp, dst); err != nil {
		return "", err
	}
	d.pruneInits(dir)
	return dir, nil
}

// pruneInits removes the copies of older tsbox binaries (12 MiB each, before kept for ever) once a new one is
// installed, except those a running box still uses (its bundle refers to the directory).
func (d *Driver) pruneInits(keep string) {
	ents, err := os.ReadDir(filepath.Join(d.cfg.StateDir, "init"))
	if err != nil {
		return
	}
	var bundles [][]byte
	cfgs, _ := filepath.Glob(filepath.Join(d.cfg.StateDir, "bundles", "*", "config.json"))
	for _, c := range cfgs {
		if b, err := os.ReadFile(c); err == nil {
			bundles = append(bundles, b)
		}
	}
	for _, e := range ents {
		dir := filepath.Join(d.cfg.StateDir, "init", e.Name())
		if !e.IsDir() || dir == keep {
			continue
		}
		quoted, _ := json.Marshal(dir) // as it appears in a bundle's config.json
		used := false
		for _, b := range bundles {
			if bytes.Contains(b, quoted[1:len(quoted)-1]) {
				used = true
				break
			}
		}
		if !used {
			_ = os.RemoveAll(dir)
		}
	}
}

// requireStatic: the binary runs in the box's rootfs and must not need host libraries.
func requireStatic(p string) error {
	f, err := elf.Open(p)
	if err != nil {
		return fmt.Errorf("gvisor: %s is not a Linux binary: %w", p, err)
	}
	defer f.Close()
	for _, prog := range f.Progs {
		if prog.Type == elf.PT_INTERP {
			return fmt.Errorf("gvisor: %s is dynamically linked; build tsbox with CGO_ENABLED=0", p)
		}
	}
	return nil
}

func (b *box) ArtifactPath(name string) string { return path.Join(dirArtifacts, name) }
func (b *box) UIDMode() bool                   { return true }

func (b *box) Stats(context.Context) (driver.Stats, error) {
	cs, err := cgroup.Read(b.cgDir)
	if err != nil {
		return driver.Stats{}, fmt.Errorf("gvisor %s: stats: %w", b.id, err)
	}
	return driver.Stats{
		At: time.Now(), MemoryBytes: cs.MemoryCurrent, MemoryPeak: cs.MemoryPeak,
		CPUUsage: cs.CPUUsage, PIDs: cs.PIDs, OOMKills: cs.OOMKills,
	}, nil
}

// Kill ends all processes of the box via cgroup.kill; fallback: the runsc process.
func (b *box) Kill() error {
	if err := cgroup.Kill(b.cgDir); err != nil {
		if b.Cmd.Process != nil {
			return b.Cmd.Process.Kill()
		}
		return err
	}
	return nil
}

func (b *box) Close() error {
	select {
	case <-b.Done():
	default:
		_ = b.Kill()
		select {
		case <-b.Done():
		case <-time.After(10 * time.Second):
			return fmt.Errorf("gvisor %s: box does not end", b.id)
		}
	}
	b.Release()
	return nil
}

// KVMDevice is the device the kvm platform needs.
var KVMDevice = "/dev/kvm"

// checkPlatform: systrap runs everywhere; kvm needs access to /dev/kvm (bare metal or nested
// virtualization) and speeds up system calls and page faults.
func checkPlatform(p string) error {
	switch p {
	case "systrap":
		return nil
	case "kvm":
		f, err := os.OpenFile(KVMDevice, os.O_RDWR, 0)
		if err != nil {
			return fmt.Errorf("gvisor: platform kvm needs %s (%v; %s); without KVM use platform systrap", KVMDevice, err, driver.KVMHint())
		}
		f.Close()
		return nil
	}
	return fmt.Errorf("gvisor: unknown platform %q (systrap, kvm)", p)
}

// Platform is the selected gVisor platform.
func (d *Driver) Platform() string { return d.cfg.Platform }

// SetCPU sets the box's cpu.max anew.
func (b *box) SetCPU(cores float64) error { return cgroup.SetCPU(b.cgDir, cores) }

// Err reports the end of the sandbox. If the kernel's OOM killer ended it with SIGKILL, that is the box
// memory limit: with the kvm platform there are no systrap stubs, the sentry is the only and therefore the
// chosen victim (seen in the CI: "Killed process ... (gvisor_sentry)"). runsc removes the box's cgroup right
// away, so the kill is read from the parent's hierarchical counter (another box ending by OOM at the same
// moment could be counted as well; then both are OOM ends anyway).
func (b *box) Err() error {
	err := b.Process.Err()
	var ee *exec.ExitError
	if err == nil || !errors.As(err, &ee) || ee.ExitCode() != 137 && !killed(ee) {
		return err
	}
	if cgroup.OOMKills(filepath.Dir(b.cgDir)) > b.oomBase {
		return fmt.Errorf("%w (the kernel ended the sandbox: %v)", driver.ErrBoxOOM, err)
	}
	return err
}

func killed(ee *exec.ExitError) bool {
	ws, ok := ee.Sys().(syscall.WaitStatus)
	return ok && ws.Signaled() && ws.Signal() == syscall.SIGKILL
}
