package tsbox

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/rif223/tsbox/internal/driver"
)

// fakeSnapDriver writes two files as its "snapshot".
type fakeSnapDriver struct {
	driver.Driver
	made int
}

func (f *fakeSnapDriver) Name() string        { return "firecracker" }
func (f *fakeSnapDriver) SnapshotKey() string { return "fake" }
func (f *fakeSnapDriver) CreateSnapshot(_ context.Context, spec driver.Spec, dir string) error {
	f.made++
	if ents, _ := os.ReadDir(spec.ArtifactsDir); len(ents) != 0 {
		return os.ErrExist
	}
	if !strings.HasPrefix(spec.ID, "tpl-") {
		return os.ErrInvalid
	}
	if err := os.WriteFile(filepath.Join(dir, "a.img"), []byte("state"), 0o400); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, "b.img"), []byte("pages"), 0o444)
}

func snapEngine(t *testing.T) (*Engine, *fakeSnapDriver) {
	dir := t.TempDir()
	init := filepath.Join(dir, "tsbox")
	if err := os.WriteFile(init, []byte("binary"), 0o755); err != nil {
		t.Fatal(err)
	}
	e := &Engine{}
	e.cfg.stateDir, e.cfg.init = dir, init
	e.cfg.snapStart = map[string]bool{"firecracker": true}
	e.cfg.logger = discardLogger()
	return e, &fakeSnapDriver{}
}

func TestSnapshotCreateAndReuse(t *testing.T) {
	e, d := snapEngine(t)
	spec := driver.Spec{ID: "box", Runtime: "v8", Limits: driver.Limits{MemoryBytes: 256 << 20, CPUCores: 1, PIDs: 64}}
	dir, key, err := e.snapshotFor(context.Background(), d, spec, "phash")
	if err != nil {
		t.Fatal(err)
	}
	if d.made != 1 || filepath.Base(dir) != key {
		t.Fatalf("made %d dir %s key %s", d.made, dir, key)
	}
	fi, _ := os.Stat(e.snapRoot())
	if runtime.GOOS != "windows" && fi.Mode().Perm() != 0o700 { // Windows has no Unix modes
		t.Fatalf("snapshot root mode %v", fi.Mode())
	}
	if _, _, err := e.snapshotFor(context.Background(), d, spec, "phash"); err != nil || d.made != 1 {
		t.Fatalf("second use: %v, made %d", err, d.made)
	}
	// another runtime, other limits, another image: other snapshots
	for _, s := range []driver.Spec{{Runtime: "quickjs", Limits: spec.Limits}, {Runtime: "v8", Limits: driver.Limits{MemoryBytes: 512 << 20, CPUCores: 1, PIDs: 64}}} {
		if _, k, err := e.snapshotFor(context.Background(), d, s, "phash"); err != nil || k == key {
			t.Fatalf("spec %+v: key %s err %v", s, k, err)
		}
	}
	if _, k, _ := e.snapshotFor(context.Background(), d, spec, "other-image"); k == key {
		t.Fatal("image not in the key")
	}
	// a new tsbox binary changes the key
	time.Sleep(10 * time.Millisecond)
	_ = os.WriteFile(e.cfg.init, []byte("binary2"), 0o755)
	if _, k, _ := e.snapshotFor(context.Background(), d, spec, "phash"); k == key {
		t.Fatal("init binary not in the key")
	}
	// a changed file is noticed before the next restore
	_ = os.Chmod(filepath.Join(dir, "b.img"), 0o644)
	if err := e.snap.entries[key].unchanged(); err == nil {
		t.Fatal("write bit not noticed")
	}
}

func TestSnapshotVerify(t *testing.T) {
	e, d := snapEngine(t)
	spec := driver.Spec{Runtime: "v8", Limits: driver.Limits{MemoryBytes: 256 << 20, CPUCores: 1, PIDs: 64}}
	dir, key, err := e.snapshotFor(context.Background(), d, spec, "p")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := verifySnapshot(dir, key); err != nil {
		t.Fatalf("fresh snapshot: %v", err)
	}
	if _, err := verifySnapshot(dir, "otherkey"); err == nil {
		t.Fatal("wrong key accepted")
	}
	f := filepath.Join(dir, "a.img")
	_ = os.Chmod(f, 0o600)
	_ = os.WriteFile(f, []byte("STATE"), 0o600) // same size, other content
	_ = os.Chmod(f, 0o400)
	if _, err := verifySnapshot(dir, key); err == nil || !strings.Contains(err.Error(), "SHA-256") {
		t.Fatalf("changed content: %v", err)
	}
	_ = os.Chmod(f, 0o600)
	_ = os.WriteFile(f, []byte("state"), 0o600)
	_ = os.Chmod(f, 0o400)
	_ = os.WriteFile(filepath.Join(dir, "extra"), nil, 0o400)
	if _, err := verifySnapshot(dir, key); err == nil {
		t.Fatal("extra file accepted")
	}
	_ = os.Remove(filepath.Join(dir, "extra"))
	var m snapManifest
	b, _ := os.ReadFile(filepath.Join(dir, "snapshot.json"))
	_ = json.Unmarshal(b, &m)
	if len(m.Files) != 2 || m.Files["a.img"].SHA256 == "" {
		t.Fatalf("manifest %s", b)
	}
	// a new engine (daemon restart) verifies the hashes and reuses the snapshot
	e2, d2 := snapEngine(t)
	e2.cfg.stateDir, e2.cfg.init = e.cfg.stateDir, e.cfg.init
	if _, k, err := e2.snapshotFor(context.Background(), d2, spec, "p"); err != nil || k != key || d2.made != 0 {
		t.Fatalf("reuse after restart: %v made %d", err, d2.made)
	}
}

func TestSnapshotPrune(t *testing.T) {
	e, d := snapEngine(t)
	for i := 0; i < maxSnapshots+3; i++ {
		spec := driver.Spec{Runtime: "v8", Limits: driver.Limits{MemoryBytes: int64(64+i) << 20, CPUCores: 1, PIDs: 64}}
		if _, _, err := e.snapshotFor(context.Background(), d, spec, "p"); err != nil {
			t.Fatal(err)
		}
	}
	ents, _ := os.ReadDir(e.snapRoot())
	if len(ents) != maxSnapshots || len(e.Snapshots()) != maxSnapshots {
		t.Fatalf("%d directories, %d listed", len(ents), len(e.Snapshots()))
	}
}

func TestSnapshotOff(t *testing.T) {
	e, d := snapEngine(t)
	e.cfg.snapStart = nil
	if _, _, err := e.snapshotFor(context.Background(), d, driver.Spec{}, "p"); err != errNoSnapshot {
		t.Fatalf("off: %v", err)
	}
}

func discardLogger() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }
