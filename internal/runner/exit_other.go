//go:build !darwin && !linux

package runner

import "errors"

func watchExit(_ int) (<-chan error, error) {
	return nil, errors.New("Process exit monitoring is unavailable on this OS")
}

func groupHasLiveMembers(_ int) (bool, error) { return true, nil }

func reapOrphan(_ Identity) error { return ErrReapUnconfirmed }
