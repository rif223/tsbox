//go:build !linux

package main

type stepFunc func(desc string, cmd ...string) error

// The system daemon and its user exist only on Linux.
func setupDaemonUser(stepFunc, bool, string) error { return nil }
func prepareState(stepFunc, bool, string) error    { return nil }
func daemonUserProblems(string) []string           { return nil }
func noteUploads()                                 {}
