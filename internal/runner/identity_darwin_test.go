//go:build darwin

package runner

import (
	"errors"
	"os"
	"os/exec"
	"syscall"
	"testing"
	"time"
)

func TestDarwinGroupExitDuringCleanup(t *testing.T) {
	cmd := exec.Command("/bin/sleep", "10")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }()
	pgid := cmd.Process.Pid
	if live, err := groupHasLiveMembers(pgid); err != nil || !live {
		t.Fatalf("expected a persistent member, live=%v err=%v", live, err)
	}

	timer := time.AfterFunc(20*time.Millisecond, func() { _ = cmd.Process.Kill() })
	defer timer.Stop()
	if live, err := groupHasLiveMembers(pgid); err != nil || live {
		t.Fatalf("expected the last member to exit during cleanup, live=%v err=%v", live, err)
	}
}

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
