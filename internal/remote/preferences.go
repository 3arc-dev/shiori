package remote

import (
	"context"
	"encoding/json"
	"encoding/json/jsontext"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"time"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	history "github.com/3arc-dev/shiori/internal/gen/shiori/history/v1"
	historyrpc "github.com/3arc-dev/shiori/internal/gen/shiori/history/v1/historyv1connect"
	"github.com/3arc-dev/shiori/internal/socketapi"
	"github.com/3arc-dev/shiori/internal/state"
	"google.golang.org/protobuf/proto"
)

type mirrorPolicy struct {
	shareWith        []string
	source, deviceID string
	archive          bool
}

var errPolicy = errors.New("Invalid local settings sync policy")

// Each installation is either a source or a mirror. Never relay peer data.
func readMirrorPolicy(root string) (mirrorPolicy, error) {
	data, err := os.ReadFile(filepath.Join(root, "local", "settings-sync.json"))
	if errors.Is(err, os.ErrNotExist) {
		return mirrorPolicy{}, nil
	}
	var fields map[string]json.RawMessage
	if err != nil || !jsontext.Value(data).IsValid() || json.Unmarshal(data, &fields) != nil {
		return mirrorPolicy{}, errPolicy
	}
	var p mirrorPolicy
	for k, v := range fields {
		switch k {
		case "shareWith":
			if json.Unmarshal(v, &p.shareWith) != nil || len(p.shareWith) == 0 {
				return mirrorPolicy{}, errPolicy
			}
			for i, id := range p.shareWith {
				if !validToken(id) || slices.Contains(p.shareWith[:i], id) {
					return mirrorPolicy{}, errPolicy
				}
			}
		case "source":
			if json.Unmarshal(v, &p.source) != nil || !targetName.MatchString(p.source) {
				return mirrorPolicy{}, errPolicy
			}
		case "deviceId":
			if json.Unmarshal(v, &p.deviceID) != nil || !validToken(p.deviceID) {
				return mirrorPolicy{}, errPolicy
			}
		case "autoArchive":
			if string(v) == "null" || json.Unmarshal(v, &p.archive) != nil {
				return mirrorPolicy{}, errPolicy
			}
		default:
			return mirrorPolicy{}, errPolicy
		}
	}
	sharing := len(p.shareWith) > 0
	receiving := p.source != "" && p.deviceID != ""
	if sharing && (p.source != "" || p.deviceID != "") || !sharing && !receiving {
		return mirrorPolicy{}, errPolicy
	}
	return p, nil
}

const preferenceLimit = 64 << 10

func PreferenceReader(root string, read func(context.Context, bool) ([]byte, error)) socketapi.Handler {
	return func(ctx context.Context, _ json.RawMessage) (any, *socketapi.Error) {
		policy, err := readMirrorPolicy(root)
		if err != nil || !slices.Contains(policy.shareWith, CallerID(ctx)) {
			return nil, &socketapi.Error{Code: "forbidden", Message: "Settings sharing disabled"}
		}
		ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		data, err := read(ctx, policy.archive)
		if err != nil || proto.Size(&history.GetPreferencesResponse{Snapshot: data}) > preferenceLimit || ctx.Err() != nil {
			return nil, &socketapi.Error{Code: "internal", Message: "Cannot read preferences"}
		}
		// Reading desktop defaults can take seconds. Recheck before releasing the snapshot.
		current, err := readMirrorPolicy(root)
		if err != nil || !slices.Contains(current.shareWith, CallerID(ctx)) || policy.archive && !current.archive {
			return nil, &socketapi.Error{Code: "forbidden", Message: "Settings sharing disabled"}
		}
		return map[string][]byte{"snapshot": data}, nil
	}
}

type ApplyPreferences func(context.Context, *state.Store, []byte, bool) error

func (c *Client) pullPreferences(ctx context.Context, s *state.Store, apply ApplyPreferences) error {
	p, err := readMirrorPolicy(s.Root())
	t := c.target
	if err != nil || p.source != t.Name || p.deviceID != t.DeviceID {
		return err
	}
	if !state.CanonicalOwner(t.MachineID) || !state.CanonicalOwner(s.MachineID()) || t.MachineID == s.MachineID() {
		return errPolicy
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	transport := connecthttp.NewTransport(c.http, t.URL, connecthttp.WithReadMaxBytes(preferenceLimit))
	client := historyrpc.NewHistorySyncServiceClient(connect.NewClient(transport))
	reply, err := client.GetPreferences(c.authorized(ctx), &history.GetPreferencesRequest{})
	if err != nil {
		switch connect.CodeOf(err) {
		case connect.CodeUnimplemented:
			return errors.New("Peer does not support settings sync")
		case connect.CodePermissionDenied:
			return errors.New("Peer denied settings sync")
		default:
			return errors.New("Settings transfer failed")
		}
	}
	// Release the registration before SyncManager.pull takes its mutex again.
	lock, err := t.lockRegistration(s.Root())
	if err != nil {
		return errPolicy
	}
	defer lock.Close()
	current, err := readMirrorPolicy(s.Root())
	if err != nil || current.source != p.source || current.deviceID != p.deviceID || ctx.Err() != nil {
		return errPolicy
	}
	if apply(ctx, s, reply.Snapshot, p.archive && current.archive) != nil {
		return errors.New("Cannot apply peer preferences")
	}
	return nil
}
