//go:build !linux

// Package reseed refreshes the kernel RNG of a restored box (rtbench snapshots).
package reseed

func Kernel([]byte) {}
