package cli

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect/v2"
	"github.com/3arc-dev/shiori/internal/app"
	"github.com/3arc-dev/shiori/internal/domain"
	"github.com/3arc-dev/shiori/internal/remote"
	"github.com/3arc-dev/shiori/internal/runner"
	"github.com/3arc-dev/shiori/internal/socketapi"
	"github.com/3arc-dev/shiori/internal/state"
	"github.com/3arc-dev/shiori/internal/wire"
)

// The runner re-execs the current binary for its startup gate. Dispatch the
// fake provider just as the CLI does instead of running this test suite again.
func TestMain(m *testing.M) {
	if len(os.Args) > 1 && (os.Args[1] == "_agy-child" || os.Args[1] == "_provider-child") {
		var err error
		switch {
		case os.Args[1] == "_agy-child" && os.Getenv("SHIORI_AGY_BIN") != "":
			err = runner.ACPChild(os.Args[2:])
		case os.Args[1] == "_provider-child" && len(os.Args) == 3 && os.Getenv("SHIORI_"+strings.ToUpper(os.Args[2])+"_BIN") != "":
			err = runner.ProviderChild(os.Args[2:])
		default:
			os.Exit(1)
		}
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func readLive(t *testing.T, c *connect.Client, ref liveRef) liveSession {
	t.Helper()
	var l liveSession
	if err := socketapi.Call(t.Context(), c, "targets.live", ref, &l); err != nil {
		t.Fatal(err)
	}
	if l.liveRef != ref {
		t.Fatalf("wrong selection: %+v", l)
	}
	return l
}

func controlLive(t *testing.T, c *connect.Client, l liveSession, action string, extra map[string]any, want string) controlResult {
	t.Helper()
	p := map[string]any{"machineId": l.MachineID, "id": l.ID, "name": l.Name, "deviceId": l.DeviceID, "turnId": l.TurnID, "provider": l.Provider, "permissionMode": l.PermissionMode, "draftGeneration": l.DraftGeneration, "action": action}
	for k, v := range extra {
		p[k] = v
	}
	var out controlResult
	if err := socketapi.Call(t.Context(), c, "targets.control", p, &out); err != nil || out.Outcome != want {
		t.Fatalf("%s: got %+v %v, want %s", action, out, err, want)
	}
	return out
}

func liveOwner(t *testing.T) *state.Store {
	t.Helper()
	// Leave room for the provider's per-session approval socket on macOS.
	root, err := os.MkdirTemp("/tmp", "shiori-live-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(root) })
	s, err := state.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestLiveDesktopControls(t *testing.T) {
	from, to := syncStore(t), liveOwner(t)
	fake := filepath.Join(t.TempDir(), "codex")
	must := func(e error) {
		t.Helper()
		if e != nil {
			t.Fatal(e)
		}
	}
	must(os.WriteFile(fake, []byte("#!/bin/sh\nexec /bin/sleep 20\n"), 0700))
	t.Setenv("SHIORI_CODEX_BIN", fake)
	t.Setenv("SHIORI_QUOTA_BIN", "/bin/false")
	must(ensureMachineIdentity(to, "studio"))
	id := syncSession(t, to, "first answer")
	project, err := to.SaveProject("", domain.Project{Name: "owner", Cwd: to.Root()})
	must(err)
	ui, err := app.NewUI(t.Context(), to, func(error) {})
	must(err)
	t.Cleanup(ui.Close)
	devices, offer := peerGateway(t, to, ui)
	c := peerDesktop(t, from)
	ref := liveRef{to.MachineID(), id}
	read := func() liveSession { return readLive(t, c, ref) }
	if l := read(); l.Problem != "unpaired" || l.Online {
		t.Fatal(l)
	}
	target := pairDesktop(t, c, devices, offer, "studio")
	if l := read(); !l.Online || l.Scope != wire.Full || l.Name != "studio" || l.CanSend || l.Problem != "project" || len(l.Turns) != 1 || l.Turns[0].Output != "first answer" {
		t.Fatal(l)
	}
	must(to.SetRemoteProjectExecution(project.ID, true))
	if l := read(); !l.CanSend || l.Problem != "" || l.PermissionMode != "inherit" {
		t.Fatal(l)
	}
	must(socketapi.Call(t.Context(), c, "sync.pull", map[string]string{"name": target.Name, "deviceId": target.DeviceID}, nil))
	var rows []ownerLabel
	must(socketapi.Call(t.Context(), c, "threads.list", nil, &rows))
	if len(rows) != 1 || rows[0] != (ownerLabel{"studio", "s"}) {
		t.Fatal(rows)
	}
	reverseDevices, reverseOffer := peerGateway(t, from, nil)
	reverse := peerDesktop(t, to)
	back := pairDesktop(t, reverse, reverseDevices, reverseOffer, "back")
	registration, err := remote.LoadTarget(to.Root(), back.Name)
	must(err)
	client := remote.NewClient(registration)
	defer client.Close()
	rows = nil
	must(client.RPC(t.Context(), "threads.list", nil, &rows))
	if len(rows) != 1 || rows[0] != (ownerLabel{Prefix: "s"}) {
		t.Fatal(rows)
	}
	before := read()
	if !before.CanSend || before.DraftGeneration != 0 {
		t.Fatal(before)
	}
	// An edit between displaying and submitting is a conflict. A refreshed
	// continuation must leave both the owner's text and attachments alone.
	must(to.Update(func(tx *state.Tx) error {
		_, _, err := tx.SaveDraft(state.DraftInput{ID: id, Draft: domain.Draft{Provider: "codex", Prompt: "owner only", Attachments: []domain.Attachment{{Text: "private attachment"}}}}, time.Now())
		return err
	}))
	prompt := map[string]any{"prompt": "new instruction"}
	controlLive(t, c, before, "send", prompt, "rejected")
	fresh := read()
	if !fresh.CanSend || fresh.DraftGeneration == 0 {
		t.Fatal(fresh)
	}
	must(devices.SetScope(target.DeviceID, wire.ReadOnly))
	controlLive(t, c, fresh, "send", prompt, "rejected")
	if l := read(); l.CanSend || l.Problem != "scope" || l.Scope != wire.ReadOnly {
		t.Fatal(l)
	}
	must(devices.SetScope(target.DeviceID, wire.Execute))
	execute := read()
	if !execute.CanChangeModel || execute.CanRewind {
		t.Fatal(execute)
	}
	controlLive(t, c, execute, "send", map[string]any{"prompt": "invalid", "effort": "bogus"}, "rejected")
	sent := controlLive(t, c, execute, "send", map[string]any{"prompt": prompt["prompt"], "model": "test-model", "effort": "high", "fast": true}, "accepted")
	running := read()
	if running.Model != "test-model" || running.Effort != "high" || !running.Fast || running.CanSend || !running.CanStop || !running.CanEnqueue || running.CanAnswer || running.TurnID != sent.TurnID || len(running.Turns) != 2 || running.Turns[1].Prompt != prompt["prompt"] {
		t.Fatal(running)
	}
	controlLive(t, c, fresh, "send", prompt, "rejected")
	controlLive(t, c, before, "stop", nil, "rejected")
	controlLive(t, c, before, "enqueue", prompt, "rejected")
	must(to.SetRemoteProjectExecution(project.ID, false))
	controlLive(t, c, running, "stop", nil, "rejected")
	controlLive(t, c, running, "enqueue", prompt, "rejected")
	must(to.SetRemoteProjectExecution(project.ID, true))
	q := controlLive(t, c, running, "enqueue", map[string]any{"prompt": "one queued message"}, "accepted")
	if l := read(); l.QueuedCount != 1 || q.MessageID == "" {
		t.Fatal(l, q)
	}
	controlLive(t, c, running, "stop", nil, "accepted")
	deadline := time.Now().Add(5 * time.Second)
	for len(ui.ActiveTurns()) != 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if l := read(); l.CanStop || l.Status != "stopped" {
		t.Fatal(l)
	}
	must(to.Read(func(tx *state.Tx) error {
		owner, err := tx.Get(id, nil)
		if err == nil && (owner.Draft == nil || owner.Draft.Prompt != "owner only" || len(owner.Draft.Attachments) != 1 || owner.Draft.Attachments[0].Text != "private attachment" || len(owner.Turns) != 2 || len(owner.Turns[1].Attachments) > 0 || len(owner.QueuedMessages) != 1 || owner.QueuedMessages[0].RemoteDeviceID != target.DeviceID) {
			t.Fatalf("owner changed: %+v", owner)
		}
		return err
	}))
	must(from.Read(func(tx *state.Tx) error {
		replica, err := tx.Get(id, nil)
		if err == nil && (!replica.ReadOnly || replica.Draft != nil || len(replica.Turns) != 1 || len(replica.QueuedMessages) != 0) {
			t.Fatalf("replica mutated: %+v", replica)
		}
		return err
	}))
	previous := read()
	second := pairDesktop(t, c, devices, offer, "different")
	if l := read(); l.Online || l.Problem != "ambiguous" {
		t.Fatal(l)
	}
	controlLive(t, c, previous, "send", prompt, "rejected")
	must(remote.RemoveTarget(from.Root(), second.Name))
	must(remote.RemoveTarget(from.Root(), target.Name))
	replacement := pairDesktop(t, c, devices, offer, target.Name)
	controlLive(t, c, previous, "send", prompt, "rejected")
	current := read()
	must(devices.Revoke(replacement.DeviceID))
	if l := read(); l.Online || l.CanSend {
		t.Fatal(l)
	}
	controlLive(t, c, current, "send", prompt, "rejected")
}

func TestLiveUncertainReplies(t *testing.T) {
	p := targetControl{liveRef: liveRef{ID: "session"}, Action: "enqueue", TurnID: "current"}
	for _, err := range []error{errors.New("reply lost"), &socketapi.Error{Code: "internal"}, &socketapi.Error{Code: "response_too_large"}, nil} {
		if got := controlOutcome(p, p.ID, "", "", err); got.Outcome != "unknown" {
			t.Fatal(got)
		}
	}
	if got := controlOutcome(p, p.ID, "", "", &socketapi.Error{Code: "forbidden"}); got.Outcome != "rejected" {
		t.Fatal(got)
	}
	p.Action = "send"
	if got := controlOutcome(p, p.ID, p.TurnID, "", nil); got.Outcome != "unknown" {
		t.Fatal(got)
	}
}

func TestLiveDesktopApproval(t *testing.T) {
	a, b := liveOwner(t), liveOwner(t)
	if err := ensureMachineIdentity(b, "lab"); err != nil {
		t.Fatal(err)
	}
	t.Run("forward", func(t *testing.T) { exerciseLiveApproval(t, a, b, "reject") })
	t.Run("reverse", func(t *testing.T) { exerciseLiveApproval(t, b, a, "allow") })
}

func exerciseLiveApproval(t *testing.T, from, to *state.Store, choice string) {
	must := func(e error) {
		t.Helper()
		if e != nil {
			t.Fatal(e)
		}
	}
	exe, err := os.Executable()
	must(err)
	trace := filepath.Join(to.Root(), "trace")
	marker := filepath.Join(to.Root(), "executed")
	agent := filepath.Join(to.Root(), "fake-agy")
	must(os.WriteFile(agent, []byte(fmt.Sprintf("#!/bin/sh\nexec %q -test.run='^TestMaskedAgyProcess$' -- %q %q", exe, trace, marker)), 0700))
	t.Setenv("SHIORI_AGY_BIN", agent)
	t.Setenv("SHIORI_QUOTA_BIN", "/bin/false")
	t.Setenv("SHIORI_DISABLED_PROVIDERS", "")
	project, err := to.SaveProject("", domain.Project{Name: "lab", Cwd: to.Root()})
	must(err)
	must(to.SetRemoteProjectExecution(project.ID, true))
	ui, err := app.NewUI(t.Context(), to, func(error) {})
	must(err)
	t.Cleanup(ui.Close)
	devices, offer := peerGateway(t, to, ui)
	c := peerDesktop(t, from)
	target := pairDesktop(t, c, devices, offer, "lab")
	var session domain.Thread
	var gen uint64
	must(to.Update(func(tx *state.Tx) error {
		var err error
		session, gen, err = tx.SaveDraft(state.DraftInput{Cwd: to.Root(), Draft: domain.Draft{Prompt: "masked fixture", Provider: "agy"}}, time.Now())
		return err
	}))
	turnID, err := ui.Send(session.ID, gen)
	must(err)
	must(socketapi.Call(t.Context(), c, "sync.pull", map[string]string{"name": target.Name, "deviceId": target.DeviceID}, nil))
	ref := liveRef{to.MachineID(), session.ID}
	deadline := time.Now().Add(12 * time.Second)
	l := readLive(t, c, ref)
	for l.Status != "waiting_permission" && time.Now().Before(deadline) && l.Status == "running" {
		time.Sleep(25 * time.Millisecond)
		l = readLive(t, c, ref)
	}
	if l.TurnID != turnID || !l.CanAnswer || len(l.Approvals) != 1 || len(l.Approvals[0].Options) == 0 {
		b, _ := os.ReadFile(trace)
		t.Fatalf("approval not safely projected: %+v %s", l, b)
	}
	a := l.Approvals[0]
	var selected string
	for _, option := range a.Options {
		if option.OptionID == "allow" || option.OptionID == "reject" {
			t.Fatal("leaked provider option")
		}
		if option.Kind == choice+"_once" {
			if option.Name != map[string]string{"allow": "Allow", "reject": "Deny"}[choice] {
				t.Fatalf("approval kind lost: %+v", option)
			}
			selected = option.OptionID
		}
	}
	if a.RequestID == "req-1" || selected == "" {
		t.Fatal(a)
	}
	controlLive(t, c, l, "answer", map[string]any{"requestId": a.RequestID, "optionId": "allow"}, "rejected")
	answer := map[string]any{"requestId": a.RequestID, "optionId": selected}
	must(devices.SetScope(target.DeviceID, wire.Execute))
	if current := readLive(t, c, ref); current.CanAnswer {
		t.Fatal(current)
	}
	controlLive(t, c, l, "answer", answer, "rejected")
	// The settings view shares the pending operation with the session view.
	// A definitive rejection must not strand either control after a downgrade.
	args := map[string]string{"name": target.Name, "deviceId": target.DeviceID, "id": l.ID, "turnId": l.TurnID, "requestId": a.RequestID, "optionId": selected}
	var rpc *socketapi.Error
	if err := socketapi.Call(t.Context(), c, "targets.answer", args, nil); !errors.As(err, &rpc) || rpc.Code != "forbidden" {
		t.Fatalf("settings lost the owner's refusal: %v", err)
	}
	must(devices.SetScope(target.DeviceID, wire.Full))
	controlLive(t, c, l, "answer", answer, "accepted")
	for len(ui.ActiveTurns()) != 0 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	b, err := os.ReadFile(trace)
	must(err)
	if strings.Count(string(b), "answered "+choice) != 1 {
		t.Fatalf("not delivered: %s", b)
	}
	if _, err := os.Stat(marker); (choice == "reject" && !os.IsNotExist(err)) || (choice == "allow" && err != nil) {
		t.Fatal("unexpected approval result", err)
	}
	controlLive(t, c, l, "answer", answer, "rejected")

	// Continue the same session in both directions, without waiting for another pull.
	sent := controlLive(t, c, readLive(t, c, ref), "send", map[string]any{"prompt": "follow up"}, "accepted")
	running := readLive(t, c, ref)
	if running.TurnID != sent.TurnID {
		t.Fatal(running)
	}
	controlLive(t, c, running, "enqueue", map[string]any{"prompt": "later"}, "accepted")
	controlLive(t, c, running, "stop", nil, "accepted")
}

func TestOwnerLabels(t *testing.T) {
	threads := []domain.Thread{{OwnerMachineID: "here"}, {OwnerMachineID: "hub1"}, {OwnerMachineID: "hub2"}}
	targets := []remote.Target{{MachineID: "1", Name: "daidai"}, {MachineID: "2", Name: "desktop"}, {MachineID: "3", Name: "marrony"}}
	labels := ownerLabels("here", threads, targets)
	if len(labels) != 5 || labels["1"].Name != "daidai" || labels["2"].Name != "desktop" || labels["hub1"].Name != "hub1" {
		t.Fatal(labels)
	}
	targets[1].Name = "hub1"
	labels = ownerLabels("here", threads, targets)
	if duplicate := ownerLabels("here", threads, append(targets, remote.Target{MachineID: "1", Name: "other"})); duplicate["1"].Name != "1" {
		t.Fatal(duplicate)
	}
	if labels["hub1"].Name == labels["2"].Name {
		t.Fatal(labels)
	}
}

func TestLiveHistoryAndRewind(t *testing.T) {
	from, to := syncStore(t), liveOwner(t)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(ensureMachineIdentity(to, "lab"))
	project, err := to.SaveProject("", domain.Project{Name: "lab", Cwd: to.Root()})
	must(err)
	must(to.SetRemoteProjectExecution(project.ID, true))
	for _, bin := range []string{"PI", "CLAUDE", "CURSOR", "AGY", "QUOTA", "CODEX"} {
		t.Setenv("SHIORI_"+bin+"_BIN", "/bin/false")
	}
	t.Setenv("CODEX_HOME", to.Root())
	must(os.WriteFile(filepath.Join(to.Root(), "models_cache.json"), []byte(`{"models":[{"slug":"demo","display_name":"Demo","visibility":"list","supported_reasoning_levels":[{"effort":"high"}]}]}`), 0600))
	ui, err := app.NewUI(t.Context(), to, func(error) {})
	must(err)
	t.Cleanup(ui.Close)
	var id, first string
	prompt := func(i int) string {
		if i == 1 {
			return strings.Repeat("x", mobileTextLimit+1)
		}
		return fmt.Sprint(i)
	}
	for i := range 15 {
		must(to.Update(func(tx *state.Tx) error {
			now := time.Now()
			thread, gen, err := tx.SaveDraft(state.DraftInput{ID: id, Cwd: to.Root(), Draft: domain.Draft{Provider: "codex", Prompt: prompt(i), Attachments: []domain.Attachment{{Text: "original"}}}}, now)
			if err != nil {
				return err
			}
			id = thread.ID
			run, err := tx.StartCLI(id, gen, runner.Identity{PID: 2, PGID: 2, StartedAt: "fixture"}, now)
			if err != nil {
				return err
			}
			if i == 0 {
				first = run.Run.TurnID
			}
			return tx.SaveOutput(id, run.Run.ID, []state.Event{{ID: "out", Value: domain.Event{"type": "text", "text": "reply"}}}, nil, &state.End{TurnID: run.Run.TurnID, Status: "completed"}, now)
		}))
	}
	must(to.Update(func(tx *state.Tx) error {
		if err := tx.SetArchive(id, true, time.Now()); err != nil {
			return err
		}
		if err := tx.SetArchive(id, false, time.Now()); err != nil {
			return err
		}
		_, _, err := tx.SaveDraft(state.DraftInput{ID: id, Fast: new(true), Draft: domain.Draft{Provider: "codex", Model: new("demo"), Effort: domain.StringJSON("high"), Prompt: "owner only", Attachments: []domain.Attachment{{Text: "private"}}}}, time.Now())
		return err
	}))
	devices, offer := peerGateway(t, to, ui)
	c := peerDesktop(t, from)
	target := pairDesktop(t, c, devices, offer, "lab")
	ref := liveRef{to.MachineID(), id}
	read := func() liveSession { return readLive(t, c, ref) }
	l := read()
	if !l.CanRewind || !l.CanChangeModel || len(l.Turns) != 3 || !l.HasMoreTurns || l.Models != nil {
		t.Fatal(l)
	}
	var all liveSession
	must(socketapi.Call(t.Context(), c, "targets.live", liveRequest{ref, first, true}, &all))
	if len(all.Turns) != 15 || all.HasMoreTurns || all.Models == nil || len(all.Models.Codex) != 1 || all.Models.Codex[0].ID != "demo" {
		t.Fatal(all, all.Models)
	}
	for i, turn := range all.Turns {
		if turn.Prompt != mobileText(prompt(i), new(bool)) || turn.Output != "reply" || turn.SentAt == "" || len(turn.Events) == 0 {
			t.Fatal(turn)
		}
	}
	rewind := map[string]any{"targetTurnId": first}
	must(devices.SetScope(target.DeviceID, wire.Execute))
	controlLive(t, c, l, "rewind", rewind, "rejected")
	must(devices.SetScope(target.DeviceID, wire.Full))
	controlLive(t, c, l, "rewind", rewind, "accepted")
	pending := read()
	if pending.TurnID != l.TurnID || pending.RewindTurnID != first || pending.Model != "demo" || pending.Effort != "high" || !pending.Fast || pending.RewindPrompt != "0" || !pending.CanSend || !pending.CanUndoRewind || pending.CanRewind || len(pending.Turns) != 0 {
		t.Fatal(pending)
	}
	must(devices.SetScope(target.DeviceID, wire.Execute))
	hidden := read()
	if hidden.CanSend || hidden.CanUndoRewind || hidden.RewindTurnID != "" || hidden.RewindPrompt != "" || len(hidden.Turns) != 3 {
		t.Fatal(hidden)
	}
	controlLive(t, c, pending, "undoRewind", nil, "rejected")
	registration, err := remote.LoadTarget(from.Root(), target.Name)
	must(err)
	client := remote.NewClient(registration)
	defer client.Close()
	var detail ownerSession
	must(client.RPC(t.Context(), "threads.getMobile", map[string]string{"id": id}, &detail))
	if detail.Draft != nil || detail.RewindTurnID != "" {
		t.Fatal("rewind leaked")
	}
	if err := client.RPC(t.Context(), "threads.send", map[string]any{"id": id, "draftGeneration": pending.DraftGeneration}, nil); err == nil {
		t.Fatal("sent rewind without Full")
	}
	must(devices.SetScope(target.DeviceID, wire.Full))
	controlLive(t, c, pending, "undoRewind", nil, "accepted")
	restored := read()
	if !restored.CanRewind || restored.DraftGeneration == l.DraftGeneration {
		t.Fatal(restored)
	}
	t.Setenv("SHIORI_STATE_DIR", from.Root())
	run := func(action string, args ...string) {
		t.Helper()
		command := append([]string{"remote", action, "--target", target.Name, id}, args...)
		must(Run(t.Context(), command, strings.NewReader(""), io.Discard, io.Discard))
	}
	run("rewind", all.Turns[1].ID)
	if clipped := read(); clipped.CanSend || !clipped.CanUndoRewind || clipped.Problem != "rewind" {
		t.Fatal("a clipped prompt must only allow undo")
	}
	run("undo-rewind")
	run("rewind", first)
	controlLive(t, c, pending, "send", map[string]any{"prompt": "stale"}, "rejected")
	pending = read()
	controlLive(t, c, pending, "send", map[string]any{"prompt": "edited", "model": "", "effort": "", "fast": false}, "accepted")
	must(to.Read(func(tx *state.Tx) error {
		owner, err := tx.Get(id, nil)
		if err != nil {
			return err
		}
		if len(owner.Turns) != 1 || owner.Turns[0].Prompt != "edited" || len(owner.Turns[0].Attachments) != 1 || owner.Turns[0].Attachments[0].Text != "original" || owner.Draft == nil || owner.Draft.Prompt != "owner only" || len(owner.Draft.Attachments) != 1 || owner.Draft.Attachments[0].Text != "private" || owner.Model != nil || owner.Fast == nil || *owner.Fast || domain.StringValue(owner.Effort) != nil {
			t.Fatal(owner)
		}
		return nil
	}))
}

func TestLiveOlderOwnerRejectsSettings(t *testing.T) {
	var l liveSession
	l.populate(ownerSession{targetSession: targetSession{Provider: "codex", Status: "idle"}, DeviceScope: wire.Full, Turns: []mobileTurn{{ID: "latest"}}})
	p := targetControl{Action: "send", TurnID: "latest", Provider: "codex", DraftGeneration: new(uint64), Prompt: "hello"}
	if !l.allows(p) || l.CanRewind || l.CanChangeModel {
		t.Fatal(l)
	}
	p.Fast = new(bool)
	if l.allows(p) {
		t.Fatal("unsupported explicit false was ignored")
	}
}
