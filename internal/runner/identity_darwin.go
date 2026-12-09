//go:build darwin

package runner

import (
	"fmt"
	"os"

	"golang.org/x/sys/unix"
)

func identify(pid int) (Identity, error) {
	if pid <= 0 {
		return Identity{}, fmt.Errorf("invalid pid %d", pid)
	}
	procs, err := unix.SysctlKinfoProcSlice("kern.proc.pid", pid)
	if err != nil {
		return Identity{}, os.NewSyscallError("sysctl kern.proc.pid", err)
	}
	if len(procs) == 0 {
		return Identity{}, os.ErrNotExist
	}
	if len(procs) != 1 || int(procs[0].Proc.P_pid) != pid {
		return Identity{}, os.NewSyscallError("sysctl kern.proc.pid", unix.EIO)
	}
	p := procs[0]
	return Identity{
		PID:       int(p.Proc.P_pid),
		PGID:      int(p.Eproc.Pgid),
		UID:       int(p.Eproc.Ucred.Uid),
		StartedAt: fmt.Sprintf("%d.%06d", p.Proc.P_starttime.Sec, p.Proc.P_starttime.Usec),
	}, nil
}
