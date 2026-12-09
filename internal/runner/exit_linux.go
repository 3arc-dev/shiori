package runner

import (
	"golang.org/x/sys/unix"
	"time"
)

func watchExit(pid int) (<-chan error, error) {
	done := make(chan error, 1)
	go func() {
		for {
			err := unix.Waitid(unix.P_PID, pid, nil, unix.WEXITED|unix.WNOWAIT, nil)
			if err != unix.EINTR {
				done <- err
				return
			}
		}
	}()
	return done, nil
}

func groupHasLiveMembers(_ int) (bool, error) { return true, nil }

func reapOrphan(identity Identity) error {
	fd, err := unix.PidfdOpen(identity.PID, 0)
	if err != nil {
		return err
	}
	defer unix.Close(fd)
	if err := signalGroup(identity, unix.SIGKILL); err != nil {
		return err
	}
	events := []unix.PollFd{{Fd: int32(fd), Events: unix.POLLIN}}
	deadline := time.Now().Add(2 * time.Second)
	for {
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return ErrReapUnconfirmed
		}
		_, err := unix.Poll(events, int(remaining/time.Millisecond)+1)
		if err == unix.EINTR {
			continue
		}
		if err != nil {
			return err
		}
		if events[0].Revents&unix.POLLIN == 0 {
			return ErrReapUnconfirmed
		}
		return nil
	}
}
