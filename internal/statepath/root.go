package statepath

import (
	"errors"
	"os"
	"path/filepath"
)

func DefaultRoot() (string, error) {
	if root := os.Getenv("SHIORI_STATE_DIR"); root != "" {
		return filepath.Abs(root)
	}
	base := os.Getenv("XDG_STATE_HOME")
	if !filepath.IsAbs(base) {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		base = filepath.Join(home, ".local", "state")
	}
	root := filepath.Join(base, "shiori")
	_, err := os.Lstat(root)
	if errors.Is(err, os.ErrNotExist) {
		legacy := filepath.Join(base, "agent-desk")
		if _, err := os.Lstat(legacy); err == nil {
			return "", errors.New("Legacy agent-desk state found. Use shiori migrate --from <backup> --to <new-root>")
		} else if !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
	}
	return root, nil
}
