package tsbox

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The copy of an artifact in the box directory is what a restore starts from: a damaged copy (empty after a
// power loss) is replaced from the store, a damaged store entry is never copied.
func TestCopyArtifact(t *testing.T) {
	dir := t.TempDir()
	content := []byte("console.log(1);\n")
	sum := sha256.Sum256(content)
	sha := hex.EncodeToString(sum[:])
	src := filepath.Join(dir, "store.js")
	if err := os.WriteFile(src, content, 0o444); err != nil {
		t.Fatal(err)
	}
	adir := filepath.Join(dir, "box")
	if err := os.Mkdir(adir, 0o755); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(adir, sha+".js")
	if err := os.WriteFile(dst, nil, 0o444); err != nil { // left empty by a power loss
		t.Fatal(err)
	}
	got, err := copyArtifact(src, sha, adir)
	if err != nil || got != dst {
		t.Fatalf("copy: %q %v", got, err)
	}
	if b, _ := os.ReadFile(dst); string(b) != string(content) {
		t.Fatalf("damaged copy not replaced: %q", b)
	}
	if _, err := copyArtifact(src, sha, adir); err != nil { // intact copy: kept
		t.Fatal(err)
	}
	if err := os.Chmod(src, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(src, content[:3], 0o444); err != nil {
		t.Fatal(err)
	}
	if _, err := copyArtifact(src, sha, filepath.Join(dir, "box")); err == nil || !strings.Contains(err.Error(), "damaged") {
		t.Fatalf("damaged store entry copied: %v", err)
	}
}

// End to end: store entry and box copy are both empty (power loss right after the first start); the next
// start of the box must build again and run.
func TestRestartAfterPowerLoss(t *testing.T) {
	state, err := os.MkdirTemp("", "tsbox-crash-")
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
		_ = e.Close(context.Background())
	}
	run("first start")
	n := 0
	_ = filepath.WalkDir(state, func(p string, d os.DirEntry, err error) error {
		if err == nil && d.Type().IsRegular() && strings.HasSuffix(p, ".js") &&
			(strings.Contains(p, string(filepath.Separator)+"sha256"+string(filepath.Separator)) || strings.Contains(p, string(filepath.Separator)+"artifacts"+string(filepath.Separator))) {
			_ = os.Chmod(p, 0o644)
			if os.WriteFile(p, nil, 0o444) == nil {
				n++
			}
		}
		return nil
	})
	if n < 2 {
		t.Fatalf("emptied %d artifact files, want store entry and box copy", n)
	}
	run("start after the power loss")
}
