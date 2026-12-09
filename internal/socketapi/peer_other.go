//go:build !darwin && !linux

package socketapi

import "errors"

func peerUID(_ int) (int, error) {
	return 0, errors.New("この OS のピア資格情報は未対応です")
}
func unnamedEnds(_ int) bool { return false }
