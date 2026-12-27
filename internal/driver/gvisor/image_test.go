package gvisor

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/rif223/tsbox/internal/profile"
)

// The image of a box needs a runtime list or Deno, not Deno in any case: images have no Deno by default.
func TestCheckImage(t *testing.T) {
	for _, c := range []struct {
		file string
		ok   bool
	}{{profile.RuntimeList, true}, {profile.Deno, true}, {"etc/hostname", false}} {
		dir := t.TempDir()
		for _, m := range MountPoints {
			if err := os.MkdirAll(filepath.Join(dir, m), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		f := filepath.Join(dir, c.file)
		if err := os.MkdirAll(filepath.Dir(f), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(f, nil, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := checkImage(dir); (err == nil) != c.ok {
			t.Errorf("image with %s: %v, want ok=%v", c.file, err, c.ok)
		}
	}
}
