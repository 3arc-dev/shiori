package cli

import (
	"errors"
	"fmt"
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

func controlLive(t *testing.T, c *connect.Client, l liveSession, action string, extra map[string]string, want string) controlResult {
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
	if l := read(); l.CanSend || l.Problem != "mode" {
		t.Fatal(l)
	}
	must(to.SetRemoteProjectInherit(project.ID, true))
	must(socketapi.Call(t.Context(), c, "sync.pull", map[string]string{"name": target.Name, "deviceId": target.DeviceID}, nil))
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
	prompt := map[string]string{"prompt": "new instruction"}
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
	sent := controlLive(t, c, read(), "send", prompt, "accepted")
	running := read()
	if running.CanSend || !running.CanStop || !running.CanEnqueue || running.CanAnswer || running.TurnID != sent.TurnID || len(running.Turns) != 2 || running.Turns[1].Prompt != prompt["prompt"] {
		t.Fatal(running)
	}
	controlLive(t, c, fresh, "send", prompt, "rejected")
	controlLive(t, c, before, "stop", nil, "rejected")
	controlLive(t, c, before, "enqueue", prompt, "rejected")
	must(to.SetRemoteProjectExecution(project.ID, false))
	controlLive(t, c, running, "stop", nil, "rejected")
	controlLive(t, c, running, "enqueue", prompt, "rejected")
	must(to.SetRemoteProjectExecution(project.ID, true))
	q := controlLive(t, c, running, "enqueue", map[string]string{"prompt": "one queued message"}, "accepted")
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
	pairDesktop(t, c, devices, offer, target.Name)
	controlLive(t, c, previous, "send", prompt, "rejected")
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
	from, to := syncStore(t), liveOwner(t)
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
	var deny string
	for _, option := range a.Options {
		if option.OptionID == "allow" || option.OptionID == "reject" {
			t.Fatal("leaked provider option")
		}
		if option.Name == "Deny" {
			if option.Kind != "reject_once" {
				t.Fatalf("approval kind lost: %+v", option)
			}
			deny = option.OptionID
		}
	}
	if a.RequestID == "req-1" || deny == "" {
		t.Fatal(a)
	}
	controlLive(t, c, l, "answer", map[string]string{"requestId": a.RequestID, "optionId": "allow"}, "rejected")
	answer := map[string]string{"requestId": a.RequestID, "optionId": deny}
	must(devices.SetScope(target.DeviceID, wire.Execute))
	if current := readLive(t, c, ref); current.CanAnswer {
		t.Fatal(current)
	}
	controlLive(t, c, l, "answer", answer, "rejected")
	// The settings view shares the pending operation with the session view.
	// A definitive rejection must not strand either control after a downgrade.
	args := map[string]string{"name": target.Name, "deviceId": target.DeviceID, "id": l.ID, "turnId": l.TurnID, "requestId": a.RequestID, "optionId": deny}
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
	if !strings.Contains(string(b), "answered reject") {
		t.Fatalf("not delivered: %s", b)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatal("masked approval allowed")
	}
	controlLive(t, c, l, "answer", answer, "rejected")
}
