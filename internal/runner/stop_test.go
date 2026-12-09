package runner

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"syscall"
	"testing"
	"time"
)

func TestProviderSignalFixture(t *testing.T) {
	mode := os.Getenv("SHIORI_TEST_SIGNALS")
	if mode == "" {
		return
	}
	signals := make(chan os.Signal, 4)
	signal.Notify(signals, syscall.SIGINT, syscall.SIGTERM)
	if mode == "leader" {
		cmd := exec.Command(os.Args[0], "-test.run=^TestProviderSignalFixture$")
		cmd.Env = append(os.Environ(), "SHIORI_TEST_SIGNALS=grandchild")
		cmd.Stdout = os.Stdout
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
	}
	fmt.Println(mode, "ready")
	for sig := range signals {
		fmt.Println(mode, sig)
	}
}

func TestStopEscalatesForTheEntireGroup(t *testing.T) {
	path := t.TempDir() + "/trace"
	trace, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer trace.Close()
	cmd := exec.Command(os.Args[0], "-test.run=^TestProviderSignalFixture$")
	cmd.Env = append(os.Environ(), "SHIORI_TEST_SIGNALS=leader")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Stdout = trace
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if cmd.ProcessState == nil {
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
			_ = cmd.Wait()
		}
	}()
	exited, err := watchExit(cmd.Process.Pid)
	if err != nil {
		t.Fatal(err)
	}
	identity, err := Identify(cmd.Process.Pid)
	if err != nil {
		t.Fatal(err)
	}
	readTrace := func() map[string]bool {
		f, err := os.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		lines := map[string]bool{}
		scan := bufio.NewScanner(f)
		for scan.Scan() {
			lines[scan.Text()] = true
		}
		return lines
	}
	deadline := time.Now().Add(5 * time.Second)
	for !readTrace()["grandchild ready"] {
		if time.Now().After(deadline) {
			t.Fatal("fake provider did not start")
		}
		time.Sleep(10 * time.Millisecond)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	start := time.Now()
	if err := waitGroup(ctx, identity, exited, syscall.SIGINT, 2*time.Second, 3*time.Second); err != nil {
		t.Fatal(err)
	}
	if elapsed := time.Since(start); elapsed < 3*time.Second || elapsed > 5*time.Second {
		t.Fatalf("unexpected stop duration %s", elapsed)
	}
	if err := cmd.Wait(); err == nil || cmd.ProcessState.Sys().(syscall.WaitStatus).Signal() != syscall.SIGKILL {
		t.Fatalf("expected SIGKILL, got %v", err)
	}
	lines := readTrace()
	for _, line := range []string{"leader interrupt", "grandchild interrupt", "leader terminated", "grandchild terminated"} {
		if !lines[line] {
			t.Errorf("missing %q in %v", line, lines)
		}
	}
}

func TestOrphanRecoveryRefusesChangedIdentity(t *testing.T) {
	cmd := exec.Command("/bin/sleep", "15")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }()
	identity, err := Identify(cmd.Process.Pid)
	if err != nil {
		t.Fatal(err)
	}
	mismatch := identity
	mismatch.StartedAt += "-different"
	if err := ReapOrphan(mismatch); err == nil {
		t.Fatal("accepted mismatched process identity")
	}
	if current, err := Identify(identity.PID); err != nil || current != identity {
		t.Fatal("the process with an unrelated identity was signaled")
	}
}

func TestOrphanRecoveryConfirmsAlreadyExitedGroup(t *testing.T) {
	cmd := exec.Command("/bin/sleep", "0.05")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	identity, err := Identify(cmd.Process.Pid)
	if err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		t.Fatal(err)
	}
	if err := cmd.Wait(); err != nil {
		t.Fatal(err)
	}
	if err := ReapOrphan(identity); err != nil {
		t.Fatalf("already-exited group was not confirmed reaped: %v", err)
	}
}
