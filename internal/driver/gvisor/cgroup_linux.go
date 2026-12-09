package gvisor

import (
	"os"
	"os/exec"
	"syscall"

	"github.com/rif223/tsbox/internal/driver/cgroup"
)

// rootlessCgroup: rootless runsc ignores cgroupsPath, so the daemon creates the sandbox's cgroup in its
// delegated subtree itself, sets the limits and starts runsc into it; sentry, gofer and the systrap stubs
// inherit it. done closes the handle after cmd.Start. Without rootless it does nothing (runsc creates the
// cgroup from the OCI spec).
func (d *Driver) rootlessCgroup(cmd *exec.Cmd, dir string, memoryBytes int64, cpuCores float64, pids int) (done func(), err error) {
	if !d.cfg.rootless {
		return func() {}, nil
	}
	var f *os.File
	if f, err = cgroup.Create(dir, memoryBytes, cpuCores, pids); err != nil {
		return nil, err
	}
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.UseCgroupFD, cmd.SysProcAttr.CgroupFD = true, int(f.Fd())
	return func() { f.Close() }, nil
}
