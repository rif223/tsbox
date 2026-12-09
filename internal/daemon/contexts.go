package daemon

import (
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/rif223/tsbox"
	"github.com/rif223/tsbox/client"
	"github.com/rif223/tsbox/internal/buildctx"
)

// Build contexts: the client uploads the directory of a script (package buildctx), content-addressed, and
// tsboxd builds from <state>/contexts/<hash>. The system daemon reads no script by path (it runs as the
// user tsbox, docs/rootless-daemon.md); restarts build from the snapshot.

// contextGrace keeps an unreferenced context this long: between upload and create, or after a HEAD found it.
const contextGrace = 15 * time.Minute

func (d *Daemon) contextDir(hash string) string { return tsbox.ContextDir(d.cfg.StateDir, hash) }

func (d *Daemon) hContextHead(w http.ResponseWriter, r *http.Request) {
	h := r.PathValue("hash")
	if !buildctx.ValidHash(h) {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	dir := d.contextDir(h)
	if _, err := os.Stat(dir); err != nil {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	now := time.Now()
	_ = os.Chtimes(dir, now, now) // used again: not pruned before the create that follows
	w.WriteHeader(http.StatusOK)
}

func (d *Daemon) hContextPut(w http.ResponseWriter, r *http.Request) {
	h := r.PathValue("hash")
	if !buildctx.ValidHash(h) {
		writeErr(w, &client.Error{Status: 400, Code: "invalid", Message: "invalid context hash"})
		return
	}
	// Content plus tar headers (512 bytes each, PAX records) and padding.
	body := http.MaxBytesReader(w, r.Body, buildctx.MaxBytes+buildctx.MaxFiles*4096)
	if err := buildctx.Unpack(body, h, d.contextDir(h)); err != nil {
		var mbe *http.MaxBytesError
		if errors.As(err, &mbe) || errors.Is(err, buildctx.ErrTooLarge) {
			writeErr(w, &client.Error{Status: 413, Code: "too_large", Message: buildctx.ErrTooLarge.Error()})
			return
		}
		writeErr(w, &client.Error{Status: 400, Code: "invalid", Message: err.Error()})
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// requireContexts: the system daemon takes no new script that it would have to read by path.
func (d *Daemon) requireContexts(spec tsbox.BoxSpec) error {
	if !d.cfg.System {
		return nil
	}
	for _, sc := range spec.Scripts {
		if sc.Entry != "" && sc.Context == "" {
			return &client.Error{Status: 400, Code: "invalid", Message: fmt.Sprintf(
				"script %q: the system daemon reads no script by path; a current tsbox CLI uploads the script's directory (update the CLI, or the client.UploadContexts of the Go client)", sc.Name)}
		}
	}
	return nil
}

// pruneContexts removes the contexts no box refers to any more (after contextGrace).
func (d *Daemon) pruneContexts() {
	dir := filepath.Join(d.cfg.StateDir, "contexts")
	ents, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	used := map[string]bool{}
	d.mu.Lock()
	for _, r := range d.recs {
		r.mu.Lock()
		for _, sc := range r.spec.Scripts {
			used[sc.Context] = true
		}
		r.mu.Unlock()
	}
	d.mu.Unlock()
	for _, e := range ents {
		if used[e.Name()] {
			continue
		}
		if info, err := e.Info(); err == nil && time.Since(info.ModTime()) > contextGrace {
			_ = os.RemoveAll(filepath.Join(dir, e.Name()))
		}
	}
}
