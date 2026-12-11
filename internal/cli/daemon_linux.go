package cli

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/3arc-dev/shiori/internal/state"
)

func (c *commandLine) manageDaemon(args []string) error {
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	config := os.Getenv("XDG_CONFIG_HOME")
	if !filepath.IsAbs(config) {
		config = filepath.Join(home, ".config")
	}
	path := filepath.Join(config, "systemd", "user", systemdUnitName)
	systemctl := func(operation string) error {
		command, err := systemctlArgs(operation)
		if err != nil {
			return err
		}
		cmd := exec.CommandContext(c.ctx, "systemctl", command...)
		cmd.Stdout, cmd.Stderr = c.out, c.stderr
		return cmd.Run()
	}
	switch args[0] {
	case "install":
		opts, err := parse(args[1:], "binary", "")
		if err != nil {
			return err
		}
		if len(opts.args) != 0 {
			return errors.New("Unexpected arguments")
		}
		binary := opts.get("binary")
		if binary == "" {
			binary, err = os.Executable()
			if err != nil {
				return err
			}
		}
		if !filepath.IsAbs(binary) {
			return errors.New("Specify an absolute path to the binary")
		}
		binary, err = filepath.EvalSymlinks(binary)
		if err != nil {
			return err
		}
		info, err := os.Stat(binary)
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() || info.Mode().Perm()&0111 == 0 {
			return errors.New("The binary must be an executable regular file")
		}
		root, err := state.DefaultRoot()
		if err != nil {
			return err
		}
		unit, err := daemonSystemdUnit(binary, home, daemonProcessEnv(home, root, os.Getenv("PATH"), os.LookupEnv))
		if err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			return err
		}
		f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err != nil {
			return fmt.Errorf("could not create the systemd unit (existing configuration is preserved): %w", err)
		}
		if _, err = f.Write(unit); err != nil {
			f.Close()
			os.Remove(path)
			return err
		}
		if err = f.Close(); err != nil {
			return err
		}
		if err = systemctl("daemon-reload"); err != nil {
			return err
		}
		if err = systemctl("enable"); err != nil {
			return err
		}
		return systemctl("start")
	case "uninstall":
		if len(args) != 1 {
			return errors.New("Unexpected arguments")
		}
		if err := systemctl("uninstall"); err != nil {
			cmd := exec.CommandContext(c.ctx, "systemctl", "--user", "show", "--property=LoadState", "--property=ActiveState", systemdUnitName)
			output, showErr := cmd.Output()
			properties := strings.Split(strings.TrimSpace(string(output)), "\n")
			loadState, activeState := "", ""
			for _, property := range properties {
				if value, ok := strings.CutPrefix(property, "LoadState="); ok {
					loadState = value
				}
				if value, ok := strings.CutPrefix(property, "ActiveState="); ok {
					activeState = value
				}
			}
			if showErr != nil || (loadState != "not-found" && loadState != "bad-setting") || (activeState != "inactive" && activeState != "failed") {
				return err
			}
			_ = systemctl("disable")
		}
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return systemctl("daemon-reload")
	case "start", "stop", "restart", "status":
		if len(args) != 1 {
			return errors.New("Unexpected arguments")
		}
		return systemctl(args[0])
	default:
		return fmt.Errorf("unsupported daemon operation: %s", args[0])
	}
}
