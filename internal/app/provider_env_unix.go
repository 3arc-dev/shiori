//go:build unix

package app

import (
	"errors"
	"os"
	"syscall"
)

func rejectUnownedProviderEnv(info os.FileInfo) error {
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || int(stat.Uid) != os.Getuid() {
		return errors.New("daemon.providerEnvFile must be owned by the current user")
	}
	return nil
}
