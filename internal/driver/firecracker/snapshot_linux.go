package firecracker

// Snapshots (rtbench): a template VM boots in fcproto.ModeTemplate (runtime in the page cache, /artifacts
// empty, no init, no script) and is paused and written with Firecracker's snapshot API (Full snapshot:
// vm.snap = device and vCPU state, vm.mem = guest memory). A fast start loads both into a new jailed VMM
// (MAP_PRIVATE: the restored guest never writes the file) and sends the real box header with fresh entropy
// (RNDADDENTROPY + RNDRESEEDCRNG in the guest) and the wall clock. Only with the jailer: the snapshot keeps
// the chroot-relative paths of the template (vsock socket, drive).

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/rif223/tsbox/internal/driver"
	"github.com/rif223/tsbox/internal/fcproto"
)

var _ driver.Snapshotter = (*Driver)(nil)

// snapFiles are the files of a snapshot directory the driver needs (besides the engine's manifest).
var snapFiles = []string{"vm.snap", "vm.mem"}

// SnapshotKey: Firecracker, jailer and guest kernel (size and mtime) must be the same.
func (d *Driver) SnapshotKey() string {
	k := "firecracker"
	for _, p := range []string{d.cfg.Firecracker, d.cfg.Jailer, d.cfg.Kernel} {
		k += "|" + p
		if fi, err := os.Stat(p); err == nil {
			k += fmt.Sprintf("|%d|%d", fi.Size(), fi.ModTime().UnixNano())
		}
	}
	return k
}

func (v *vm) apiClient() *http.Client {
	sock := filepath.Join(v.dir, "api.sock")
	return &http.Client{Timeout: 30 * time.Second, Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var dl net.Dialer
			return dl.DialContext(ctx, "unix", sock)
		}}}
}

// api calls the VMM's API (waits for its socket first).
func (v *vm) api(ctx context.Context, method, path string, body any) error {
	sock := filepath.Join(v.dir, "api.sock")
	for i := 0; ; i++ {
		if _, err := os.Stat(sock); err == nil {
			break
		}
		select {
		case <-v.done:
			return fmt.Errorf("firecracker %s: the VMM ended: %v%s", v.id, v.err, v.cons.suffix())
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(2 * time.Millisecond):
		}
		if i > 5000 {
			return errors.New("firecracker: no API socket")
		}
	}
	b, _ := json.Marshal(body)
	req, err := http.NewRequestWithContext(ctx, method, "http://localhost"+path, bytes.NewReader(b))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	res, err := v.apiClient().Do(req)
	if err != nil {
		return fmt.Errorf("firecracker API %s %s: %w", method, path, err)
	}
	defer res.Body.Close()
	if res.StatusCode/100 != 2 {
		msg, _ := io.ReadAll(io.LimitReader(res.Body, 4096))
		return fmt.Errorf("firecracker API %s %s: %s %s", method, path, res.Status, strings.TrimSpace(string(msg)))
	}
	return nil
}

func (v *vm) loadSnapshot(ctx context.Context) error {
	return v.api(ctx, http.MethodPut, "/snapshot/load", map[string]any{
		"snapshot_path": "/vm.snap",
		"mem_backend":   map[string]any{"backend_type": "File", "backend_path": "/vm.mem"},
		"resume_vm":     true,
	})
}

// CreateSnapshot boots the template VM, waits until the guest is ready and writes the snapshot into dir.
func (d *Driver) CreateSnapshot(ctx context.Context, spec driver.Spec, dir string) error {
	if d.cfg.Jailer == "" {
		return errors.New("firecracker snapshots need the jailer (TSBOX_FC_JAILER)")
	}
	if err := spec.Validate(); err != nil {
		return err
	}
	rootfs := d.cfg.RootFS
	if spec.RootFS != "" {
		rootfs = spec.RootFS
	}
	img, err := d.image(ctx, rootfs, spec.Init)
	if err != nil {
		return err
	}
	v, err := d.launch(ctx, vmSpec{
		id: spec.ID, memory: spec.Limits.MemoryBytes + guestOverhead, vcpus: vcpus(spec.Limits.CPUCores),
		cpu: spec.Limits.CPUCores, rootfs: img, oomAdj: spec.OOMScoreAdj, initBin: spec.Init, api: true,
		header: fcproto.Header{Mode: fcproto.ModeTemplate, Hostname: "template", Runtime: spec.Runtime},
	})
	if err != nil {
		return err
	}
	defer func() { v.kill(); <-v.done }()
	_ = v.setup.SetReadDeadline(time.Now().Add(90 * time.Second))
	buf := make([]byte, len(fcproto.TemplateReady))
	if _, err := io.ReadFull(v.setup, buf); err != nil || string(buf) != fcproto.TemplateReady {
		return fmt.Errorf("firecracker snapshot: the template did not get ready: %v%s", err, v.cons.suffix())
	}
	if err := v.api(ctx, http.MethodPatch, "/vm", map[string]any{"state": "Paused"}); err != nil {
		return err
	}
	if err := v.api(ctx, http.MethodPut, "/snapshot/create", map[string]any{
		"snapshot_type": "Full", "snapshot_path": "/vm.snap", "mem_file_path": "/vm.mem"}); err != nil {
		return err
	}
	// The jailed VMMs of later boxes read the files through hard links in their chroots (read-only,
	// MAP_PRIVATE); nobody may write them. The engine keeps the directory root-only and records the hashes.
	for _, name := range snapFiles {
		dst := filepath.Join(dir, name)
		if err := os.Rename(filepath.Join(v.dir, name), dst); err != nil {
			return err
		}
		if err := os.Chown(dst, 0, 0); err != nil {
			return err
		}
		if err := os.Chmod(dst, 0o444); err != nil {
			return err
		}
	}
	return nil
}
