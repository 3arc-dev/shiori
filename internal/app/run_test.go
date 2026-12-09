package app

import (
	"testing"

	"github.com/3arc-dev/shiori/internal/domain"
)

func TestEventBufferCoalescesTextAndReusesToolID(t *testing.T) {
	b := newEventBuffer()
	for i := 0; i < 10000; i++ {
		b.add("", domain.Event{"type": "text", "text": "a"})
	}
	b.add("tool:1", domain.Event{"type": "tool", "name": "shell", "status": "running"})
	if len(b.pending) != 2 || len(b.pending[0].Value["text"].(string)) != 10000 {
		t.Fatal("text was not batched")
	}
	toolID := b.pending[1].ID
	startedAt, ok := b.pending[1].Value["startedAt"].(string)
	if !ok || startedAt == "" {
		t.Fatalf("expected startedAt on tool event, got %#v", b.pending[1].Value)
	}
	b.clear()
	b.add("tool:1", domain.Event{"type": "tool", "name": "shell", "status": "completed"})
	if len(b.pending) != 1 || b.pending[0].ID != toolID {
		t.Fatal("tool update did not reuse its event ID")
	}
	if got := b.pending[0].Value["startedAt"]; got != startedAt {
		t.Fatalf("startedAt changed across updates: got %v want %v", got, startedAt)
	}
}
