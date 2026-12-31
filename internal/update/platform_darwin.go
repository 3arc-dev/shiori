package update

import (
	"context"
	"crypto/rand"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

func exchange(a, b string) error { return unix.RenamexNp(a, b, unix.RENAME_SWAP) }
func launch(tool, id string) error {
	return exec.Command("/bin/launchctl", "submit", "-l", "dev.3arc.shiori.update."+rand.Text(), "--", tool, "apply", id).Run()
}
func authenticate(message string) bool { return authenticateContext(context.Background(), message) }
func authenticateContext(parent context.Context, message string) bool {
	i, err := paths()
	if err != nil {
		return false
	}
	ctx, cancel := context.WithTimeout(parent, 2*time.Minute)
	defer cancel()
	return exec.CommandContext(ctx, i.file("shiori-auth"), message).Run() == nil
}
func notify(message string) {
	_, _ = run("/usr/bin/osascript", "-e", `on run argv
 display notification (item 1 of argv) with title "Shiori"
end run`, message)
}
func launchDomain() string { return fmt.Sprintf("gui/%d", os.Getuid()) }

const label = "dev.3arc.shiori.daemon"

func (i installation) daemon() (bool, error) {
	b, err := run("/bin/launchctl", "print", launchDomain()+"/"+label)
	if err != nil {
		return false, nil
	}
	if !strings.Contains(b, "program = "+i.core()+"\n") {
		return false, invalid
	}
	return true, nil
}
func (i installation) service(action string) error {
	if action == "stop" {
		_, err := run("/bin/launchctl", "bootout", launchDomain()+"/"+label)
		return err
	}
	plist := filepath.Join(i.home, "Library/LaunchAgents", label+".plist")
	bin, err := run("/usr/bin/plutil", "-extract", "ProgramArguments.0", "raw", plist)
	if err != nil || strings.TrimSpace(bin) != i.core() {
		return invalid
	}
	_, err = run("/bin/launchctl", "bootstrap", launchDomain(), plist)
	return err
}
func (i installation) window() (int, error) {
	b, err := run("/bin/ps", "-U", strconv.Itoa(os.Getuid()), "-o", "pid=,comm=")
	if err != nil {
		return 0, err
	}
	pid := 0
	for _, line := range strings.Split(b, "\n") {
		field, path, _ := strings.Cut(strings.TrimSpace(line), " ")
		if strings.TrimSpace(path) == i.app() {
			if pid != 0 {
				return 0, invalid
			}
			pid, _ = strconv.Atoi(field)
		}
	}
	return pid, nil
}
func (i installation) closeWindow(pid int) error {
	return i.save("close-window", pid)
}
func desktop() bool { return exec.Command("/bin/launchctl", "print", launchDomain()).Run() == nil }
func (i installation) show(id string) error {
	_, err := run("/usr/bin/open", "-n", i.current, "--args", "--update-launch", id)
	if err != nil {
		return err
	}
	return i.waitWindow(id, 0)
}
