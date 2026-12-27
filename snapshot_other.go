//go:build !unix

package tsbox

import "os"

// Snapshot starts need Firecracker (Linux); elsewhere the checks only see size, time and mode.
func inode(os.FileInfo) uint64 { return 0 }

func fileOwner(os.FileInfo) (uint32, bool) { return 0, false }
