package app

import (
	"context"
	"fmt"
	"os/exec"
	"strings"
	"syscall"
	"time"

	"github.com/3arc-dev/shiori/internal/domain"
	"github.com/3arc-dev/shiori/internal/state"
	"github.com/3arc-dev/shiori/internal/webhook"
)

func Complete(store *state.Store, thread domain.Thread, hook string, warn func(error)) {
	if len(thread.Turns) == 0 || thread.Running() {
		return
	}
	turn := thread.Turns[len(thread.Turns)-1]
	var project *domain.ProjectRef
	var repoKey string
	var notification *state.WebhookNotification
	readErr := store.Update(func(tx *state.Tx) error {
		repoKey = tx.ThreadRepoKey(thread.ID)
		projects, err := tx.Projects()
		if err != nil {
			return err
		}
		for _, p := range projects {
			if p.Cwd == thread.Cwd {
				project = &domain.ProjectRef{ID: p.ID, Name: p.Name}
				break
			}
		}
		notification, err = tx.TakeWebhookNotification(thread.ID, turn.ID)
		return err
	})
	if readErr != nil {
		warn(readErr)
	} else if notification != nil {
		if err := webhook.NotifyWithRepoKey(context.Background(), store.Root(), notification.Override, repoKey, thread, turn.ID, turn.Status, thread.UpdatedAt, project); err != nil {
			warn(err)
		}
	}
	if hook == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	code := "1"
	if turn.Status == "completed" {
		code = "0"
	}
	eventFile := store.CompletionFile()
	cmd := exec.CommandContext(ctx, "/bin/sh", "-c", hook)
	cmd.Dir = thread.Cwd
	cmd.Env = append(providerEnv(), "SHIORI_SESSION_ID="+thread.ID, "SHIORI_TURN_ID="+turn.ID,
		"SHIORI_STATUS="+turn.Status, "SHIORI_SESSION_STATUS="+thread.Status, "SHIORI_EXIT_CODE="+code,
		"SHIORI_PROVIDER="+thread.Provider, "SHIORI_EVENT_FILE="+eventFile,
		"SHIORI_ERROR_KIND="+string(turn.ErrorKind))
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	if err := cmd.Run(); err != nil {
		warn(fmt.Errorf("Failed to run --on-done: %s", strings.TrimSpace(err.Error())))
	}
}
