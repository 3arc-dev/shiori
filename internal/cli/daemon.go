package cli

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/3arc-dev/shiori/internal/state"
)

const daemonLabel = "dev.3arc.shiori.daemon"

// legacyLaunchAgentPrefix matches LaunchAgent labels from before the
// dev.3arc.shiori rename. install and uninstall remove those plists so an
// upgrade does not leave two daemons running.
const legacyLaunchAgentPrefix = "com.u1tnk.shiori"

const daemonUsageText = "Usage: shiori daemon [install [--binary ABSOLUTE_PATH] | uninstall | start | stop | restart | status]\n"

type daemonStderr struct {
	store *state.Store
	out   io.Writer
	mu    sync.Mutex
}

func (w *daemonStderr) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	const maxEntryBytes = 16 << 10
	message := strings.TrimRight(string(p), "\r\n")
	if len(message) > maxEntryBytes {
		message = message[:maxEntryBytes] + "…"
	}
	entry := fmt.Appendf(nil, "%s %q\n", time.Now().Format(time.RFC3339Nano), message)
	if err := w.store.AppendDaemonLog(entry); err != nil {
		fmt.Fprintf(w.out, "[shiori] could not write to the daemon log: %v\n", err)
	}
	return w.out.Write(p)
}

// daemon runs in the foreground for launchd to supervise; management is explicit.
func (c *commandLine) daemon(args []string) error {
	if len(args) == 0 {
		return c.serve(nil, false, true)
	}
	if helpRequested(args) || (len(args) >= 2 && args[0] == "install" && helpRequested(args[1:])) {
		_, err := io.WriteString(c.out, daemonUsageText)
		return err
	}
	if runtime.GOOS != "darwin" {
		return errors.New("LaunchAgent management is available only on macOS")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	path := filepath.Join(home, "Library", "LaunchAgents", daemonLabel+".plist")
	domain := "gui/" + strconv.Itoa(os.Getuid())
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
		service := domain + "/" + daemonLabel
		if exec.CommandContext(c.ctx, "/bin/launchctl", "print", service).Run() == nil {
			return launchctl("kickstart", service)
		}
		return launchctl("bootstrap", domain, path)
	case "stop":
		if len(args) != 1 {
			return errors.New("Unexpected arguments")
		}
		return launchctl("bootout", domain+"/"+daemonLabel)
	case "restart":
		if len(args) != 1 {
			return errors.New("Unexpected arguments")
		}
		if err := launchctl("bootout", domain+"/"+daemonLabel); err != nil {
			return err
		}
		return launchctl("bootstrap", domain, path)
	case "status":
		if len(args) != 1 {
			return errors.New("Unexpected arguments")
		}
		return launchctl("print", domain+"/"+daemonLabel)
	default:
		return fmt.Errorf("unsupported daemon operation: %s", args[0])
	}
}

// daemonInheritedEnvKeys are copied into the LaunchAgent at install time.
// Provider credentials such as CURSOR_API_KEY are intentionally absent.
// launchd does not inherit the interactive shell, and the plist must not
// store secrets. Use `agent login` or daemon.providerEnvFile instead.
var daemonInheritedEnvKeys = []string{
	"XDG_STATE_HOME",
	"SHIORI_CODEX_BIN",
	"SHIORI_PI_BIN",
	"SHIORI_AGY_BIN",
	"SHIORI_CLAUDE_BIN",
	"SHIORI_CURSOR_BIN",
	"CODEX_HOME",
	"SHIORI_DISABLED_PROVIDERS",
	"SHIORI_ARCHIVE_RETENTION_DAYS",
}

func daemonProcessEnv(home, root, path string, lookup func(string) (string, bool)) map[string]string {
	env := map[string]string{"HOME": home, "PATH": path, "SHIORI_STATE_DIR": root}
	for _, key := range daemonInheritedEnvKeys {
		if value, ok := lookup(key); ok {
			env[key] = value
		}
	}
	return env
}

// launchAgentLabels returns plist labels in dir whose names start with prefix.
func launchAgentLabels(dir, prefix string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	var labels []string
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasPrefix(name, prefix) || !strings.HasSuffix(name, ".plist") {
			continue
		}
		label := strings.TrimSuffix(name, ".plist")
		if label == "" || strings.Contains(label, "/") {
			continue
		}
		labels = append(labels, label)
	}
	sort.Strings(labels)
	return labels, nil
}

func removeLegacyLaunchAgents(ctx context.Context, dir, domain string, launchctl func(...string) error) error {
	loaded := func(service string) bool {
		return exec.CommandContext(ctx, "/bin/launchctl", "print", service).Run() == nil
	}
	return removePrefixedLaunchAgents(dir, domain, legacyLaunchAgentPrefix, loaded, func(service string) error {
		return launchctl("bootout", service)
	})
}

func removePrefixedLaunchAgents(dir, domain, prefix string, loaded func(string) bool, bootout func(string) error) error {
	labels, err := launchAgentLabels(dir, prefix)
	if err != nil {
		return err
	}
	var errs []error
	for _, label := range labels {
		service := domain + "/" + label
		if loaded(service) {
			if err := bootout(service); err != nil {
				errs = append(errs, err)
				continue
			}
		}
		if err := os.Remove(filepath.Join(dir, label+".plist")); err != nil && !errors.Is(err, os.ErrNotExist) {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func daemonPlist(binary, home string, env map[string]string) []byte {
	var b bytes.Buffer
	escape := func(s string) string { var out bytes.Buffer; _ = xml.EscapeText(&out, []byte(s)); return out.String() }
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?>` + "\n" + `<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">` + "\n" + `<plist version="1.0"><dict>`)
	fmt.Fprintf(&b, "<key>Label</key><string>%s</string><key>ProgramArguments</key><array><string>%s</string><string>daemon</string></array>", daemonLabel, escape(binary))
	fmt.Fprintf(&b, "<key>WorkingDirectory</key><string>%s</string><key>RunAtLoad</key><true/><key>KeepAlive</key><dict><key>SuccessfulExit</key><false/></dict><key>ExitTimeOut</key><integer>20</integer><key>EnvironmentVariables</key><dict>", escape(home))
	keys := make([]string, 0, len(env))
	for k := range env {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		fmt.Fprintf(&b, "<key>%s</key><string>%s</string>", escape(k), escape(env[k]))
	}
	b.WriteString("</dict></dict></plist>\n")
	return b.Bytes()
}
