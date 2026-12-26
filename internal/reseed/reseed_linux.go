// Package reseed refreshes the kernel RNG of a restored box (rtbench snapshots).
package reseed

import (
	"os"
	"unsafe"

	"golang.org/x/sys/unix"
)

// Kernel mixes the host's fresh entropy into the kernel's pool and forces a reseed of its CRNG (rtbench,
// after a restore). Under Firecracker the guest kernel would otherwise continue with the RNG state of the
// snapshot in every restored box; under gVisor /dev/urandom comes from the host anyway (the write is then
// ignored). Processes started afterwards (all scripts) get fresh randomness and ASLR.
func Kernel(entropy []byte) {
	if len(entropy) == 0 {
		return
	}
	f, err := os.OpenFile("/dev/urandom", os.O_WRONLY, 0)
	if err != nil {
		return
	}
	defer f.Close()
	// struct rand_pool_info { int entropy_count; int buf_size; __u32 buf[]; }
	buf := make([]byte, 8+len(entropy))
	*(*int32)(unsafe.Pointer(&buf[0])) = int32(len(entropy) * 8)
	*(*int32)(unsafe.Pointer(&buf[4])) = int32(len(entropy))
	copy(buf[8:], entropy)
	if _, _, e := unix.Syscall(unix.SYS_IOCTL, f.Fd(), unix.RNDADDENTROPY, uintptr(unsafe.Pointer(&buf[0]))); e != 0 {
		_, _ = f.Write(entropy) // without CAP_SYS_ADMIN: mixed in, not credited
	}
	_, _, _ = unix.Syscall(unix.SYS_IOCTL, f.Fd(), unix.RNDRESEEDCRNG, 0)
}
