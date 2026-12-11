package cli

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"

	"github.com/3arc-dev/shiori/internal/state"
)

func (c *commandLine) manageDaemon(args []string) error {
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	agentsDir := filepath.Join(home, "Library", "LaunchAgents")
	path := filepath.Join(agentsDir, daemonLabel+".plist")
	domain := "gui/" + strconv.Itoa(os.Getuid())
	installedLabel := installedDaemonLabel(agentsDir)
	installedPath := filepath.Join(agentsDir, installedLabel+".plist")
	service := domain + "/" + installedLabel
	launchctl := func(args ...string) error {
		cmd := exec.CommandContext(c.ctx, "/bin/launchctl", args...)
		cmd.Stdout, cmd.Stderr = c.out, c.stderr
		return cmd.Run()
	}
	switch args[0] {
	case "install":
		opts, err := parse(args[1:], "binary", "")
		if err != nil {
			return err
		}
		if opts.help {
			_, err := io.WriteString(c.out, daemonUsageText)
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
		env := daemonProcessEnv(home, root, os.Getenv("PATH"), os.LookupEnv)
		if err := removeLegacyLaunchAgents(c.ctx, filepath.Dir(path), domain, launchctl); err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			return err
		}
		f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err != nil {
			return fmt.Errorf("could not create the LaunchAgent (existing configuration is preserved): %w", err)
		}
		if _, err = f.Write(daemonPlist(binary, home, env)); err != nil {
			f.Close()
			os.Remove(path)
			return err
		}
		if err = f.Close(); err != nil {
			return err
		}
		return launchctl("bootstrap", domain, path)
	case "uninstall":
		if len(args) != 1 {
			return errors.New("Unexpected arguments")
		}
		// A previously stopped agent is no longer registered in launchd.
		if err := exec.CommandContext(c.ctx, "/bin/launchctl", "print", domain).Run(); err != nil {
			return fmt.Errorf("could not find the launchd domain for the logged-in user: %w", err)
		}
		if err := removeLegacyLaunchAgents(c.ctx, filepath.Dir(path), domain, launchctl); err != nil {
			return err
		}
		if exec.CommandContext(c.ctx, "/bin/launchctl", "print", domain+"/"+daemonLabel).Run() == nil {
			if err := launchctl("bootout", domain+"/"+daemonLabel); err != nil {
				return err
			}
		}
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	case "start":
		if len(args) != 1 {
			return errors.New("Unexpected arguments")
		}
		if exec.CommandContext(c.ctx, "/bin/launchctl", "print", service).Run() == nil {
			return launchctl("kickstart", service)
		}
		return launchctl("bootstrap", domain, installedPath)
	case "stop":
		if len(args) != 1 {
			return errors.New("Unexpected arguments")
		}
		return launchctl("bootout", service)
	case "restart":
		if len(args) != 1 {
			return errors.New("Unexpected arguments")
		}
		if err := launchctl("bootout", service); err != nil {
			return err
		}
		return launchctl("bootstrap", domain, installedPath)
	case "status":
		if len(args) != 1 {
			return errors.New("Unexpected arguments")
		}
		return launchctl("print", service)
	default:
		return fmt.Errorf("unsupported daemon operation: %s", args[0])
	}
}
