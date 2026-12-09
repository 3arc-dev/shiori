package runner

import "os"

// Identity is the process identity used to guard signals and recovery.
type Identity struct {
	PID       int    `json:"pid"`
	PGID      int    `json:"pgid"`
	UID       int    `json:"uid"`
	StartedAt string `json:"startedAt"`
}

// Identify returns a process identity. A process which no longer exists is
// reported as os.ErrNotExist so callers can distinguish it from a denied read.
func Identify(pid int) (Identity, error) { return identify(pid) }

func notFound(err error) error {
	if err == nil {
		return nil
	}
	if os.IsNotExist(err) {
		return os.ErrNotExist
	}
	return err
}
