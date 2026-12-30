package update

import (
	"context"
	"errors"
	"os"
	"time"

	"github.com/3arc-dev/shiori/internal/domain"
	"github.com/3arc-dev/shiori/internal/release"
	"github.com/3arc-dev/shiori/internal/state"
	"golang.org/x/sys/unix"
)

type Request struct {
	Action    string `json:"action"`
	Version   string `json:"version"`
	ID        string `json:"id"`
	RequestID string `json:"requestId"`
	WhenIdle  bool   `json:"whenIdle"`
	Open      bool   `json:"open"`
	Channel   string `json:"channel"`
	Checks    string `json:"checks"`
}
type Response struct {
	Status Status `json:"status"`
}
type authority struct{ Device, Binding, RequestID string }
type actorKey struct{}

func (i installation) device(id string) (state.RemoteDevice, error) {
	store, err := state.Open(i.root)
	if err != nil {
		return state.RemoteDevice{}, err
	}
	devices, err := store.ReadRemoteDevices()
	if err != nil {
		return state.RemoteDevice{}, err
	}
	for _, d := range devices {
		if d.ID == id && d.Scope == domain.RemoteFull {
			return d, nil
		}
	}
	return state.RemoteDevice{}, state.ErrRemoteForbidden
}
func registration(d state.RemoteDevice) string {
	return release.Digest([]byte(d.ID + "\x00" + d.CreatedAt.UTC().Format(time.RFC3339Nano) + "\x00" + d.TokenHash))
}
func (i installation) grants() (map[string]string, error) {
	m := map[string]string{}
	err := i.load("grants", &m)
	if errors.Is(err, os.ErrNotExist) {
		err = nil
	}
	if m == nil {
		return nil, invalid
	}
	return m, err
}
func (i installation) authorized(a authority) bool {
	if a.Device == "" {
		return a.Binding == ""
	}
	d, err := i.device(a.Device)
	if err != nil {
		return false
	}
	m, err := i.grants()
	return err == nil && a.Binding != "" && m[a.Device] == a.Binding && registration(d) == a.Binding
}

// ForgetGrant is called under the device registry lock before restoring Full scope.
// Only the matching managed root can own a grant.
func ForgetGrant(root, id string) error {
	i, err := paths()
	if err != nil || root != i.root {
		return nil
	}
	var r receipt
	if err = i.load("receipt", &r); errors.Is(err, os.ErrNotExist) || err == nil && r.Root != root {
		return nil
	}
	if err != nil {
		return err
	}
	lock, err := i.lock("grants.lock", unix.LOCK_EX)
	if err != nil {
		return err
	}
	defer lock.Close()
	m, err := i.grants()
	if err != nil || m[id] == "" {
		return err
	}
	delete(m, id)
	return i.save("grants", m)
}
var needFull = errors.New("update access requires a paired Full device")

func (i installation) access(id, action string) error {
	if id == "" || action != "allow" && action != "revoke" {
		return usage
	}
	if action == "allow" {
		if _, err := i.device(id); err != nil {
			return needFull
		}
	}
	if !authenticate("Shiori host updates: " + action + " access for device " + id) {
		return noPrompt
	}
	lock, err := i.lock("grants.lock", unix.LOCK_EX)
	if err != nil {
		return err
	}
	defer lock.Close()
	m, err := i.grants()
	if err != nil {
		return err
	}
	if action == "allow" {
		d, err := i.device(id)
		if err != nil {
			return err
		}
		m[id] = registration(d)
	} else {
		delete(m, id)
	}
	return i.save("grants", m)
}

// Remote accepts a typed action from authenticated HTTPS only. Never forward
// arbitrary CLI arguments, paths, grants or recovery commands from a peer.
func Remote(ctx context.Context, device string, q Request) (Response, error) {
	ctx, cancel := context.WithTimeout(ctx, 35*time.Second)
	defer cancel()
	var result Response
	if device == "" {
		return result, state.ErrRemoteForbidden
	}
	i, err := paths()
	if err != nil {
		return result, err
	}
	d, e := i.device(device)
	actor := authority{Device: device, RequestID: q.RequestID}
	if e == nil {
		actor.Binding = registration(d)
	}
	granted := i.authorized(actor)
	if q.Action != "status" && (!granted || !domain.ValidID(q.RequestID)) {
		return result, state.ErrRemoteForbidden
	}
	var args []string
	switch q.Action {
	case "status", "check":
		args = []string{"update", q.Action}
	case "propose":
		if !release.ValidTag(q.Version) {
			return result, usage
		}
		args = []string{"update", "--version", q.Version}
		if q.WhenIdle {
			args = append(args, "--when-idle")
		}
		if q.Open {
			args = append(args, "--open")
		}
	case "confirm", "cancel":
		if q.ID == "" {
			return result, usage
		}
		args = []string{"update", q.Action, q.ID}
	case "preferences":
		if q.Channel != "stable" && q.Channel != "preview" || q.Checks != "manual" && q.Checks != "daily" {
			return result, usage
		}
		args = []string{"settings", "set", "update.preferences", q.Channel, q.Checks}
	default:
		return result, usage
	}
	if q.Action == "propose" || q.Action == "confirm" {
		o, e := i.operation()
		if e != nil {
			return result, e
		}
		if o.Proposer == actor || o.Confirmer == actor {
			if q.Action == "propose" && (o.Proposer != actor || q.Version != o.Target || q.Open != o.Open || q.WhenIdle != o.WhenIdle) || q.Action == "confirm" && (o.Confirmer != actor || q.ID != o.ID) || time.Now().After(o.Expiry) {
				return result, stale
			}
			// The confirmer is recorded before launch. This phase does not
			// prove the helper started or that authentication succeeded.
			if q.Action == "confirm" && o.Phase == "awaiting confirmation" {
				if o.Message == noPrompt.Error() {
					return result, noPrompt
				}
				return result, stale
			}
			o.Granted = granted
			return Response{o.Status}, nil
		}
	}
	ctx = context.WithValue(ctx, actorKey{}, actor)
	status, err := command(ctx, args, release.Version)
	if errors.Is(err, busy) && q.Action == "propose" && status.Target != "" && status.ID == "" {
		status.Phase = "busy"
		err = nil
	}
	status.Granted = granted
	result.Status = status
	return result, err
}
