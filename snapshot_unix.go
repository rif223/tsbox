//go:build unix

package tsbox

import (
	"os"
	"syscall"
)

// inode of a file (0 if unknown): part of the change check of a snapshot directory.
func inode(fi os.FileInfo) uint64 {
	if st, ok := fi.Sys().(*syscall.Stat_t); ok {
		return uint64(st.Ino)
	}
	return 0
}

// fileOwner returns the owner of a file, if the system has one.
func fileOwner(fi os.FileInfo) (uint32, bool) {
	if st, ok := fi.Sys().(*syscall.Stat_t); ok {
		return st.Uid, true
	}
	return 0, false
}
