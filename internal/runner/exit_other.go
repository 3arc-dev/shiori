//go:build !darwin && !linux

package runner

import "errors"

func watchExit(_ int) (<-chan error, error) {
	return nil, errors.New("この OS のプロセス終了監視は未対応です")
}

func groupHasLiveMembers(_ int) (bool, error) { return true, nil }

func reapOrphan(_ Identity) error { return ErrReapUnconfirmed }
