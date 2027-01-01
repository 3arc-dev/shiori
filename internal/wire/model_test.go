package wire

import (
	"bytes"
	"encoding/json"
	"reflect"
	"testing"

	session "github.com/3arc-dev/shiori/internal/gen/shiori/session/v1"
	"google.golang.org/protobuf/proto"
)

func TestViewModelRoundTrip(t *testing.T) {
	for _, tc := range []struct {
		name, raw string
		msg       proto.Message
	}{
		{"remote danger", `{"approvals":[{"approvalDanger":90,"approvalDangerThreshold":0,"options":[]}]}`, ByName("targets.session").Output.New().Interface()},
		{"present zero", `{"expectedDraftGeneration":0}`, &session.SaveDraftRequest{}},
		{"omitted generation", `{}`, &session.SaveDraftRequest{}},
		{"precise generation", `{"expectedDraftGeneration":18446744073709551615}`, &session.SaveDraftRequest{}},
		{"explicitly empty attachments", `{"attachments":[]}`, &session.EnqueueRequest{}},
		{"omitted attachments", `{}`, &session.EnqueueRequest{}},
		{"local CLI detail", `{"effort":null,"archivedAt":null,"draft":{"effort":null,"attachments":[]},"turns":[{"events":[{"type":"text","text":"hello"},{"type":"permission","options":[],"decision":null,"approvalContext":{"steps":[]}},{"type":"tool","localPresence":1}],"attachments":[]}]}`, &session.GetThreadResponse{}},
		{"raw provider data", `{"type":"tool","input":{"arbitrary":[false,null,9007199254740993]},"output":null,"options":[{"optionId":"allow","name":"Allow","extra":1}],"approvalOperations":[],"commandCandidates":[],"approvalRuleLines":[],"extra":1}`, &session.Event{}},
		{"mobile file changes", `[{"path":"doc","kind":"add"},{"path":"src","kind":{"type":"delete"}}]`, &session.ProjectedInput{}},
		{"empty effort list", `{"codex":[{"id":"a"},{"id":"b","efforts":[]}],"agy":[],"pi":[],"cursor":[],"claude":[],"errors":{}}`, ByName("models.list").Output.New().Interface()},
		{"remote opt-in", `{"p":false}`, ByName("remoteProjects.get").Output.New().Interface()},
		{"worker input", `{"request":{"tool_input":{},"tool_name":"Shell"}}`, ByName("hook.approve").Input.New().Interface()},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := Encode(json.RawMessage(tc.raw), tc.msg); err != nil {
				t.Fatal(err)
			}
			got, err := ModelJSON(tc.msg)
			if err != nil {
				t.Fatal(err)
			}
			parse := func(b []byte) any {
				dec := json.NewDecoder(bytes.NewReader(b))
				dec.UseNumber()
				var v any
				if err := dec.Decode(&v); err != nil {
					t.Fatal(err)
				}
				return v
			}
			if !reflect.DeepEqual(parse(got), parse([]byte(tc.raw))) {
				t.Fatalf("got %s, want %s", got, tc.raw)
			}
		})
	}
}

func TestApprovalContextKeepsScriptDetailsLocal(t *testing.T) {
	var event session.Event
	if err := Encode(json.RawMessage(`{"type":"permission","approvalContext":{"justification":"check changes","steps":["script"],"script":"check","scriptSteps":["test"],"scriptNote":"Run tests","future":true}}`), &event); err != nil {
		t.Fatal(err)
	}
	c := event.GetApprovalContext()
	if c.GetJustification() != "check changes" || c.GetScript() != "check" || c.GetScriptNote() != "Run tests" ||
		!reflect.DeepEqual(c.GetSteps(), []string{"script"}) || !reflect.DeepEqual(c.GetScriptSteps(), []string{"test"}) ||
		string(c.GetExtraJson()) != `{"future":true}` || len(event.GetExtraJson()) != 0 {
		t.Fatalf("missing approval context: %v", &event)
	}
	var mobile session.MobileEvent
	if err := Encode(json.RawMessage(`{"type":"permission","approvalContext":{"justification":"check changes","steps":["test"]}}`), &mobile); err != nil {
		t.Fatal(err)
	}
	hints := mobile.GetApprovalContext()
	if hints.GetJustification() != "check changes" || !reflect.DeepEqual(hints.GetSteps(), []string{"test"}) {
		t.Fatalf("missing mobile context: %v", &mobile)
	}
	if hints.ProtoReflect().Descriptor().Fields().Len() != 2 {
		t.Fatal("local script details are not part of mobile events")
	}
}

func TestModelInputValidation(t *testing.T) {
	for name, raw := range map[string]string{"judgeSettings.set": `{"settings":{"exclusions":null}}`, "threads.stop": `{"unexpected":true}`} {
		if err := Encode(json.RawMessage(raw), ByName(name).Input.New().Interface()); err == nil {
			t.Fatalf("accepted %s", raw)
		}
	}
	for name, want := range map[string]string{"threads.list": "[]", "remoteProjects.get": "{}"} {
		msg := ByName(name).Output.New().Interface()
		if err := Encode(nil, msg); err != nil {
			t.Fatal(err)
		}
		raw, err := ModelJSON(msg)
		if err != nil || string(raw) != want {
			t.Fatalf("%s: %s %v", name, raw, err)
		}
	}
}
