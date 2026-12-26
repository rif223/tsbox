package tsbox

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/rif223/tsbox/internal/build"
)

// A box must come back after a restart although the store pruned its artifact: every box keeps its own copy,
// and a missing store entry only means a rebuild. The engine prunes right after its first build, between the
// bundle and the copy into the box directory, which is the path a restore takes.
func TestRestoreAfterPrune(t *testing.T) {
	// not t.TempDir: runsc leaves a mount point (null-netns) that only goes away with the sandbox
	state, err := os.MkdirTemp("", "tsbox-prune-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(state) })
	spec := one(t, "scripts/restore.ts", nil)
	run := func(what string) {
		t.Helper()
		e, _ := newEngine(t, WithStateDir(state))
		if ex := lastExit(t, runToEnd(t, e, spec, time.Minute)); ex.Reason != ReasonExit || ex.Code != 0 {
			t.Fatalf("%s: %+v", what, ex)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		_ = e.Remove(ctx, spec.Name, true)
		_ = e.Close(ctx)
	}
	store := filepath.Join(state, "artifacts")
	age := func() int {
		n, old := 0, time.Now().Add(-8*24*time.Hour)
		_ = filepath.WalkDir(store, func(p string, d fs.DirEntry, err error) error {
			if err == nil && d.Type().IsRegular() && os.Chtimes(p, old, old) == nil {
				n++
			}
			return nil
		})
		return n
	}
	run("first start")
	if age() == 0 {
		t.Fatal("no store entries")
	}
	run("start after the store entries aged past PruneAge") // the cache hit is touched, others pruned
	age()
	if n := build.Prune(store, build.PruneAge); n == 0 {
		t.Fatal("prune removed nothing")
	}
	run("start after prune (rebuild)")
	if err := os.RemoveAll(filepath.Join(store, "sha256")); err != nil {
		t.Fatal(err)
	}
	run("start with the artifacts gone from the store")
}

// The cleanup of the store waits for builds that still have to copy their artifact: it used to run right after
// the first build of a daemon start, while the other restored boxes were between their bundle (a cache hit
// on an old store entry) and the copy, and removed the entry under them.
func TestPruneWaitsForBuilds(t *testing.T) {
	state, err := os.MkdirTemp("", "tsbox-prune-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(state) })
	e, _ := newEngine(t, WithStateDir(state))
	store := filepath.Join(state, "artifacts")
	pruned := make(chan int, 1)
	testAfterBundle = func(e *Engine) {
		testAfterBundle = nil
		go func() { pruned <- e.prune(store, 0) }() // another box's cleanup, everything counts as old
		select {
		case n := <-pruned:
			t.Errorf("the cleanup ran during a build (removed %d)", n)
			pruned <- n
		case <-time.After(300 * time.Millisecond):
		}
	}
	t.Cleanup(func() { testAfterBundle = nil })
	spec := one(t, "scripts/restore.ts", nil)
	if ex := lastExit(t, runToEnd(t, e, spec, time.Minute)); ex.Reason != ReasonExit || ex.Code != 0 {
		t.Fatalf("box: %+v", ex)
	}
	select {
	case n := <-pruned:
		if n == 0 {
			t.Error("the cleanup removed nothing after the build")
		}
	case <-time.After(30 * time.Second):
		t.Fatal("the cleanup never ran")
	}
}
