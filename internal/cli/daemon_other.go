//go:build !darwin && !linux

package cli

import "errors"

func (c *commandLine) manageDaemon(args []string) error {
	return errors.New("daemon management is available only on macOS and Linux")
}
