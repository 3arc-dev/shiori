package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/3arc-dev/shiori/internal/domain"
	"github.com/3arc-dev/shiori/internal/state"
)

func TestCoreCrashAutoResumesAndFallsBackToManualOnRetryLimit(t *testing.T) {
	f := newFixture(t)
	releasePath := filepath.Join(f.root, "release-pi")
	t.Setenv("SHIORI_TEST_SUBAGENT_RELEASE", releasePath)

	// Start turn 1 in UI core, then SIGKILL the core mid-turn.
	socket, cmd, _ := f.ui()
	draft := socket.draft("", "pi", "original task")
	socket.call("threads.send", draft, "", nil)
	socket.thread(draft.ID, "running")
	// Wait until the fake provider has actually started and recorded its trace.
	deadline := time.Now().Add(5 * time.Second)
	for !strings.Contains(f.readTrace(), "--mode\n") {
		if time.Now().After(deadline) {
			t.Fatal("fake pi provider did not start")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err := cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = waitForExit(t, cmd)
	_ = socket.conn.Close()

	// Release provider so the auto-resumed turn on restart can finish cleanly.
	if err := os.WriteFile(releasePath, []byte("go"), 0600); err != nil {
		t.Fatal(err)
	}

	// Restart UI core: Recover() + NewUI should automatically start turn 2 and finish idle.
	restarted, restartCmd, restartStderr := f.ui()
	thread := restarted.thread(draft.ID, "idle")
	if len(thread.Turns) != 2 {
		t.Fatalf("expected 2 turns (original stopped + auto-resumed), got %d: %+v", len(thread.Turns), thread.Turns)
	}
	if thread.Turns[0].Status != "stopped" || thread.Turns[1].Status != "completed" {
		t.Fatalf("unexpected turn statuses: %s, %s", thread.Turns[0].Status, thread.Turns[1].Status)
	}
	if thread.Turns[1].Prompt != state.CrashResumePrompt {
		t.Fatalf("unexpected resume prompt: %q", thread.Turns[1].Prompt)
	}
	if thread.CrashRecovery != nil {
		t.Fatalf("crashRecovery should clear after auto-resume completes: %+v", thread.CrashRecovery)
	}
	_ = restarted.conn.Close()
	if err := waitForExit(t, restartCmd); err != nil {
		t.Fatalf("restart shutdown failed: %v %s", err, restartStderr.String())
	}

	// Now test hitting the auto-resume retry limit (2 crashes during auto-resumes -> manual_required).
	_ = os.Remove(releasePath)
	s1, cmd1, _ := f.ui()
	d2 := s1.draft(draft.ID, "pi", "crash loop task")
	s1.call("threads.send", d2, "", nil)
	s1.thread(draft.ID, "running")
	// Wait for turn 3 provider launch.
	deadline = time.Now().Add(5 * time.Second)
	for strings.Count(f.readTrace(), "--mode\n") < 3 {
		if time.Now().After(deadline) {
			t.Fatal("turn 3 provider did not start")
		}
		time.Sleep(10 * time.Millisecond)
	}
	// Crash #1 (turn 3)
	_ = cmd1.Process.Kill()
	_ = waitForExit(t, cmd1)
	_ = s1.conn.Close()

	// Restart #1 -> auto-resume attempt 1 (turn 4) -> Crash #2
	s2, cmd2, _ := f.ui()
	t4 := s2.thread(draft.ID, "running")
	if len(t4.Turns) != 4 || t4.CrashRecovery == nil || t4.CrashRecovery.Attempts != 1 {
		t.Fatalf("expected auto-resume attempt 1 on turn 4: turns=%d rec=%+v", len(t4.Turns), t4.CrashRecovery)
	}
	deadline = time.Now().Add(5 * time.Second)
	for strings.Count(f.readTrace(), "--mode\n") < 4 {
		if time.Now().After(deadline) {
			t.Fatal("turn 4 provider did not start")
		}
		time.Sleep(10 * time.Millisecond)
	}
	_ = cmd2.Process.Kill()
	_ = waitForExit(t, cmd2)
	_ = s2.conn.Close()

	// Restart #2 -> auto-resume attempt 2 (turn 5) -> Crash #3 (hits limit=2)
	s3, cmd3, _ := f.ui()
	t5 := s3.thread(draft.ID, "running")
	if len(t5.Turns) != 5 || t5.CrashRecovery == nil || t5.CrashRecovery.Attempts != 2 {
		t.Fatalf("expected auto-resume attempt 2 on turn 5: turns=%d rec=%+v", len(t5.Turns), t5.CrashRecovery)
	}
	deadline = time.Now().Add(5 * time.Second)
	for strings.Count(f.readTrace(), "--mode\n") < 5 {
		if time.Now().After(deadline) {
			t.Fatal("turn 5 provider did not start")
		}
		time.Sleep(10 * time.Millisecond)
	}
	_ = cmd3.Process.Kill()
	_ = waitForExit(t, cmd3)
	_ = s3.conn.Close()

	// Release provider, then Restart #3: must NOT auto-resume; must report manual_required.
	if err := os.WriteFile(releasePath, []byte("go"), 0600); err != nil {
		t.Fatal(err)
	}
	s4, cmd4, stderr4 := f.ui()
	stopped := s4.thread(draft.ID, "stopped")
	if len(stopped.Turns) != 5 {
		t.Fatalf("should not auto-resume past limit, got %d turns", len(stopped.Turns))
	}
	if stopped.CrashRecovery == nil || stopped.CrashRecovery.Status != domain.CrashRecoveryStatusManualRequired ||
		stopped.CrashRecovery.Reason != "retry_limit" {
		t.Fatalf("expected manual_required retry_limit: %+v", stopped.CrashRecovery)
	}

	// Verify threads.list exposes crashRecovery for the banner/sidebar.
	var list []struct {
		ID            string                `json:"id"`
		CrashRecovery *domain.CrashRecovery `json:"crashRecovery"`
	}
	s4.call("threads.list", nil, "", &list)
	if len(list) != 1 || list[0].CrashRecovery == nil || list[0].CrashRecovery.Status != domain.CrashRecoveryStatusManualRequired {
		t.Fatalf("threads.list missing manual_required crashRecovery: %+v", list)
	}

	// One-click manual resume via threads.resumeInterrupted completes and clears crashRecovery.
	s4.call("threads.resumeInterrupted", map[string]any{
		"id":     draft.ID,
		"turnId": stopped.CrashRecovery.InterruptedTurnID,
	}, "", nil)
	final := s4.thread(draft.ID, "idle")
	if len(final.Turns) != 6 || final.CrashRecovery != nil {
		t.Fatalf("manual resume did not complete and clear crashRecovery: turns=%d rec=%+v", len(final.Turns), final.CrashRecovery)
	}
	_ = s4.conn.Close()
	if err := waitForExit(t, cmd4); err != nil {
		t.Fatalf("final shutdown failed: %v %s", err, stderr4.String())
	}
}
