//go:build darwin

package judgekeys

import (
	"context"
	"os/exec"
	"testing"
	"time"
)

func TestSecurityProcessHonorsContext(t *testing.T) {
	old := securityCommand
	securityCommand = func(ctx context.Context, _ string, _ ...string) *exec.Cmd {
		return exec.CommandContext(ctx, "/bin/sleep", "2")
	}
	defer func() { securityCommand = old }()
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	start := time.Now()
	if _, err := (macKeychain{}).getContext(ctx, "fixture", "fixture"); err == nil {
		t.Fatal("expected cancellation")
	}
	if time.Since(start) > time.Second {
		t.Fatal("security process did not stop promptly")
	}
}
