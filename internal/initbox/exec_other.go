//go:build !linux

package initbox

import (
	"fmt"
	"os"
)

// ExecMain exists only on Linux (UID mode in gVisor).
func ExecMain([]string) int {
	fmt.Fprintln(os.Stderr, "tsbox __exec: Linux only")
	return 2
}

// OOMExecMain exists only on Linux (gVisor driver).
func OOMExecMain([]string) int {
	fmt.Fprintln(os.Stderr, "tsbox __oomexec: Linux only")
	return 2
}

// FCJailMain exists only on Linux (Firecracker driver without root).
func FCJailMain([]string) int {
	fmt.Fprintln(os.Stderr, "tsbox __fcjail: Linux only")
	return 2
}
