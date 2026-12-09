// Package cgroup reads and sets cgroup v2 values of a sandbox (Linux). The functions work on a directory
// path and can therefore be tested on any platform with test directories.
package cgroup

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Root is the root of the cgroup v2 hierarchy.
const Root = "/sys/fs/cgroup"

// InstanceParent is the default cgroup parent of a driver (relative to Root): /tsbox/<8 hex digits of the
// state directory>. The box cgroups below it carry only the box name, so two engines or daemons with
// different state directories on one host (system daemon, tests, embedding applications) must not share
// a parent: boxes of the same name would share one cgroup, its limits and its cgroup.kill.
func InstanceParent(stateDir string) string {
	if abs, err := filepath.Abs(stateDir); err == nil {
		stateDir = abs
	}
	sum := sha256.Sum256([]byte(filepath.Clean(stateDir)))
	return "/tsbox/" + hex.EncodeToString(sum[:4])
}

// DefaultParent is the default cgroup parent of a driver: InstanceParent below the hierarchy's root for
// root, below the cgroup systemd delegated to the daemon otherwise (Delegated).
func DefaultParent(stateDir string) (string, error) {
	if os.Geteuid() == 0 {
		return InstanceParent(stateDir), nil
	}
	base, err := Delegated()
	if err != nil {
		return "", err
	}
	return path.Join(base, InstanceParent(stateDir)), nil
}

// RemoveParent removes the parent (relative to Root) if it is empty; a parent with box cgroups stays.
func RemoveParent(parent string) {
	if strings.Trim(filepath.ToSlash(parent), "/") == "" {
		return
	}
	_ = os.Remove(filepath.Join(Root, parent)) // rmdir: fails while children exist
}

// EnsureParent creates the parent (relative to Root, e.g. /tsbox/1a2b3c4d) and enables the cpu, memory and
// pids controllers for the children of Root and of every directory down to it.
func EnsureParent(parent string) error {
	dir := Root
	enable := func(d string) {
		_ = os.WriteFile(filepath.Join(d, "cgroup.subtree_control"), []byte("+cpu +memory +pids"), 0)
	}
	enable(dir)
	for _, part := range strings.Split(strings.Trim(filepath.ToSlash(parent), "/"), "/") {
		if part == "" {
			continue
		}
		dir = filepath.Join(dir, part)
		if err := os.Mkdir(dir, 0o755); err != nil && !os.IsExist(err) {
			return fmt.Errorf("cgroup: %w", err)
		}
		enable(dir)
	}
	return nil
}

// Create creates the cgroup dir (a leftover of an earlier run is removed first), sets its limits (Limits)
// and returns it opened, for exec.Cmd's CgroupFD: a process started into it takes all its children along.
func Create(dir string, memoryBytes int64, cpuCores float64, pids int) (*os.File, error) {
	_ = os.Remove(dir)
	if err := os.Mkdir(dir, 0o755); err != nil {
		return nil, fmt.Errorf("cgroup: %w", err)
	}
	if err := Limits(dir, memoryBytes, cpuCores, pids); err != nil {
		return nil, err
	}
	return os.Open(dir)
}

// Remove removes the cgroup dir; it waits up to a second for its last processes to leave it.
func Remove(dir string) {
	for i := 0; i < 50; i++ {
		if err := os.Remove(dir); err == nil || os.IsNotExist(err) {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// DaemonLeaf is the child cgroup an unprivileged daemon moves itself into (Delegated).
const DaemonLeaf = "daemon"

var delegation struct {
	once sync.Once
	base string
	err  error
}

// Delegated returns the cgroup (relative to Root) that systemd delegated to this unprivileged process
// (Delegate=yes in the unit); the box cgroups go below it. cgroup v2 enables controllers for the children
// of a cgroup only while it has no processes of its own, so the process first moves itself into
// <base>/daemon (what DelegateSubgroup=daemon does on systemd >= 254). A cgroup that holds other processes
// as well (the scope of a login shell) is never used.
func Delegated() (string, error) {
	delegation.once.Do(func() {
		delegation.base, delegation.err = delegate("/proc/self/cgroup", Root, os.Getpid())
	})
	return delegation.base, delegation.err
}

func delegate(procFile, root string, pid int) (string, error) {
	b, err := os.ReadFile(procFile)
	if err != nil {
		return "", fmt.Errorf("cgroup: %w", err)
	}
	own := ""
	for _, line := range strings.Split(string(b), "\n") {
		if p, ok := strings.CutPrefix(strings.TrimSpace(line), "0::"); ok {
			own = path.Clean(p)
		}
	}
	if own == "" || own == "/" || own == "." {
		return "", errors.New("cgroup: this process has no cgroup v2 of its own")
	}
	if path.Base(own) == DaemonLeaf && writable(filepath.Join(root, path.Dir(own))) {
		return path.Dir(own), nil
	}
	dir := filepath.Join(root, own)
	if !writable(dir) {
		return "", fmt.Errorf("cgroup %s is not delegated to this user: run tsboxd as the systemd service of \"tsbox setup\" (Delegate=yes) or as root", own)
	}
	procs, err := os.ReadFile(filepath.Join(dir, "cgroup.procs"))
	if err != nil {
		return "", fmt.Errorf("cgroup: %w", err)
	}
	if ps := strings.Fields(string(procs)); len(ps) > 1 || len(ps) == 1 && ps[0] != strconv.Itoa(pid) {
		return "", fmt.Errorf("cgroup %s holds other processes as well; tsboxd needs a cgroup of its own (systemd Delegate=yes)", own)
	}
	if err := os.Mkdir(filepath.Join(dir, DaemonLeaf), 0o755); err != nil && !os.IsExist(err) {
		return "", fmt.Errorf("cgroup: %w", err)
	}
	if err := os.WriteFile(filepath.Join(dir, DaemonLeaf, "cgroup.procs"), []byte(strconv.Itoa(pid)), 0); err != nil {
		return "", fmt.Errorf("cgroup: moving tsboxd to %s/%s: %w", own, DaemonLeaf, err)
	}
	return own, nil
}

// writable reports whether this process may create child cgroups in dir and move processes into them.
func writable(dir string) bool {
	for _, f := range []string{"cgroup.procs", "cgroup.subtree_control"} {
		fh, err := os.OpenFile(filepath.Join(dir, f), os.O_WRONLY, 0)
		if err != nil {
			return false
		}
		fh.Close()
	}
	return true
}

// Stats are the raw values of a cgroup.
type Stats struct {
	MemoryCurrent int64 // bytes
	MemoryPeak    int64 // bytes; 0 if memory.peak is missing (kernel < 5.19)
	MemoryMax     int64 // bytes; -1 = unlimited
	OOMKills      int
	CPUUsage      time.Duration
	CPUThrottled  time.Duration
	PIDs          int
}

// Read reads the values of the cgroup in dir.
func Read(dir string) (Stats, error) {
	var s Stats
	var err error
	if s.MemoryCurrent, err = readInt(dir, "memory.current"); err != nil {
		return s, err
	}
	if v, err := readInt(dir, "memory.peak"); err == nil {
		s.MemoryPeak = v
	}
	if s.MemoryMax, err = readMax(dir, "memory.max"); err != nil {
		return s, err
	}
	if ev, err := readKV(dir, "memory.events"); err == nil {
		s.OOMKills = int(ev["oom_kill"])
	}
	cpu, err := readKV(dir, "cpu.stat")
	if err != nil {
		return s, err
	}
	s.CPUUsage = time.Duration(cpu["usage_usec"]) * time.Microsecond
	s.CPUThrottled = time.Duration(cpu["throttled_usec"]) * time.Microsecond
	if v, err := readInt(dir, "pids.current"); err == nil {
		s.PIDs = int(v)
	}
	return s, nil
}

// Limits sets memory.max (without swap), cpu.max and pids.max.
func Limits(dir string, memoryBytes int64, cpuCores float64, pids int) error {
	const period = 100_000 // µs
	quota := int64(cpuCores * period)
	writes := []struct{ file, value string }{
		{"memory.max", strconv.FormatInt(memoryBytes, 10)},
		{"memory.swap.max", "0"},
		{"cpu.max", fmt.Sprintf("%d %d", quota, period)},
		{"pids.max", strconv.Itoa(pids)},
	}
	for _, w := range writes {
		if err := os.WriteFile(filepath.Join(dir, w.file), []byte(w.value), 0o644); err != nil {
			if w.file == "memory.swap.max" && errors.Is(err, os.ErrNotExist) {
				continue // kernel without swap accounting
			}
			return fmt.Errorf("cgroup: %s: %w", w.file, err)
		}
	}
	return nil
}

func readInt(dir, file string) (int64, error) {
	b, err := os.ReadFile(filepath.Join(dir, file))
	if err != nil {
		return 0, err
	}
	return strconv.ParseInt(strings.TrimSpace(string(b)), 10, 64)
}

// readMax reads files like memory.max that may contain "max" for unlimited.
func readMax(dir, file string) (int64, error) {
	b, err := os.ReadFile(filepath.Join(dir, file))
	if err != nil {
		return 0, err
	}
	v := strings.TrimSpace(string(b))
	if v == "max" {
		return -1, nil
	}
	return strconv.ParseInt(v, 10, 64)
}

// readKV reads "key value" files like cpu.stat or memory.events.
func readKV(dir, file string) (map[string]int64, error) {
	f, err := os.Open(filepath.Join(dir, file))
	if err != nil {
		return nil, err
	}
	defer f.Close()
	out := map[string]int64{}
	s := bufio.NewScanner(f)
	for s.Scan() {
		k, v, ok := strings.Cut(s.Text(), " ")
		if !ok {
			continue
		}
		if n, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64); err == nil {
			out[k] = n
		}
	}
	return out, s.Err()
}

// Kill ends all processes of the cgroup (cgroup v2, kernel ≥ 5.14). Works even if runsc itself no
// longer responds (spike f).
func Kill(dir string) error {
	return os.WriteFile(filepath.Join(dir, "cgroup.kill"), []byte("1"), 0o644)
}

// SetCPU changes cpu.max of a running cgroup (CPU boost at start, Limits.StartCPU).
func SetCPU(dir string, cpuCores float64) error {
	const period = 100_000 // µs
	v := fmt.Sprintf("%d %d", int64(cpuCores*period), period)
	if err := os.WriteFile(filepath.Join(dir, "cpu.max"), []byte(v), 0o644); err != nil {
		return fmt.Errorf("cgroup: cpu.max: %w", err)
	}
	return nil
}

// OOMKills returns oom_kill from memory.events of dir. The value is hierarchical: it includes the kills in
// all child cgroups, also of children that no longer exist (0 if the file cannot be read).
func OOMKills(dir string) int {
	ev, err := readKV(dir, "memory.events")
	if err != nil {
		return 0
	}
	return int(ev["oom_kill"])
}
