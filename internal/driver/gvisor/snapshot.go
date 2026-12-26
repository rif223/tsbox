package gvisor

// Snapshots (rtbench): runsc checkpoint of a template box whose init waits before serving (runtime loaded,
// /artifacts empty, no script ever ran), runsc restore for every fast start. A restore starts a new sentry
// process: its RNG (host getrandom) and the layout of processes started afterwards are fresh; the bundle of
// the restored box brings its own artifacts mount, cgroup and limits.

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"github.com/rif223/tsbox/internal/driver"
	"github.com/rif223/tsbox/internal/proto"
)

var _ driver.Snapshotter = (*Driver)(nil)

// SnapshotKey: the platform and the runsc binary (size and mtime) decide whether an image fits.
func (d *Driver) SnapshotKey() string {
	k := "gvisor|" + d.cfg.Platform + "|" + d.cfg.Runsc
	if fi, err := os.Stat(d.cfg.Runsc); err == nil {
		k += fmt.Sprintf("|%d|%d", fi.Size(), fi.ModTime().UnixNano())
	}
	return k
}

func sendResume(w io.Writer) error {
	ent := make([]byte, 64)
	if _, err := rand.Read(ent); err != nil {
		return err
	}
	b, err := proto.Encode(&proto.Frame{T: proto.TResume, P: proto.Raw(proto.Resume{Entropy: ent})})
	if err != nil {
		return err
	}
	_, err = w.Write(b)
	return err
}

// CreateSnapshot boots the template, waits for its hello and checkpoints it into dir (the box ends).
func (d *Driver) CreateSnapshot(ctx context.Context, spec driver.Spec, dir string) error {
	spec.SnapshotTemplate, spec.Snapshot = true, ""
	if ents, err := os.ReadDir(spec.ArtifactsDir); err != nil || len(ents) > 0 {
		return errors.New("gvisor snapshot: the template needs an empty artifacts directory")
	}
	b, err := d.Start(ctx, spec)
	if err != nil {
		return err
	}
	defer b.Close()
	hello := make(chan error, 1)
	go func() {
		f, err := proto.Read(b.Stdout())
		var h proto.Hello
		if err == nil && (f.T != proto.THello || proto.Payload(f, &h) != nil || !h.Template) {
			err = fmt.Errorf("unexpected frame %q from the template", f.T)
		}
		hello <- err
	}()
	select {
	case err = <-hello:
	case <-time.After(60 * time.Second):
		err = errors.New("the template does not report in")
	case <-ctx.Done():
		err = ctx.Err()
	}
	if err != nil {
		_ = b.Kill()
		return fmt.Errorf("gvisor snapshot: %w", err)
	}
	out, err := exec.CommandContext(ctx, d.cfg.Runsc, append(d.globalFlags(), "checkpoint", "--image-path", dir, spec.ID)...).CombinedOutput()
	if err != nil {
		_ = b.Kill()
		return fmt.Errorf("gvisor snapshot: runsc checkpoint: %v: %s", err, out)
	}
	select {
	case <-b.Done():
	case <-time.After(30 * time.Second):
		_ = b.Kill()
	}
	// only root reads the image (runsc restores as root); the engine records the hashes
	ents, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, en := range ents {
		if err := os.Chmod(filepath.Join(dir, en.Name()), 0o400); err != nil {
			return err
		}
	}
	return nil
}

// Stdout is the channel from init (after a restore with the hello that resume read in front).
func (b *box) Stdout() io.Reader {
	if b.stdout != nil {
		return b.stdout
	}
	return b.Process.Stdout()
}

// resume sends resume to the restored init and waits for its hello.
func (b *box) resume(ctx context.Context) error {
	if err := sendResume(b.Process.Stdin()); err != nil {
		return err
	}
	type res struct {
		raw []byte
		err error
	}
	ch := make(chan res, 1)
	go func() {
		f, err := proto.Read(b.Process.Stdout())
		if err != nil {
			ch <- res{nil, err}
			return
		}
		if f.T != proto.THello {
			ch <- res{nil, fmt.Errorf("unexpected frame %q", f.T)}
			return
		}
		raw, err := proto.Encode(f)
		ch <- res{raw, err}
	}()
	select {
	case r := <-ch:
		if r.err != nil {
			return r.err
		}
		b.stdout = io.MultiReader(bytes.NewReader(r.raw), b.Process.Stdout())
		return nil
	case <-b.Done():
		return fmt.Errorf("runsc restore ended: %v", b.Process.Err())
	case <-time.After(30 * time.Second):
		return errors.New("no hello after restore")
	case <-ctx.Done():
		return ctx.Err()
	}
}
