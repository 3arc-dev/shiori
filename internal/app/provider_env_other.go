//go:build !unix

package app

import (
	"errors"
	"os"
)

func rejectUnownedProviderEnv(os.FileInfo) error {
	return errors.New("daemon.providerEnvFile is supported only on unix")
}
