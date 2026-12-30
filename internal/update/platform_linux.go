package update

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

func exchange(a, b string) error {
	return unix.Renameat2(unix.AT_FDCWD, a, unix.AT_FDCWD, b, unix.RENAME_EXCHANGE)
}
func launch(tool, id string) error {
	return exec.Command("/usr/bin/systemd-run", "--user", "--collect", "--quiet", "--unit=shiori-update-"+id, tool, "apply", id).Run()
}

func authenticate(message string) bool { return authenticateContext(context.Background(), message) }
func authenticateContext(parent context.Context, message string) bool {
	ctx, cancel := context.WithTimeout(parent, 2*time.Minute)
	defer cancel()
	if exec.CommandContext(ctx, "/usr/bin/zenity", "--question", "--default-cancel", "--no-markup", "--title=Shiori", "--text="+message).Run() != nil {
		return false
	}
	// Ask the desktop policy agent to authenticate the updater process. Never run a privileged command.
	data, err := os.ReadFile("/proc/self/stat")
	if err != nil {
		return false
	}
	fields := strings.Fields(string(data[strings.LastIndexByte(string(data), ')')+1:]))
	if len(fields) < 20 {
		return false
	}
	subject := fmt.Sprintf("%d,%s,%d", os.Getpid(), fields[19], os.Getuid())
	return exec.CommandContext(ctx, "/usr/bin/pkcheck", "--action-id", "dev.3arc.shiori.update", "--process", subject, "--allow-user-interaction").Run() == nil
}
func notify(message string) { _ = exec.Command("/usr/bin/notify-send", "Shiori", message).Run() }

const unit = "shiori-daemon.service"

func (i installation) daemon() (bool, error) {
	b, err := run("/usr/bin/systemctl", "--user", "show", unit, "--property=ActiveState,MainPID,LoadState,ExecStart")
	if err != nil && !strings.Contains(b, "LoadState=not-found") {
		return false, err
	}
	if strings.Contains(b, "LoadState=not-found") {
		return false, nil
	}
	if !strings.Contains(b, "path="+i.core()+" ;") {
		return false, invalid
	}
	if strings.Contains(b, "ActiveState=inactive") || strings.Contains(b, "ActiveState=failed") {
		return false, nil
	}
	pid := ""
	for _, line := range strings.Split(b, "\n") {
		if v, ok := strings.CutPrefix(line, "MainPID="); ok {
			pid = v
		}
	}
	// An owned Restart=on-failure unit may lose its PID between show and readlink.
	// Stop the verified unit through systemd even while it is changing state.
	if strings.Contains(b, "ActiveState=activating") || strings.Contains(b, "ActiveState=deactivating") {
		return true, nil
	}
	exe, err := os.Readlink("/proc/" + pid + "/exe")
	if err != nil || exe != i.core() || !strings.Contains(b, "ActiveState=active") {
		return false, invalid
	}
	return true, nil
}
func (i installation) service(action string) error {
	_, err := run("/usr/bin/systemctl", "--user", action, unit)
	return err
}

func (i installation) window() (int, error) {
	paths, err := filepath.Glob("/proc/[0-9]*/exe")
	if err != nil {
		return 0, err
	}
	pid := 0
	for _, path := range paths {
		exe, err := os.Readlink(path)
		if err == nil && exe == i.app() {
			if pid != 0 {
				return 0, invalid
			}
			pid, _ = strconv.Atoi(filepath.Base(filepath.Dir(path)))
		}
	}
	return pid, nil
}

func (i installation) closeWindow(pid int) error {
	_, err := run("/usr/bin/gdbus", "call", "--session", "--timeout", "5", "--dest", "dev._3arc.shiori", "--object-path", "/dev/_3arc/shiori", "--method", "org.gtk.Actions.Activate", "quit-for-update", fmt.Sprintf("[<%d>]", pid), "{}")
	return err
}
func desktop() bool { return os.Getenv("DISPLAY") != "" || os.Getenv("WAYLAND_DISPLAY") != "" }
func (i installation) show(id string) error {
	if !desktop() {
		return errors.New("desktop unavailable")
	}
	_, err := run("/usr/bin/systemd-run", "--user", "--collect", "--quiet", "--unit=shiori-window-"+id, "--setenv=SHIORI_UPDATE_LAUNCH="+id, i.app())
	if err != nil {
		return err
	}
	return i.waitWindow(id, 0)
}
