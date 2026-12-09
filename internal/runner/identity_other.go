//go:build !linux && !darwin

package runner

import "errors"

func identify(pid int) (Identity, error) {
	return Identity{}, errors.New("process identity is unsupported on this operating system")
}
