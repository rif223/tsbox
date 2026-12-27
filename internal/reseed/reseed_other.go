//go:build !linux

// Package reseed refreshes the kernel RNG of a restored box .
package reseed

func Kernel([]byte) {}
