//go:build !linux

package gvisor

import (
	"errors"
	"os/exec"
)

func (d *Driver) rootlessCgroup(*exec.Cmd, string, int64, float64, int) (func(), error) {
	if !d.cfg.rootless {
		return func() {}, nil
	}
	return nil, errors.New("gvisor: Linux only")
}
