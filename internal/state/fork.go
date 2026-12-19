package state

import (
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/3arc-dev/shiori/internal/domain"
)

type forkPoint struct {
	From   string `json:"from"`
	TurnID string `json:"turnId"`
}

// Provider identifiers stay on the executing machine.
type CodexCheckpoint struct {
	ThreadID string `json:"threadId"`
	TurnID   string `json:"turnId"`
}

type replySettings struct {
	Provider string           `json:"provider"`
	Model    *string          `json:"model"`
	Codex    *CodexCheckpoint `json:"codex,omitempty"`
}

func (tx *Tx) inheritReplies(child *domain.Thread, point forkPoint) error {
	parent := tx.history[point.From].thread
	if parent.ID == "" || parent.OwnerMachineID != child.OwnerMachineID || parent.ID == child.ID {
		return domain.ErrConflict
	}
	turns := parent.Turns
	if findTurn(turns, point.TurnID) == nil {
		for _, old := range tx.history[point.From].replaced {
			if findTurn(old, point.TurnID) != nil {
				turns = old
				break
			}
		}
	}
	for i, turn := range turns {
		if turn.ID == point.TurnID && turn.Status == "completed" && strings.TrimSpace(domain.TurnText(turn)) != "" {
			child.ForkFrom, child.ForkTurnID = point.From, point.TurnID
			// Never append into the parent's backing array.
			child.Turns = append(turns[:i+1:i+1], child.Turns...)
			return nil
		}
	}
	return domain.ErrConflict
}

func (tx *Tx) forkSource(point forkPoint) (domain.Thread, replySettings, error) {
	var settings replySettings
	if !domain.ValidID(point.From) || !domain.ValidID(point.TurnID) {
		return domain.Thread{}, settings, domain.Invalid("Invalid fork point")
	}
	h, local, err := tx.owned(point.From)
	if err != nil {
		return domain.Thread{}, settings, err
	}
	source := domain.Thread{OwnerMachineID: tx.store.machine, Cwd: local.Cwd, AdditionalDirs: local.AdditionalDirs}
	if err := tx.inheritReplies(&source, point); err != nil {
		return domain.Thread{}, settings, err
	}
	settings, err = tx.replySettings(h, local, point.TurnID)
	return source, settings, err
}

func (tx *Tx) replySettings(h historyThread, local *localThread, turnID string) (replySettings, error) {
	settings, ok := local.Replies[turnID]
	// An inherited reply belongs to an earlier ancestor.
	for !ok && h.thread.ForkFrom != "" {
		h = tx.history[h.thread.ForkFrom]
		ancestor, err := tx.readLocal(h.thread.ID)
		if err != nil {
			return settings, err
		}
		if ancestor != nil {
			settings, ok = ancestor.Replies[turnID]
		}
	}
	if !ok {
		settings = replySettings{Provider: local.Metadata.Provider, Model: local.Model}
	}
	return settings, nil
}

func (tx *Tx) Fork(id, turnID string, now time.Time) (domain.Thread, uint64, error) {
	visible, err := tx.Get(id, nil)
	if err != nil {
		return domain.Thread{}, 0, err
	}
	if findTurn(visible.Turns, turnID) == nil {
		return domain.Thread{}, 0, domain.ErrConflict
	}
	point := forkPoint{id, turnID}
	source, settings, err := tx.forkSource(point)
	if err != nil {
		return domain.Thread{}, 0, err
	}
	return tx.SaveUIDraft(DraftInput{fork: &point, Cwd: source.Cwd, AdditionalDirs: source.AdditionalDirs,
		Draft: domain.Draft{Provider: settings.Provider, Model: settings.Model}}, now)
}

// The runners do not expose a common model token budget. Bound the inline
// request in bytes and preserve every exchange in the overflow file.
const forkInlineBytes = 128 << 10

func (tx *Tx) forkContext(id string, turns []domain.Turn, draft domain.Draft) (string, error) {
	const header = "## Conversation through the selected reply (quoted history)\n\n"
	var body strings.Builder
	offsets := make([]int, len(turns))
	for i, t := range turns {
		offsets[i] = body.Len()
		fmt.Fprintf(&body, "### User\n%s\n\n### Assistant\n", t.Prompt)
		for _, event := range t.Events {
			switch event["type"] {
			case "text":
				text, _ := event["text"].(string)
				body.WriteString(text)
			case "raw":
				if prompt, ok := event["prompt"].(string); ok && event["subtype"] == "steer" {
					fmt.Fprintf(&body, "\n\n### User\n%s\n\n### Assistant\n", prompt)
				}
			}
		}
		body.WriteString("\n\n")
	}
	budget := forkInlineBytes - len(domain.PromptText(draft.Prompt, draft.Attachments)) - len(header) - len("## Current instructions\n\n")
	if body.Len() <= budget {
		return header + body.String(), nil
	}
	path := filepath.Join(tx.store.root, "local", "forks", id+".md")
	notice := fmt.Sprintf("Full conversation through this reply: %q. Read earlier messages there as needed.\n\n", path)
	budget -= len(notice)
	if budget <= 0 {
		return "", domain.Invalid("The instruction is too long to include a fork reference")
	}
	if err := writeFile(path, []byte(body.String()), false); err != nil {
		return "", fmt.Errorf("Could not save the fork transcript: %w", err)
	}
	text := body.String()
	for _, offset := range offsets {
		if len(text)-offset <= budget {
			return header + notice + text[offset:], nil
		}
	}
	// Even a single reply may exceed the input budget.
	tail := text[len(text)-budget:]
	for len(tail) > 0 && tail[0]&0xc0 == 0x80 {
		tail = tail[1:]
	}
	return header + notice + tail, nil
}
