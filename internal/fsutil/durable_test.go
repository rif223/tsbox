package fsutil

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestWriteFileDurable(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "a.js")
	if err := WriteFileDurable(p, []byte("one"), 0o444); err != nil {
		t.Fatal(err)
	}
	// replaces a write-protected file, e.g. an empty one left by a power loss
	if err := os.WriteFile(filepath.Join(dir, "b.js"), nil, 0o444); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"a.js", "b.js"} {
		if err := WriteFileDurable(filepath.Join(dir, name), []byte("two"), 0o444); err != nil {
			t.Fatal(err)
		}
		got, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil || !bytes.Equal(got, []byte("two")) {
			t.Fatalf("%s: %q %v", name, got, err)
		}
	}
	ents, _ := os.ReadDir(dir)
	if len(ents) != 2 {
		t.Fatalf("leftover temporary files: %v", ents)
	}
	if st, _ := os.Stat(p); st.Mode().Perm()&0o222 != 0 {
		t.Fatalf("mode %v, want write-protected", st.Mode())
	}
}
