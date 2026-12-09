//go:build darwin

package runner

import (
	"errors"
	"os"
	"os/exec"
	"syscall"
	"testing"
)

func TestIdentifyDarwin(t *testing.T) {
	got, err := Identify(os.Getpid())
	if err != nil {
		t.Fatal(err)
	}
	pgid, err := syscall.Getpgid(os.Getpid())
	if err != nil {
		t.Fatal(err)
	}
	if got.PID != os.Getpid() || got.PGID != pgid || got.UID != os.Geteuid() || got.StartedAt == "0.000000" {
		t.Fatalf("unexpected identity: %+v", got)
	}

	cmd := exec.Command("/bin/sleep", "10")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = cmd.Wait()
	if _, err := Identify(cmd.Process.Pid); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("exited process: got %v, want os.ErrNotExist", err)
	}
}
