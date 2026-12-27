package fsutil

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
)

// WriteFileDurable writes data to path so that a crash or power loss leaves either the old or the new
// content, never an empty or partial file: temporary file in the same directory, fsync, rename, fsync of
// the directory. An existing (also write-protected) file is replaced.
func WriteFileDurable(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	_, werr := tmp.Write(data)
	serr := tmp.Sync()
	cerr := tmp.Close()
	if werr != nil || serr != nil || cerr != nil {
		os.Remove(name)
		return fmt.Errorf("writing %s: %v %v %v", path, werr, serr, cerr)
	}
	if err := os.Chmod(name, perm); err != nil {
		os.Remove(name)
		return err
	}
	if runtime.GOOS == "windows" {
		_ = os.Chmod(path, 0o644) // Windows does not rename onto a read-only file
	}
	if err := Rename(name, path); err != nil {
		os.Remove(name)
		return err
	}
	return SyncDir(dir)
}

// SyncDir makes the directory entries of dir durable (a no-op on Windows, which cannot sync directories).
func SyncDir(dir string) error {
	if runtime.GOOS == "windows" {
		return nil
	}
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}
