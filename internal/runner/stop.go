package runner

import (
	"context"
	"errors"
	"fmt"
	"os"
	"syscall"
	"time"
)

// waitGroup keeps the leader waitable until the remaining group has been
// stopped. Its PID cannot be recycled before the caller calls Wait.
func waitGroup(ctx context.Context, identity Identity, exited <-chan error, first syscall.Signal, termAfter, killAfter time.Duration) error {
	select {
	case err := <-exited:
		return finishGroup(identity, err)
	case <-ctx.Done():
	}
	term := time.NewTimer(termAfter)
	kill := time.NewTimer(killAfter)
	defer term.Stop()
	defer kill.Stop()
	if first != 0 {
		_ = signalGroup(identity, first)
	}
	for {
		select {
		case err := <-exited:
			return finishGroup(identity, err)
		case <-term.C:
			_ = signalGroup(identity, syscall.SIGTERM)
		case <-kill.C:
			signalErr := signalGroup(identity, syscall.SIGKILL)
			deadline := time.NewTimer(2 * time.Second)
			defer deadline.Stop()
			select {
			case watchErr := <-exited:
				if signalErr != nil {
					return finishGroup(identity, watchErr)
				}
				if watchErr != nil {
					return errors.Join(ErrReapUnconfirmed, fmt.Errorf("watching PID %d for exit: %w", identity.PID, watchErr))
				}
				return nil
			case <-deadline.C:
				return errors.Join(fmt.Errorf("%w: Timed out waiting for PID %d to exit after SIGKILL", ErrReapUnconfirmed, identity.PID), signalErr)
			}
		}
	}
}

func finishGroup(identity Identity, watchErr error) error {
	if identity.PID == 0 {
		return watchErr // Identification failed while the gate was still closed.
	}
	if watchErr != nil {
		return errors.Join(ErrReapUnconfirmed, fmt.Errorf("watching PID %d for exit: %w", identity.PID, watchErr), signalGroup(identity, syscall.SIGKILL))
	}
	// Darwin omits exited children from kern.proc.pid. NOTE_EXIT (or
	// waitid on Linux) has identified our child and Wait has not reaped it,
	// so its PID still reserves the group number.
	if !validGroup(identity) {
		return ErrReapUnconfirmed
	}
	err := killGroup(identity.PGID, syscall.SIGKILL)
	if err == nil {
		return nil
	}
	groupErr := fmt.Errorf("sending SIGKILL to process group %d: %w", identity.PGID, err)
	if errors.Is(err, syscall.EPERM) {
		live, lookupErr := groupHasLiveMembers(identity.PGID)
		if lookupErr == nil && !live {
			return nil
		}
		return errors.Join(ErrReapUnconfirmed, groupErr, lookupErr)
	}
	return errors.Join(ErrReapUnconfirmed, groupErr)
}

func signalGroup(identity Identity, signal syscall.Signal) error {
	current, err := Identify(identity.PID)
	if err != nil {
		return err
	}
	if current != identity || !validGroup(current) {
		return ErrReapUnconfirmed
	}
	return killGroup(current.PGID, signal)
}

func validGroup(i Identity) bool {
	return i.PID > 1 && i.PID == i.PGID && i.UID == os.Getuid() && i.StartedAt != ""
}

func killGroup(pgid int, signal syscall.Signal) error {
	err := syscall.Kill(-pgid, signal)
	if errors.Is(err, syscall.ESRCH) {
		return nil
	}
	return err
}

// ReapOrphan is only used after the persisted owner has disappeared. A
// missing or changed leader leaves the group identity unconfirmed unless the
// entire process group is provably gone.
func ReapOrphan(identity Identity) error {
	if !validGroup(identity) {
		return ErrReapUnconfirmed
	}
	if _, err := Identify(identity.PID); errors.Is(err, os.ErrNotExist) {
		if errors.Is(syscall.Kill(-identity.PGID, 0), syscall.ESRCH) {
			return nil
		}
		return ErrReapUnconfirmed
	}
	if err := reapOrphan(identity); err != nil {
		if _, idErr := Identify(identity.PID); errors.Is(idErr, os.ErrNotExist) &&
			errors.Is(syscall.Kill(-identity.PGID, 0), syscall.ESRCH) {
			return nil
		}
		return errors.Join(ErrReapUnconfirmed, err)
	}
	return nil
}
