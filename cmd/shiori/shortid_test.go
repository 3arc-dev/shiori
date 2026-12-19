package main

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/3arc-dev/shiori/internal/domain"
)

func TestCLIShortSessionID(t *testing.T) {
	f := newFixture(t)
	threadID := runCompletedThread(t, f, "First question")

	var listed []struct {
		ID      string `json:"id"`
		ShortID string `json:"shortId"`
	}
	if err := json.Unmarshal(f.call("list", "--json"), &listed); err != nil {
		t.Fatal(err)
	}
	if len(listed) != 1 || listed[0].ID != threadID || len(listed[0].ShortID) < domain.MinShortIDLength {
		t.Fatalf("unexpected list --json output: %+v", listed)
	}
	shortID := listed[0].ShortID
	if !strings.HasPrefix(strings.ToLower(threadID), shortID) {
		t.Fatalf("shortId %q is not a prefix of %q", shortID, threadID)
	}

	// show accepts both bare and '#'-prefixed short IDs.
	for _, ref := range []string{shortID, "#" + shortID, strings.ToUpper(shortID)} {
		out := strings.TrimSpace(string(f.call("show", ref)))
		if out != "reply First question" {
			t.Fatalf("show %s = %q, want %q", ref, out, "reply First question")
		}
	}

	// run --session accepts short ID and appends a second turn to the same thread.
	var second domain.Thread
	if err := json.Unmarshal(f.call("run", "--session", "#:"+shortID, "--json", "Follow-up instruction"), &second); err != nil {
		t.Fatal(err)
	}
	if second.ID != threadID || len(second.Turns) != 2 || second.ShortID != shortID {
		t.Fatalf("unexpected thread after short ID run: id=%s turns=%d shortId=%q", second.ID, len(second.Turns), second.ShortID)
	}

	// wait accepts short ID as well.
	if body := strings.TrimSpace(string(f.call("wait", shortID, "--timeout", "5"))); body != "reply Follow-up instruction" {
		t.Fatalf("wait %s = %q, want %q", shortID, body, "reply Follow-up instruction")
	}
}
