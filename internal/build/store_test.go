package build

import (
	"os"
	"path/filepath"
	"testing"
)

// After a power loss an entry of the store can be empty or partial (renamed before its data reached the
// disk). Store must not hand it out as a hit but replace it.
func TestStoreReplacesDamagedEntry(t *testing.T) {
	dir := t.TempDir()
	content := []byte("export const x = 1;\n")
	a, err := Store(dir, content)
	if err != nil {
		t.Fatal(err)
	}
	for _, damaged := range [][]byte{nil, content[:5]} {
		if err := os.Chmod(a.Path, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(a.Path, damaged, 0o444); err != nil {
			t.Fatal(err)
		}
		b, err := Store(dir, content)
		if err != nil {
			t.Fatal(err)
		}
		got, err := os.ReadFile(b.Path)
		if err != nil || string(got) != string(content) {
			t.Fatalf("store entry after %d damaged bytes: %q %v", len(damaged), got, err)
		}
	}
	ents, _ := os.ReadDir(filepath.Join(dir, "sha256"))
	if len(ents) != 1 {
		t.Fatalf("store holds %d files, want 1 (no temporary leftovers)", len(ents))
	}
}
