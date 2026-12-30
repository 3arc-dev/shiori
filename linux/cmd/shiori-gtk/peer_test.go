package main

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/3arc-dev/shiori/internal/domain"
	"github.com/3arc-dev/shiori/internal/socketclient"

	"github.com/3arc-dev/shiori/internal/remote"
)

func TestDeviceRefreshPreservesOnlyUnchangedControls(t *testing.T) {
	old := peerDevice{ID: "peer", Scope: "full"}
	next := old
	next.LastSeenAt = "2026-01-02T00:00:00Z"
	next.Delivery = &remote.HistoryDelivery{Active: 1}
	if !sameDeviceControls(old, next) || old.detail() == next.detail() || deliveryText(old.Delivery) == deliveryText(next.Delivery) {
		t.Fatal("activity must refresh labels without replacing the scope selector")
	}
	next.Scope = "read-only"
	if sameDeviceControls(old, next) {
		t.Fatal("scope change must replace the selector and its confirmation")
	}
}

func TestSharingIdentityAndRegistration(t *testing.T) {
	target := peerTarget{Name: "stable", MachineName: "Desk", MachineID: "m", DeviceID: "d", MachinePrefix: "a1"}
	others := []peerTarget{target}
	for _, bad := range []struct{ name, prefix string }{
		{"", "a"}, {"本棚", ""}, {"Desk", "Ａ"}, {"Desk", "A1"}, {"Space", "abc"}, {strings.Repeat("x", 129), "x"},
	} {
		if identityProblem(bad.name, bad.prefix, others) == "" {
			t.Errorf("accepted invalid identity %+v", bad)
		}
	}
	if identityProblem("本棚 2", "", others) != "" || identityProblem("本棚", "B2", others) != "" {
		t.Fatal("valid explicit and derived prefixes should be accepted")
	}
	d := peerDraft{MachineID: "m", DeviceID: "d"}
	others = append(others, peerTarget{Name: "other", MachineID: "second", DeviceID: "second-device", MachineName: "Desk"})
	if target.label(others) != "Desk · m" {
		t.Fatal("ambiguous label")
	}
	others[0].MachineName = "Studio"
	got, ok := d.target(others)
	if !ok || got.label(others) != "Studio" || got.args()["name"] != "stable" {
		t.Fatal("a rename must not change the routing key")
	}
	others[0].DeviceID = "replacement"
	if _, ok := d.target(others); ok {
		t.Fatal("re-pairing rebound a saved draft")
	}
}

func TestDraftDestinationSurvivesRestartAndRequiresLiveAccess(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	target := peerTarget{Name: "desk", MachineID: "owner", DeviceID: "device"}
	w := window{sel: "draft", prefs: loadPrefs(), peerTargets: []peerTarget{target}}
	w.detail = &session{Thread: domain.Thread{ID: "source", ReadOnly: true, OwnerMachineID: "owner"}}
	dest := w.nextDestination("")
	if dest.SourceID != "source" || w.nextDestination("local-project").remote() {
		t.Fatal("new drafts must follow the synced owner only for implicit project choices")
	}
	var check peerCheck
	check.MachineID, check.Scope = "owner", "execute"
	check.Projects = []peerProject{{ID: "p1", Cwd: "/one"}, {ID: "p2", Cwd: "/two"}}
	check.Sessions = append(check.Sessions, struct{ ID, Title, Status, Provider, Cwd string }{ID: "source", Cwd: "/two"})
	dest = dest.checked(check)
	dest.Mode = "sandbox_danger_full_access"
	w.setDestination("draft", dest)
	w.prefs = loadPrefs()
	if got := w.destination("draft"); got != dest || got.ProjectID != "p2" || got.SourceID != "" || got.permission("codex") != "inherit" || w.canRunDraft(got) {
		t.Fatalf("incorrect persisted or unchecked destination %+v", got)
	}
	w.location = &peerLocation{target: target, check: &check}
	if !w.canRunDraft(dest) {
		t.Fatal("unavailable checked project")
	}
	check.Scope = "read-only"
	if w.canRunDraft(dest) {
		t.Fatal("allowed read-only send")
	}
	check.Scope = "full"
	check.Projects = check.Projects[:1]
	missing := dest.checked(check).checked(check)
	if w.canRunDraft(missing) || missing != dest {
		t.Fatal("reassigned a missing project after refresh")
	}
	check.Projects[0].Cwd = dest.Cwd
	if missing.checked(check) != dest {
		t.Fatal("reassigned a removed project by directory")
	}

	e := &editor{id: w.sel}
	w.edits, w.detail = map[string]*editor{w.sel: e}, nil
	dest.Mode = "sandbox_read_only"
	w.setDestination(e.id, dest)
	if !w.choosePeerProject(e, w.location, check.Projects[0]) {
		t.Fatal("manual project selection failed")
	}
	if cur := w.destination(e.id); cur.ProjectID != "p1" || cur.permission("codex") != dest.Mode {
		t.Fatal("project selection changed the permission mode")
	}
	w.detail = &session{Thread: domain.Thread{ID: e.id, Status: "idle"}}
	if w.choosePeerProject(e, w.location, peerProject{ID: "other"}) {
		t.Fatal("changed project of an existing session")
	}
}

func TestRemoteDraftWaitsForLocalSaveAndNeverResends(t *testing.T) {
	for _, tc := range []struct {
		name   string
		result mutation
		err    error
	}{
		{"sent", mutation{ID: "a1", Sent: true}, nil},
		{"created", mutation{ID: "a1", Problem: "not sent"}, nil},
		{"unknown", mutation{}, errors.New("timeout")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			model := "fixture"
			first := domain.Draft{Provider: "codex", Prompt: "first", Model: &model, Fast: true, Effort: domain.StringJSON("high"), Attachments: []domain.Attachment{{Text: "input"}}}
			e := &editor{cwd: "/local", value: first}
			save := e.next(false)
			if !e.submit() || e.next(false) != nil {
				t.Fatal("send overtook autosave")
			}
			e.sending.remote = &peerRun{peerTarget{Name: "desk", DeviceID: "device"}, "project", "inherit"}
			e.complete(save, mutation{ID: "local", DraftGeneration: 7}, nil)
			r := e.next(false)
			if r.method != "targets.run" || r.args["name"] != "desk" || r.args["deviceId"] != "device" || r.args["projectId"] != "project" || r.args["permissionMode"] != "inherit" || !sameDraft(first, r.args["draft"].(domain.Draft)) {
				t.Fatalf("wrong remote request %s", r.method)
			}
			e.value.Prompt = "second"
			e.complete(r, tc.result, tc.err)
			if tc.result.Sent {
				next := e.next(false)
				if next == nil || next.method != "threads.saveDraft" || next.args["expectedDraftGeneration"] != uint64(7) || next.draft.Prompt != "second" || len(next.draft.Attachments) != 0 {
					t.Fatal("lost follow-up or sent the local draft")
				}
			} else if e.problem == "" || e.remoteID != tc.result.ID || tc.result.ID != "" && e.remoteTarget.DeviceID != "device" || e.next(false) != nil || e.submit() || e.value.Prompt != "first\n\nsecond" || len(e.value.Attachments) != 1 {
				t.Fatal("lost recovery details or resubmitted an uncertain run")
			}
			if !tc.result.Sent {
				e.review(session{Thread: domain.Thread{ID: e.id}}, true)
				if e.remoteID != "" || e.remoteTarget != (peerTarget{}) || e.problem != "" {
					t.Fatal("review retained an old remote receipt")
				}
			}
		})
	}
}

func TestSyncPeerSessionWaitsForOwnerAndChecksIdentity(t *testing.T) {
	target := peerTarget{Name: "peer", MachineID: "m", DeviceID: "d"}
	for _, result := range []string{"available", "concurrent", "missed", "replacement", "wrong owner", "missing"} {
		t.Run(result, func(t *testing.T) {
			var methods []string
			call := func(ctx context.Context, method string, args, out any) error {
				methods = append(methods, method)
				switch method {
				case "sync.status":
					st := peerSync{Name: "peer", MachineID: "m", DeviceID: "d"}
					if result == "replacement" {
						st.DeviceID = "new"
					}
					*out.(*[]peerSync) = []peerSync{st}
				case "threads.list":
					if result == "missing" || result == "concurrent" && len(methods) == 2 || result == "missed" && len(methods) < 6 {
						return nil
					}
					ref := domain.ThreadRef{ThreadID: "id", MachineID: "m"}
					if result == "wrong owner" {
						ref.MachineID = "other"
					}
					*out.(*[]session) = []session{{Thread: domain.Thread{ID: "id", OwnerMachineID: ref.MachineID, Ref: &ref, ReadOnly: true}}}
				case "sync.pull":
					if (result == "concurrent" || result == "missed") && len(methods) == 3 {
						return &socketclient.RPCError{Code: "conflict", Message: "conflict: History sync is running"}
					}
				default:
					t.Fatalf("unexpected method %s", method)
				}
				return nil
			}
			err := syncPeerSession(t.Context(), call, target, "id")
			if (err == nil) != (result == "available" || result == "concurrent" || result == "missed") {
				t.Fatal(err, methods)
			}
			if result == "concurrent" && !slices.Equal(methods, []string{"sync.status", "threads.list", "sync.pull", "sync.status", "threads.list"}) {
				t.Fatal(methods)
			}
			if result == "missed" && !slices.Equal(methods, []string{"sync.status", "threads.list", "sync.pull", "sync.status", "threads.list", "sync.pull", "threads.list"}) {
				t.Fatal(methods)
			}
			if result != "concurrent" && result != "missed" && result != "missing" && slices.Contains(methods, "sync.pull") {
				t.Fatal(methods)
			}
		})
	}
}
