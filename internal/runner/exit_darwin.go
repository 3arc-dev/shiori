package runner

import (
	"golang.org/x/sys/unix"
	"syscall"
	"time"
)

func watchExit(pid int) (<-chan error, error) {
	kq, err := processKqueue(pid)
	if err != nil {
		return nil, err
	}
	done := make(chan error, 1)
	go func() {
		defer unix.Close(kq)
		for {
			_, err := unix.Kevent(kq, nil, []unix.Kevent_t{{}}, nil)
			if err != unix.EINTR {
				done <- err
				return
			}
		}
	}()
	return done, nil
}

func processKqueue(pid int) (int, error) {
	syscall.ForkLock.RLock()
	kq, err := unix.Kqueue()
	if err == nil {
		unix.CloseOnExec(kq)
	}
	syscall.ForkLock.RUnlock()
	if err != nil {
		return -1, err
	}
	event := unix.Kevent_t{Ident: uint64(pid), Filter: unix.EVFILT_PROC, Flags: unix.EV_ADD | unix.EV_ONESHOT, Fflags: unix.NOTE_EXIT}
	if _, err := unix.Kevent(kq, []unix.Kevent_t{event}, nil, nil); err != nil {
		_ = unix.Close(kq)
		return -1, err
	}
	return kq, nil
}

func groupHasLiveMembers(pgid int) (bool, error) {
	// After NOTE_EXIT, killpg can return EPERM while other exiting members
	// still appear live in kern.proc.pgrp. Allow their status to settle
	// before reporting a cleanup failure. The leader is still unreaped.
	deadline := time.Now().Add(100 * time.Millisecond)
	for {
		live, err := groupHasLiveMembersNow(pgid)
		if err != nil || !live || !time.Now().Before(deadline) {
			return live, err
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func groupHasLiveMembersNow(pgid int) (bool, error) {
	procs, err := unix.SysctlKinfoProcSlice("kern.proc.pgrp", pgid)
	if err != nil {
		return false, err
	}
	for _, p := range procs {
		if p.Proc.P_stat != 5 { // SZOMB
			return true, nil
		}
	}
	return false, nil
}

func reapOrphan(identity Identity) error {
	kq, err := processKqueue(identity.PID)
	if err != nil {
		return err
	}
	defer unix.Close(kq)
	if err := signalGroup(identity, unix.SIGKILL); err != nil {
		return err
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return ErrReapUnconfirmed
		}
		timeout := unix.NsecToTimespec(int64(remaining))
		n, err := unix.Kevent(kq, nil, []unix.Kevent_t{{}}, &timeout)
		if err == unix.EINTR {
			continue
		}
		if err != nil {
			return err
		}
		if n == 0 {
			return ErrReapUnconfirmed
		}
		return nil
	}
}
