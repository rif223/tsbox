package firecracker

// JailUID and JailSlots are the default UIDs of jailed VMMs: the jailer (root) uses JailUID+slot directly,
// "tsbox setup" gives the daemon user these UIDs and GIDs as subordinate IDs for the user-namespace jail.
const (
	JailUID   = 63000
	JailSlots = 1000
)
