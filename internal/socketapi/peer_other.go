//go:build !darwin && !linux

package socketapi

import "errors"

func peerUID(_ int) (int, error) {
	return 0, errors.New("Peer credentials are unavailable on this OS")
}
func unnamedEnds(_ int) bool { return false }
