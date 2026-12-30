package main

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/3arc-dev/shiori/internal/domain"
)

func TestPeerHandoffSources(t *testing.T) {
	source := func(id, owner, status string) session {
		return session{Thread: domain.Thread{ID: id, ShortID: "ab", OwnerMachineID: owner, Status: status}, FinishedTurnCount: 1}
	}
	rewound, queued := source("rewound", "local", "idle"), source("queued", "other", "stopped")
	rewound.RewindTurnID, queued.QueuedCount = "turn", 1
	var sources []session
	for _, s := range []session{
		rewound, queued,
		source("abc1", "local", "idle"),
		source("abc2", "target", "idle"),
		source("abc3", "local", "running"),
		source("abc4", "other", "stopped"),
		source("abc5", "local", "error"),
		source("abc6", "local", "draft"),
	} {
		if s.canHandoffTo("target") {
			sources = append(sources, s)
		}
	}
	if len(sources) != 2 || sources[0].ID != "abc1" || sources[1].ID != "abc4" || sources[1].OwnerMachineID != "other" {
		t.Fatalf("unexpected sources: %+v", sources)
	}
}

func TestPeerHandoffActions(t *testing.T) {
	var v handoffPreview
	if err := json.Unmarshal([]byte(`{"handoffId":"h","digest":"hash","id":"child","prompt":"full prompt","draftGeneration":18446744073709551615}`), &v); err != nil {
		t.Fatal(err)
	}
	for state, want := range map[string]string{
		"preview": "accept", "missing": "accept", "pending": "accept", "accepted": "send",
		"changed": "", "deleted": "", "sent": "", "unknown": "",
	} {
		v.State = state
		if got := v.action(); got != want {
			t.Errorf("%s: got %q, want %q", state, got, want)
		}
	}
	target := peerTarget{Name: "target", DeviceID: "device"}
	want := params{"name": "target", "deviceId": "device", "handoffId": "h"}
	for _, action := range []string{"check", "accept", "send"} {
		want["action"] = action
		switch action {
		case "accept":
			want["digest"] = "hash"
		case "send":
			want["id"], want["draftGeneration"] = "child", ^uint64(0)
		}
		if got := v.args(target, action); !reflect.DeepEqual(got, want) {
			t.Errorf("%s: got %#v, want %#v", action, got, want)
		}
	}
	v.State = "accepted"
	v.DraftGeneration = nil
	if v.action() != "" {
		t.Error("allowed sending without a draft generation")
	}
}
