package wire

import (
	"strings"
	"testing"

	session "github.com/3arc-dev/shiori/internal/gen/shiori/session/v1"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
)

func TestConnectProcedures(t *testing.T) {
	paths := map[string]string{}
	for name, route := range Routes {
		if prev := paths[route.Procedure]; prev != "" {
			t.Errorf("%s shares a route with %s", name, prev)
		}
		paths[route.Procedure] = name
		// Retain the generated RPC contract without exposing the retired settings.
		retired := name == "remoteProjects.get" || name == "remoteProjects.set"
		if (route.Listeners == 0) != retired || (route.Listeners&HTTPS != 0) != (route.Minimum != LocalOnly) {
			t.Errorf("invalid access policy: %s", name)
		}
		if (name == "devices.pair") != (route.Minimum == PairCode) {
			t.Errorf("invalid pairing exception: %s", name)
		}
		if strings.Contains(route.Procedure, ".LocalManagementService/") && route.Listeners & ^(UI|Daemon) != 0 {
			t.Errorf("management leak: %s", name)
		}
	}
	protoregistry.GlobalFiles.RangeFiles(func(f protoreflect.FileDescriptor) bool {
		if !strings.HasPrefix(string(f.Package()), "shiori.") {
			return true
		}
		for i := 0; i < f.Services().Len(); i++ {
			s := f.Services().Get(i)
			for j := 0; j < s.Methods().Len(); j++ {
				m := s.Methods().Get(j)
				path := "/" + string(s.FullName()) + "/" + string(m.Name())
				name, found := paths[path]
				if !found {
					t.Errorf("unclassified method %s", path)
				}
				if m.IsStreamingClient() || m.IsStreamingServer() != (name == "ui.waitChanges" || name == "history.batch") {
					t.Errorf("invalid stream type for %s", path)
				}
				delete(paths, path)
			}
		}
		return true
	})
	for path := range paths {
		t.Errorf("no generated method for %s", path)
	}
}

func TestNoDefaultPrivileges(t *testing.T) {
	for _, s := range []Scope{LocalOnly, PairCode, ReadOnly, Execute, Full, "other"} {
		if s.Covers(LocalOnly) || s.Covers(PairCode) || s.Covers("other") {
			t.Fatal("scope bypass", s)
		}
		if s.Covers(ReadOnly) != (s == ReadOnly || s == Execute || s == Full) ||
			s.Covers(Execute) != (s == Execute || s == Full) || s.Covers(Full) != (s == Full) {
			t.Fatal("unexpected device access", s)
		}
	}
	for _, name := range []string{"threads.previewFile", "threads.stop", "threads.archive"} {
		if Routes[name].Minimum != Execute {
			t.Fatal("must require Execute", name)
		}
	}
	if Routes["threads.answerPermission"].Minimum != Full {
		t.Fatal("must require Full")
	}
}

func TestExpectedGenerationPresence(t *testing.T) {
	for _, gen := range []*uint64{nil, proto.Uint64(0), proto.Uint64(^uint64(0))} {
		in := &session.SaveDraftRequest{ExpectedDraftGeneration: gen}
		data, err := proto.Marshal(in)
		if err != nil {
			t.Fatal(err)
		}
		var out session.SaveDraftRequest
		if err := proto.Unmarshal(data, &out); err != nil || !proto.Equal(in, &out) {
			t.Fatalf("generation did not round trip: %v, %v", &out, err)
		}
	}
}
