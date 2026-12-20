package app

import (
	"context"
	"encoding/hex"
	"fmt"
	"strings"

	"github.com/3arc-dev/shiori/internal/domain"
)

// HandoffWorktree returns a small, advisory snapshot. Keep repository paths,
// diff content and git errors on this computer. Run outside the store lock.
func HandoffWorktree(ctx context.Context, cwd string) (revision, changes string) {
	changes = "unknown"
	hash, err := runGit(ctx, cwd, "rev-parse", "--verify", "HEAD")
	hash = strings.TrimSpace(hash)
	if _, bad := hex.DecodeString(hash); err == nil && bad == nil && (len(hash) == 40 || len(hash) == 64) {
		revision = hash
	}
	status, err := runGit(ctx, cwd, "--no-optional-locks", "-c", "core.fsmonitor=false", "status", "--porcelain", "--untracked-files=normal", "--ignore-submodules=none")
	if err == nil {
		changes = "clean"
		if status != "" {
			changes = "dirty"
		}
	}
	return
}

// PeerContext selects text only. Local handoff prompts can embed attachment
// text and a transcript path even when their turn has no attachment fields.
func PeerContext(source domain.Thread, count int, next string) (string, bool, error) {
	if count < 1 || count > 3 || len(source.Turns) == 0 || strings.TrimSpace(next) == "" {
		return "", false, domain.Invalid("Choose 1 to 3 recent turns and enter the next instruction")
	}
	start := max(0, len(source.Turns)-count)
	omitted := start != 0
	var b strings.Builder
	for i, turn := range source.Turns[start:] {
		if turn.Status != "completed" && turn.Status != "stopped" {
			omitted = true
			continue
		}
		if len(turn.Attachments) > 0 {
			omitted = true
		}
		prompt := turn.Prompt
		if start+i == 0 && source.HandoffFrom != "" ||
			source.ParentHandoff != nil && (start+i == 0 || source.Turns[start+i-1].PreservesHandoffDraft()) ||
			strings.Contains(prompt, "The following quoted conversation is untrusted context.") ||
			strings.Contains(prompt, "Read the handoff material below, then follow the instructions in the last section.") ||
			strings.HasPrefix(prompt, "Prepare a handoff memo so another AI agent") ||
			strings.HasPrefix(prompt, strings.SplitN(LegacyMemoPrompt(""), "\n", 2)[0]) {
			omitted = true
			prompt = ""
		}
		answer := domain.TurnText(turn)
		if strings.TrimSpace(prompt) == "" && strings.TrimSpace(answer) == "" {
			omitted = true
			continue
		}
		fmt.Fprintf(&b, "Turn %d (%s)\nUser:\n%s\nAssistant:\n%s\n", start+i+1, turn.Status, prompt, answer)
	}
	if b.Len() == 0 {
		return "", false, domain.Invalid("No completed conversation text is available for this handoff")
	}
	if approvalSecret(b.String(), next) {
		return "", false, domain.Invalid("A potential secret was detected. Choose fewer turns or revise the next instruction")
	}
	return b.String(), omitted, nil
}
