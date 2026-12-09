// Package buildctx moves the build context of a script (its directory) from the client to tsboxd: the
// client packs it with its own rights into a deterministic tar (Pack), tsboxd stores it content-addressed
// (Unpack) and builds from that snapshot. tsboxd therefore never reads a client's files by path; it runs
// as the user tsbox, and box restarts do not depend on the files on disk (docs/rootless-daemon.md).
package buildctx

import (
	"archive/tar"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/rif223/tsbox/internal/fsutil"
)

// Limits of a context: the same as for the directory a Firecracker build receives.
const (
	MaxBytes = 192 << 20 // file content
	MaxFiles = 20000     // files and directories
)

// ErrTooLarge reports a context beyond MaxBytes or MaxFiles.
var ErrTooLarge = fmt.Errorf("the script's directory is too large (at most %d MiB in %d files): tsbox sends the whole directory of the script, so put the script into a directory of its own", MaxBytes>>20, MaxFiles)

var hashRE = regexp.MustCompile(`^[0-9a-f]{64}$`)

// ValidHash reports whether h is a context hash (SHA-256 of the tar, hex).
func ValidHash(h string) bool { return hashRE.MatchString(h) }

// Pack packs the directory dir into a tar that depends only on names, content and the executable bit
// (sorted, no times or owners), and returns it with its SHA-256. Symlinks are followed when they point into
// dir, symlinked directories are not followed (loops), everything else is left out – as the build sandbox
// would see it.
func Pack(dir string) ([]byte, string, error) {
	root, err := filepath.Abs(dir)
	if err != nil {
		return nil, "", err
	}
	realRoot := root
	if r, err := filepath.EvalSymlinks(root); err == nil {
		realRoot = r
	}
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	var size int64
	files := 0
	err = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, p)
		if err != nil || rel == "." {
			return err
		}
		name := filepath.ToSlash(rel)
		info, err := os.Stat(p) // follows symlinks
		if err != nil {
			return nil // dangling symlink
		}
		if d.Type()&fs.ModeSymlink != 0 {
			target, err := filepath.EvalSymlinks(p)
			if err != nil || !fsutil.Within(realRoot, target) || info.IsDir() {
				return nil
			}
		}
		if files++; files > MaxFiles {
			return ErrTooLarge
		}
		switch {
		case info.IsDir():
			return tw.WriteHeader(&tar.Header{Typeflag: tar.TypeDir, Name: name + "/", Mode: 0o755, Format: tar.FormatPAX})
		case info.Mode().IsRegular():
			if size += info.Size(); size > MaxBytes {
				return ErrTooLarge
			}
			mode := int64(0o644)
			if info.Mode()&0o111 != 0 {
				mode = 0o755
			}
			f, err := os.Open(p)
			if err != nil {
				return err
			}
			defer f.Close()
			if err := tw.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: name, Mode: mode, Size: info.Size(), Format: tar.FormatPAX}); err != nil {
				return err
			}
			if n, err := io.Copy(tw, f); err != nil || n != info.Size() {
				return fmt.Errorf("%s changed while it was packed", p)
			}
		}
		return nil
	})
	if err == nil {
		err = tw.Close()
	}
	if err != nil {
		return nil, "", err
	}
	sum := sha256.Sum256(buf.Bytes())
	return buf.Bytes(), hex.EncodeToString(sum[:]), nil
}

// Unpack reads a tar from r, checks that its SHA-256 is hash and stores its content as the directory dst
// (written to a temporary directory next to it first; an existing dst is kept, it has the same content).
// Only directories and regular files with relative names below dst are accepted, within MaxBytes and
// MaxFiles; the files become 0644 or 0755.
func Unpack(r io.Reader, hash, dst string) error {
	if !ValidHash(hash) {
		return errors.New("invalid context hash")
	}
	if _, err := os.Stat(dst); err == nil {
		_, _ = io.Copy(io.Discard, io.LimitReader(r, MaxBytes+MaxFiles*2048))
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	tmp, err := os.MkdirTemp(filepath.Dir(dst), ".upload-")
	if err != nil {
		return err
	}
	ok := false
	defer func() {
		if !ok {
			_ = os.RemoveAll(tmp)
		}
	}()
	if err := os.Chmod(tmp, 0o755); err != nil {
		return err
	}
	h := sha256.New()
	tee := io.TeeReader(r, h)
	tr := tar.NewReader(tee)
	var size int64
	files := 0
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return fmt.Errorf("context: %w", err)
		}
		if files++; files > MaxFiles {
			return ErrTooLarge
		}
		name := path.Clean(hdr.Name)
		if name == "." || path.IsAbs(name) || name == ".." || strings.HasPrefix(name, "../") || strings.Contains(hdr.Name, `\`) {
			return fmt.Errorf("context: invalid name %q", hdr.Name)
		}
		p := filepath.Join(tmp, filepath.FromSlash(name))
		switch hdr.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(p, 0o755); err != nil {
				return err
			}
		case tar.TypeReg:
			if size += hdr.Size; hdr.Size < 0 || size > MaxBytes {
				return ErrTooLarge
			}
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				return err
			}
			mode := os.FileMode(0o644)
			if hdr.Mode&0o111 != 0 {
				mode = 0o755
			}
			f, err := os.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
			if err != nil {
				return fmt.Errorf("context: %w", err)
			}
			_, err = io.Copy(f, tr)
			if cerr := f.Close(); err == nil {
				err = cerr
			}
			if err != nil {
				return fmt.Errorf("context: %w", err)
			}
		default:
			return fmt.Errorf("context: %q is neither a file nor a directory", hdr.Name)
		}
	}
	// The rest of the stream (tar padding) belongs to the hash as well.
	if _, err := io.Copy(io.Discard, io.LimitReader(tee, 1<<20)); err != nil {
		return err
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != hash {
		return fmt.Errorf("context: content does not match its hash (%s)", got)
	}
	if err := os.Rename(tmp, dst); err != nil {
		if _, serr := os.Stat(dst); serr == nil {
			return nil // stored concurrently, same content
		}
		return err
	}
	ok = true
	return nil
}
