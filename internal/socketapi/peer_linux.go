package socketapi

import (
	"golang.org/x/sys/unix"
	"unsafe"
)

func peerUID(fd int) (int, error) {
	cred, err := unix.GetsockoptUcred(fd, unix.SOL_SOCKET, unix.SO_PEERCRED)
	if err != nil {
		return 0, err
	}
	return int(cred.Uid), nil
}

// Linux represents an unnamed address as just sa_family_t. The x/sys
// sockaddr decoder also renders an empty abstract address as "@", so inspect
// the kernel's address length to distinguish it from a socketpair.
func unnamedEnds(fd int) bool {
	for _, op := range []uintptr{unix.SYS_GETSOCKNAME, unix.SYS_GETPEERNAME} {
		var addr unix.RawSockaddrUnix
		length := uint32(unix.SizeofSockaddrUnix)
		_, _, err := unix.Syscall(op, uintptr(fd), uintptr(unsafe.Pointer(&addr)), uintptr(unsafe.Pointer(&length)))
		if err != 0 || addr.Family != unix.AF_UNIX || length != uint32(unsafe.Sizeof(addr.Family)) {
			return false
		}
	}
	return true
}
