package socketapi

import "golang.org/x/sys/unix"

func peerUID(fd int) (int, error) {
	cred, err := unix.GetsockoptXucred(fd, unix.SOL_LOCAL, unix.LOCAL_PEERCRED)
	if err != nil {
		return 0, err
	}
	return int(cred.Uid), nil
}

func unnamedEnds(fd int) bool {
	own, ownErr := unix.Getsockname(fd)
	peer, peerErr := unix.Getpeername(fd)
	return ownErr == nil && peerErr == nil && unnamedUnix(own) && unnamedUnix(peer)
}

func unnamedUnix(addr unix.Sockaddr) bool {
	local, ok := addr.(*unix.SockaddrUnix)
	return ok && local.Name == ""
}
