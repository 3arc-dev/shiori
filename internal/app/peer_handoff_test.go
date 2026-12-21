package app

import (
	"github.com/3arc-dev/shiori/internal/domain"
	"strings"
	"testing"
)

func TestPeerContextExcludesPrivateMaterial(t *testing.T) {
	source := domain.Thread{Turns: []domain.Turn{
		{Status: "completed", Prompt: "Continue the work from session x\nRead the handoff material below, then follow the instructions in the last section.\nprivate transcript path", Events: []domain.Event{{"type": "text", "text": "previous answer"}}},
		{Status: "completed", Prompt: MemoPrompt("claude"), Events: []domain.Event{{"type": "text", "text": "notes"}}},
		{Status: "stopped", Prompt: "current prompt", Attachments: []domain.Attachment{{Text: "private attachment"}}, Events: []domain.Event{{"type": "tool", "text": "private input"}, {"type": "thought", "text": "private thought"}, {"type": "text", "text": "current answer"}}},
	}}
	body, omitted, err := PeerContext(source, 3, "next")
	if err != nil || !omitted || strings.Contains(body, "private") || strings.Contains(body, "handoff memo") || !strings.Contains(body, "current prompt") || !strings.Contains(body, "current answer") {
		t.Fatal(body, omitted, err)
	}
	if _, _, err = PeerContext(source, 1, "ghp_"+strings.Repeat("Ab71fEz4V3gL", 3)); err == nil || !strings.Contains(err.Error(), "secret") {
		t.Fatal(err)
	}
}

func TestPeerContextSkipsEditedHandoffAfterQueue(t *testing.T) {
	source := domain.Thread{ParentHandoff: &domain.HandoffLink{}, Turns: []domain.Turn{
		{Status: "completed", Prompt: "queued first", Events: []domain.Event{{"type": "status", "preservesHandoffDraft": true}}},
		{Status: "completed", Prompt: "edited private context", Events: []domain.Event{{"type": "text", "text": "public answer"}}},
		{Status: "completed", Prompt: "ordinary follow-up"},
	}}
	body, omitted, err := PeerContext(source, 2, "next")
	if err != nil || !omitted || strings.Contains(body, "private") || !strings.Contains(body, "public answer") || !strings.Contains(body, "ordinary follow-up") {
		t.Fatal(body, omitted, err)
	}
}
