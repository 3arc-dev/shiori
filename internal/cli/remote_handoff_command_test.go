package cli

import (
	"reflect"
	"strings"
	"testing"

	"github.com/3arc-dev/shiori/internal/remote"
	"github.com/3arc-dev/shiori/internal/socketapi"
)

func TestRemoteHandoffRequest(t *testing.T) {
	const id = "7f4bf5e7-8075-40fc-b2d2-cde62fe718b0"
	const child = "aaaaaaaa-1234-4abc-88ab-0123456789ab"
	const instruction = "Continue here.\n  Keep indentation.\n"
	digest := strings.Repeat("ab", 32)
	target := remote.Target{Name: "desk", DeviceID: "device", Token: "private"}
	for _, tc := range []struct {
		args, method string
		want         map[string]any
	}{
		{"preview " + id + " source project codex sandbox_read_only 3 --snapshot", "targets.prepareHandoff", map[string]any{
			"sourceMachineId": id, "sourceId": "source", "projectId": "project", "provider": "codex",
			"permissionMode": "sandbox_read_only", "turns": 3, "snapshot": true, "nextInstruction": instruction,
		}},
		{"list", "targets.listHandoffs", map[string]any{}},
		{"check " + id, "targets.handoff", map[string]any{"action": "check", "handoffId": id}},
		{"accept " + id + " " + digest, "targets.handoff", map[string]any{"action": "accept", "handoffId": id, "digest": digest}},
		{"send " + id + " " + digest + " " + child + " 18446744073709551615", "targets.handoff", map[string]any{
			"action": "send", "handoffId": id, "digest": digest, "id": child, "draftGeneration": ^uint64(0),
		}},
	} {
		tc.want["name"], tc.want["deviceId"] = target.Name, target.DeviceID
		method, got, err := remoteHandoffRequest(target, strings.Fields(tc.args), strings.NewReader(instruction))
		if err != nil || method != tc.method || !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s: %s %#v %v", tc.args, method, got, err)
		}
	}
}

func TestRemoteHandoffRejectsInvalidInput(t *testing.T) {
	const id = "7f4bf5e7-8075-40fc-b2d2-cde62fe718b0"
	const child = "aaaaaaaa-1234-4abc-88ab-0123456789ab"
	const preview = "preview " + id + " source project codex "
	const valid = preview + "sandbox_read_only 1"
	digest := strings.Repeat("ab", 32)
	send := "send " + id + " " + digest + " " + child
	target := remote.Target{MachineID: child}
	for _, args := range []string{
		"", "run", "list extra", "check", "check short", "check " + id + " extra",
		"accept " + id, "accept " + id + " " + strings.Repeat("z", 64),
		send, send + " 0", send + " -1", send + " 18446744073709551616", send + " 1 extra",
		"preview", preview + "sandbox_danger_full_access 1", preview + "claude_plan 2", preview + "ask 0", preview + "ask 4",
		valid + " inline-instruction", valid + " --snapshot --snapshot", strings.Replace(valid, id, child, 1),
	} {
		if _, _, err := remoteHandoffRequest(target, strings.Fields(args), strings.NewReader("Continue")); err == nil {
			t.Errorf("accepted %q", args)
		}
	}
	for _, input := range []string{"", " \n", "\xff", strings.Repeat("x", socketapi.RequestLimit+1)} {
		if _, _, err := remoteHandoffRequest(target, strings.Fields(valid), strings.NewReader(input)); err == nil {
			t.Errorf("accepted invalid stdin of length %d", len(input))
		}
	}
}

func TestRemoteHandoffProblemPreservesJSON(t *testing.T) {
	const result = `{"state":"unknown","problem":"Timed out","sourceSequence":18446744073709551615}`
	var out strings.Builder
	err := writeRemoteHandoffResult(&out, []byte(result))
	if err == nil || !strings.Contains(err.Error(), "check") || out.String() != result+"\n" {
		t.Fatalf("output %q, error %v", out.String(), err)
	}
}
