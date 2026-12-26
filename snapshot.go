package tsbox

// Snapshot starts (opt-in per driver: WithSnapshotStart, TSBOX_SNAPSHOT_START,
// tsbox daemon --snapshot-start firecracker). Per driver, image (profile hash), runtime, tsbox
// binary and limits there is one snapshot of a prewarmed box that never ran anything (runtime loaded,
// /artifacts empty); every start of a box with that key restores it instead of booting. If a snapshot cannot
// be made or restored, the box starts cold. Security rules: docs/snapshots.md.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/rif223/tsbox/internal/driver"
)

const maxSnapshots = 8

// WithSnapshotStart enables snapshot starts for the named drivers (firecracker; drivers without
// snapshot support start cold).
func WithSnapshotStart(drivers ...string) Option {
	return func(c *config) {
		c.snapStart = map[string]bool{}
		for _, d := range drivers {
			if d = strings.TrimSpace(d); d != "" {
				c.snapStart[d] = true
			}
		}
	}
}

type snapFile struct {
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
	mtime  int64
	ino    uint64
}

type snapEntry struct {
	key, dir string
	files    map[string]*snapFile
	lastUse  time.Time
	creating chan struct{} // closed when the creation finished
	err      error         // of the creation
	restores uint64
}

type snapState struct {
	mu      sync.Mutex
	entries map[string]*snapEntry
	initSig string // tsbox binary: path|size|mtime → hash
	initSum string
}

// SnapshotInfo describes a snapshot (Engine.Snapshots).
type SnapshotInfo struct {
	Key      string    `json:"key"`
	Dir      string    `json:"dir"`
	Bytes    int64     `json:"bytes"`
	Restores uint64    `json:"restores"`
	LastUse  time.Time `json:"lastUse"`
}

// Snapshots lists the snapshots this engine made or verified.
func (e *Engine) Snapshots() []SnapshotInfo {
	e.snap.mu.Lock()
	defer e.snap.mu.Unlock()
	var out []SnapshotInfo
	for _, en := range e.snap.entries {
		if en.creating != nil || en.err != nil {
			continue
		}
		var n int64
		for _, f := range en.files {
			n += f.Size
		}
		out = append(out, SnapshotInfo{Key: en.key, Dir: en.dir, Bytes: n, Restores: en.restores, LastUse: en.lastUse})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	return out
}

func (e *Engine) snapshotOn(drv string) bool { return e.cfg.snapStart[drv] }

func (e *Engine) snapRoot() string { return filepath.Join(e.cfg.stateDir, "snapshots") }

// initHash is the SHA-256 of the tsbox binary that runs as init (cached by size and mtime).
func (e *Engine) initHash() (string, error) {
	fi, err := os.Stat(e.cfg.init)
	if err != nil {
		return "", err
	}
	sig := fmt.Sprintf("%s|%d|%d", e.cfg.init, fi.Size(), fi.ModTime().UnixNano())
	e.snap.mu.Lock()
	if e.snap.initSig == sig {
		defer e.snap.mu.Unlock()
		return e.snap.initSum, nil
	}
	e.snap.mu.Unlock()
	sum, err := fileSHA256(e.cfg.init)
	if err != nil {
		return "", err
	}
	e.snap.mu.Lock()
	e.snap.initSig, e.snap.initSum = sig, sum
	e.snap.mu.Unlock()
	return sum, nil
}

func fileSHA256(p string) (string, error) {
	f, err := os.Open(p)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// snapshotKey: everything the restored box must have in common with the template.
func (e *Engine) snapshotKey(s driver.Snapshotter, drvName string, spec driver.Spec, phash string) (string, error) {
	ih, err := e.initHash()
	if err != nil {
		return "", err
	}
	k := strings.Join([]string{"v1", drvName, s.SnapshotKey(), spec.RootFS, phash, spec.Runtime, ih,
		fmt.Sprint(spec.Limits.MemoryBytes), fmt.Sprint(spec.Limits.CPUCores), fmt.Sprint(spec.Limits.PIDs),
		fmt.Sprint(spec.OOMScoreAdj)}, "\x00")
	sum := sha256.Sum256([]byte(k))
	return hex.EncodeToString(sum[:16]), nil
}

var errNoSnapshot = errors.New("no snapshot start for this driver")

// snapshotFor returns the snapshot directory for spec, making the snapshot first if needed (one creation
// per key at a time; other starts wait for it).
func (e *Engine) snapshotFor(ctx context.Context, drv driver.Driver, spec driver.Spec, phash string) (string, string, error) {
	s, ok := drv.(driver.Snapshotter)
	if !ok || !e.snapshotOn(drv.Name()) {
		return "", "", errNoSnapshot
	}
	key, err := e.snapshotKey(s, drv.Name(), spec, phash)
	if err != nil {
		return "", "", err
	}
	st := &e.snap
	for {
		st.mu.Lock()
		if st.entries == nil {
			st.entries = map[string]*snapEntry{}
		}
		en := st.entries[key]
		if en != nil && en.creating != nil {
			ch := en.creating
			st.mu.Unlock()
			select {
			case <-ch:
				continue
			case <-ctx.Done():
				return "", "", ctx.Err()
			}
		}
		if en != nil && en.err == nil {
			if err := en.unchanged(); err == nil {
				en.lastUse = time.Now()
				en.restores++
				st.mu.Unlock()
				return en.dir, key, nil
			} else {
				e.cfg.logger.Warn("snapshot changed on disk, making it again", "key", key, "err", err)
			}
		}
		if en != nil && en.err != nil && time.Since(en.lastUse) < time.Minute {
			st.mu.Unlock()
			return "", "", en.err // failed recently: cold starts for a minute
		}
		en = &snapEntry{key: key, dir: filepath.Join(e.snapRoot(), key), creating: make(chan struct{}), lastUse: time.Now()}
		st.entries[key] = en
		st.mu.Unlock()
		err := e.loadOrCreateSnapshot(ctx, s, drv.Name(), spec, en)
		st.mu.Lock()
		en.err = err
		close(en.creating)
		en.creating = nil
		if err == nil {
			en.restores++
			e.pruneSnapshotsLocked()
		}
		st.mu.Unlock()
		if err != nil {
			return "", "", err
		}
		return en.dir, key, nil
	}
}

// unchanged compares size, mtime and inode of every file with the verified state (cheap, before each restore;
// the full hash is checked when the engine first uses a snapshot from disk).
func (en *snapEntry) unchanged() error {
	for name, f := range en.files {
		fi, err := os.Stat(filepath.Join(en.dir, name))
		if err != nil {
			return err
		}
		if fi.Size() != f.Size || fi.ModTime().UnixNano() != f.mtime || inode(fi) != f.ino || fi.Mode().Perm()&0o222 != 0 {
			return fmt.Errorf("%s changed", name)
		}
	}
	return nil
}

func inode(fi os.FileInfo) uint64 {
	if st, ok := fi.Sys().(*syscall.Stat_t); ok {
		return uint64(st.Ino)
	}
	return 0
}

// manifest of a snapshot directory: the SHA-256 of every file.
type snapManifest struct {
	Key     string               `json:"key"`
	Driver  string               `json:"driver"`
	Runtime string               `json:"runtime"`
	Files   map[string]*snapFile `json:"files"`
	Made    time.Time            `json:"made"`
}

func (e *Engine) loadOrCreateSnapshot(ctx context.Context, s driver.Snapshotter, drvName string, spec driver.Spec, en *snapEntry) error {
	if err := os.MkdirAll(e.snapRoot(), 0o700); err != nil {
		return err
	}
	_ = os.Chmod(e.snapRoot(), 0o700)
	if files, err := verifySnapshot(en.dir, en.key); err == nil {
		en.files = files
		return nil
	} else if !errors.Is(err, os.ErrNotExist) {
		e.cfg.logger.Warn("snapshot invalid, making it again", "key", en.key, "err", err)
	}
	_ = os.RemoveAll(en.dir)
	tmp, err := os.MkdirTemp(e.snapRoot(), ".new-"+en.key[:8]+"-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	empty := filepath.Join(tmp, "artifacts")
	img := filepath.Join(tmp, "image")
	if err := os.Mkdir(empty, 0o755); err != nil {
		return err
	}
	if err := os.Mkdir(img, 0o700); err != nil {
		return err
	}
	spec.ID = "tpl-" + en.key[:16]
	spec.ArtifactsDir = empty
	spec.Snapshot = ""
	spec.Stderr = nil
	cctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	t0 := time.Now()
	if err := s.CreateSnapshot(cctx, spec, img); err != nil {
		return err
	}
	files := map[string]*snapFile{}
	err = filepath.Walk(img, func(p string, fi os.FileInfo, err error) error {
		if err != nil || fi.IsDir() {
			return err
		}
		if !fi.Mode().IsRegular() {
			return fmt.Errorf("%s is no regular file", p)
		}
		// no write bit for anyone; read bits as the driver set them (Firecracker: the jailed VMM reads them)
		if err := os.Chmod(p, fi.Mode().Perm()&0o444); err != nil {
			return err
		}
		sum, err := fileSHA256(p)
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(img, p)
		files[rel] = &snapFile{Size: fi.Size(), SHA256: sum}
		return nil
	})
	if err != nil {
		return err
	}
	m, _ := json.MarshalIndent(snapManifest{Key: en.key, Driver: drvName, Runtime: spec.Runtime, Files: files, Made: time.Now().UTC()}, "", "  ")
	if err := os.WriteFile(filepath.Join(img, "snapshot.json"), m, 0o400); err != nil {
		return err
	}
	if err := os.Rename(img, en.dir); err != nil {
		return err
	}
	if en.files, err = verifySnapshot(en.dir, en.key); err != nil {
		return err
	}
	e.cfg.logger.Info("snapshot made", "key", en.key, "took", time.Since(t0).Round(time.Millisecond).String())
	return nil
}

// verifySnapshot checks the manifest and the SHA-256 of every file; it also refuses files with write bits
// and, when the daemon runs as root, files not owned by root.
func verifySnapshot(dir, key string) (map[string]*snapFile, error) {
	b, err := os.ReadFile(filepath.Join(dir, "snapshot.json"))
	if err != nil {
		return nil, err
	}
	var m snapManifest
	if err := json.Unmarshal(b, &m); err != nil || m.Key != key || len(m.Files) == 0 {
		return nil, errors.New("manifest does not match")
	}
	ents, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	if len(ents) != len(m.Files)+1 {
		return nil, errors.New("unexpected files in the snapshot directory")
	}
	for name, f := range m.Files {
		p := filepath.Join(dir, name)
		fi, err := os.Lstat(p)
		if err != nil {
			return nil, err
		}
		if !fi.Mode().IsRegular() || fi.Mode().Perm()&0o222 != 0 || fi.Size() != f.Size {
			return nil, fmt.Errorf("%s: wrong type, mode or size", name)
		}
		if st, ok := fi.Sys().(*syscall.Stat_t); ok && os.Geteuid() == 0 && st.Uid != 0 {
			return nil, fmt.Errorf("%s: not owned by root", name)
		}
		sum, err := fileSHA256(p)
		if err != nil {
			return nil, err
		}
		if sum != f.SHA256 {
			return nil, fmt.Errorf("%s: SHA-256 mismatch", name)
		}
		f.mtime, f.ino = fi.ModTime().UnixNano(), inode(fi)
	}
	return m.Files, nil
}

// snapshotFailed drops a snapshot whose restore failed; the next start makes it again.
func (e *Engine) snapshotFailed(key string, err error) {
	e.cfg.logger.Warn("snapshot start failed, starting cold", "key", key, "err", err)
	e.snap.mu.Lock()
	en := e.snap.entries[key]
	if en != nil && en.creating == nil {
		delete(e.snap.entries, key)
		_ = os.RemoveAll(en.dir)
	}
	e.snap.mu.Unlock()
}

// pruneSnapshotsLocked keeps the maxSnapshots most recently used snapshots.
func (e *Engine) pruneSnapshotsLocked() {
	var list []*snapEntry
	for _, en := range e.snap.entries {
		if en.creating == nil && en.err == nil {
			list = append(list, en)
		}
	}
	if len(list) <= maxSnapshots {
		return
	}
	sort.Slice(list, func(i, j int) bool { return list[i].lastUse.After(list[j].lastUse) })
	for _, en := range list[maxSnapshots:] {
		delete(e.snap.entries, en.key)
		_ = os.RemoveAll(en.dir)
	}
}
