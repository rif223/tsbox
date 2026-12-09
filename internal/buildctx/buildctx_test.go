package buildctx

import (
	"archive/tar"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func write(t *testing.T, p, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestPackUnpack(t *testing.T) {
	src := t.TempDir()
	write(t, filepath.Join(src, "main.ts"), "import './lib/a.ts';\n")
	write(t, filepath.Join(src, "lib", "a.ts"), "export const a = 1;\n")
	outside := filepath.Join(t.TempDir(), "secret.txt")
	write(t, outside, "secret")
	if runtime.GOOS != "windows" {
		if err := os.Symlink(outside, filepath.Join(src, "leak.txt")); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Join(src, "lib", "a.ts"), filepath.Join(src, "alias.ts")); err != nil {
			t.Fatal(err)
		}
	}
	b, h, err := Pack(src)
	if err != nil {
		t.Fatal(err)
	}
	// Deterministic: other times give the same hash.
	_ = os.Chtimes(filepath.Join(src, "main.ts"), time.Now().Add(time.Hour), time.Now().Add(time.Hour))
	if _, h2, _ := Pack(src); h2 != h {
		t.Fatalf("hash changed with the mtime: %s vs %s", h, h2)
	}
	dst := filepath.Join(t.TempDir(), "contexts", h)
	if err := Unpack(bytes.NewReader(b), h, dst); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(filepath.Join(dst, "lib", "a.ts")); string(got) != "export const a = 1;\n" {
		t.Fatalf("lib/a.ts = %q", got)
	}
	if _, err := os.Stat(filepath.Join(dst, "leak.txt")); err == nil {
		t.Fatal("a symlink pointing outside the directory was packed")
	}
	if runtime.GOOS != "windows" {
		if got, _ := os.ReadFile(filepath.Join(dst, "alias.ts")); string(got) != "export const a = 1;\n" {
			t.Fatalf("alias.ts (symlink inside) = %q", got)
		}
		if st, _ := os.Stat(filepath.Join(dst, "main.ts")); st.Mode().Perm() != 0o644 {
			t.Fatalf("mode %v, want 0644 (readable in the sandbox)", st.Mode().Perm())
		}
	}
	// A second upload of the same context keeps the existing one.
	if err := Unpack(bytes.NewReader(b), h, dst); err != nil {
		t.Fatal(err)
	}
}

func TestUnpackRejects(t *testing.T) {
	mk := func(hdrs ...*tar.Header) ([]byte, string) {
		var buf bytes.Buffer
		tw := tar.NewWriter(&buf)
		for _, h := range hdrs {
			_ = tw.WriteHeader(h)
			if h.Size > 0 {
				_, _ = tw.Write(make([]byte, h.Size))
			}
		}
		_ = tw.Close()
		s := sha256.Sum256(buf.Bytes())
		return buf.Bytes(), hex.EncodeToString(s[:])
	}
	cases := map[string][]*tar.Header{
		"traversal": {{Typeflag: tar.TypeReg, Name: "../evil.ts", Size: 1, Mode: 0o644}},
		"absolute":  {{Typeflag: tar.TypeReg, Name: "/etc/evil", Size: 1, Mode: 0o644}},
		"symlink":   {{Typeflag: tar.TypeSymlink, Name: "x", Linkname: "/etc/shadow"}},
		"device":    {{Typeflag: tar.TypeChar, Name: "kvm", Devmajor: 10, Devminor: 232}},
	}
	for name, hdrs := range cases {
		b, h := mk(hdrs...)
		root := t.TempDir()
		if err := Unpack(bytes.NewReader(b), h, filepath.Join(root, "c", h)); err == nil {
			t.Errorf("%s: accepted", name)
		}
		if ents, _ := os.ReadDir(filepath.Join(root, "c")); len(ents) != 0 {
			t.Errorf("%s: left %d entries", name, len(ents))
		}
	}
	b, _ := mk(&tar.Header{Typeflag: tar.TypeReg, Name: "a.ts", Size: 3, Mode: 0o644})
	wrong := hex.EncodeToString(make([]byte, 32))
	if err := Unpack(bytes.NewReader(b), wrong, filepath.Join(t.TempDir(), wrong)); err == nil {
		t.Error("content with a different hash was accepted")
	}
	if err := Unpack(bytes.NewReader(b), "../x", filepath.Join(t.TempDir(), "x")); err == nil {
		t.Error("invalid hash accepted")
	}
}
