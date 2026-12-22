package domain

import (
	"strings"
	"testing"
)

func TestReplySummaryContinuationBytes(t *testing.T) {
	text, truncated, _ := ReplySummary(strings.Repeat("\x80", 4097))
	if text != "" || !truncated {
		t.Fatalf("length=%d truncated=%v", len(text), truncated)
	}
}
