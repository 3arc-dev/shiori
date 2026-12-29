package remote

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"strings"
	"sync"
	"time"

	"connectrpc.com/connect/v2"
	history "github.com/3arc-dev/shiori/internal/gen/shiori/history/v1"
	"github.com/3arc-dev/shiori/internal/socketapi"
	"github.com/3arc-dev/shiori/internal/wire"
	"google.golang.org/protobuf/proto"
)

const rpcResponseLimit = 4 << 20

// Gateway registers only approved remote methods, even if a caller supplies
// the entire UI registry. Local management never has an HTTPS route.
type Gateway struct {
	MachineIdentity func() (string, string)
	Devices         *Devices
	Instance        string
	MachineID       string
	Methods         socketapi.Methods
	Audit           *Audit
	Warn            func(error)
	init            sync.Once
	mux             *http.ServeMux
}

type deviceKey struct{}

// CallerID is populated only by the HTTPS interceptor after authenticating a bearer.
func CallerID(ctx context.Context) string {
	device, _ := ctx.Value(deviceKey{}).(Device)
	return device.ID
}

func CallerScope(ctx context.Context) wire.Scope {
	device, _ := ctx.Value(deviceKey{}).(Device)
	return device.Scope
}

func (g *Gateway) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Context().Err() != nil {
		http.Error(w, "request canceled", http.StatusServiceUnavailable)
		return
	}
	if r.Header.Get("Origin") != "" {
		http.Error(w, "origin forbidden", http.StatusForbidden)
		return
	}
	if r.URL.Path == "/health" {
		if r.Method != http.MethodGet {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		token := bearer(r.Header.Values("Authorization"))
		ok, err := g.Devices.AuthenticateAndTouch(token, time.Now())
		if err != nil {
			http.Error(w, "authentication failed", http.StatusInternalServerError)
			return
		}
		if expected := r.Header.Get("Shiori-Machine-Id"); !ok || (expected != "" && expected != g.MachineID) {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "daemonInstanceId": g.Instance})
		return
	}
	route := wire.ByPath(r.URL.Path)
	if route == nil || route.Listeners&wire.HTTPS == 0 || r.URL.RawPath != "" {
		http.NotFound(w, r)
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	g.init.Do(func() {
		methods := maps.Clone(g.Methods)
		if methods == nil {
			methods = socketapi.Methods{}
		}
		methods["devices.pair"] = g.pair
		methods["devices.unregister"] = func(ctx context.Context, _ json.RawMessage) (any, *socketapi.Error) {
			if err := g.Devices.Revoke(ctx.Value(deviceKey{}).(Device).ID); err != nil {
				return nil, &socketapi.Error{Code: "internal", Message: "Device removal failed"}
			}
			return struct{}{}, nil
		}
		g.mux = socketapi.NewMux(wire.HTTPS, methods, rpcResponseLimit, g.authenticate)
	})
	// One operation per request. Bound writes without timing out an idle watch
	// or a pending local pairing decision.
	deadline := time.Now().Add(40 * time.Second)
	if route.Minimum == wire.PairCode {
		deadline = time.Now().Add(11 * time.Minute)
	}
	controller := http.NewResponseController(w)
	_ = controller.SetWriteDeadline(deadline)
	if route.Spec.StreamType == connect.StreamTypeServer {
		r = r.WithContext(context.WithValue(r.Context(), writeDeadlineKey{}, controller))
	}
	g.mux.ServeHTTP(w, r)
}

func bearer(headers []string) string {
	if len(headers) != 1 || !strings.HasPrefix(headers[0], "Bearer ") {
		return ""
	}
	token := strings.TrimPrefix(headers[0], "Bearer ")
	if !validToken(token) {
		return ""
	}
	return token
}

type writeDeadlineKey struct{}

// Refresh the deadline only while the client is consuming stream messages.
type outgoing struct {
	sent func(int)
	connect.ServerStream
	controller *http.ResponseController
	audit      *auditRecord
	lifetime   context.Context
}

func (s *outgoing) Send(msg any) error {
	if s.lifetime != nil && s.lifetime.Err() != nil {
		return s.lifetime.Err()
	}
	if s.controller != nil {
		_ = s.controller.SetWriteDeadline(time.Now().Add(40 * time.Second))
	}
	if s.audit != nil {
		m := msg.(proto.Message).ProtoReflect()
		if field := m.Descriptor().Fields().ByName("id"); field != nil {
			s.audit.ThreadID = m.Get(field).String()
		}
		if field := m.Descriptor().Fields().ByName("turn_id"); field != nil {
			s.audit.TurnID = m.Get(field).String()
		}
	}
	err := s.ServerStream.Send(msg)
	if batch, ok := msg.(*history.GetBatchResponse); ok && err == nil && s.sent != nil {
		s.sent(len(batch.Data))
	}
	return err
}

func (g *Gateway) authenticate(next connect.ServerFunc) connect.ServerFunc {
	return func(ctx context.Context, spec connect.Spec, stream connect.ServerStream) (err error) {
		route := wire.ByPath(spec.Procedure)
		if route == nil || route.Listeners&wire.HTTPS == 0 {
			return wire.Failure("forbidden", "Unknown operation")
		}
		if route.Minimum == wire.PairCode {
			return next(ctx, spec, stream)
		}
		info, _ := connect.CallInfoForServerContext(ctx)
		if expected := info.RequestHeader().Get("Shiori-Machine-Id"); expected != "" && expected != g.MachineID {
			return wire.Failure("unauthorized", "The receiving machine changed. Pair again.")
		}
		token := bearer(info.RequestHeader().Values("Authorization"))
		device, ok, err := g.Devices.AuthenticateDeviceAndTouch(token, time.Now())
		if err != nil {
			return wire.Failure("internal", "Authentication failed")
		}
		if !ok {
			return wire.Failure("unauthorized", "Device pairing was revoked or expired")
		}
		ctx = context.WithValue(ctx, deviceKey{}, device)
		out := &outgoing{ServerStream: stream}
		if route.Minimum == wire.Execute || route.Minimum == wire.Full || route.Name == "devices.unregister" {
			record := &auditRecord{At: time.Now().UTC(), DeviceID: device.ID, Scope: device.Scope, Method: route.Name, ResultCode: "ok"}
			out.audit = record
			defer func() {
				if err != nil {
					record.ResultCode = wire.Reason(err)
					if record.ResultCode == "" {
						record.ResultCode = connect.CodeOf(err).String()
					}
				}
				if g.Audit != nil {
					if writeErr := g.Audit.Append(*record); writeErr != nil && g.Warn != nil {
						g.Warn(writeErr)
					}
				}
			}()
		}
		if !device.Scope.Covers(route.Minimum) {
			return wire.Failure("forbidden", "This device's scope does not allow that operation")
		}
		transfer := route.Name == "history.manifest" || route.Name == "history.batch" || route.Name == "history.preferences"
		if spec.StreamType == connect.StreamTypeServer || transfer {
			out.controller, _ = ctx.Value(writeDeadlineKey{}).(*http.ResponseController)
			streamCtx, cancel, ok := g.Devices.waitContext(ctx, token, transfer)
			if !ok {
				if transfer {
					return wire.Failure("capacity", "History transfer already active or device revoked")
				}
				return wire.Failure("capacity", "Watch already active or device revoked")
			}
			defer cancel()
			ctx = streamCtx
			out.lifetime = ctx
		}
		if route.Name == "history.manifest" || route.Name == "history.batch" {
			d := g.Devices
			current := d.beginDelivery(device.ID)
			out.sent = func(n int) {
				d.mu.Lock()
				current.SentBytes += uint64(n)
				d.mu.Unlock()
			}
			defer func() {
				d.mu.Lock()
				defer d.mu.Unlock()
				current.Active--
				switch {
				case ctx.Err() != nil || connect.CodeOf(err) == connect.CodeCanceled || connect.CodeOf(err) == connect.CodeDeadlineExceeded:
					current.Interrupted++
				case err != nil:
					current.Failed++
				case route.Name == "history.batch":
					current.Batches++
				}
			}()
		}
		return next(ctx, spec, out)
	}
}

func (g *Gateway) pair(ctx context.Context, raw json.RawMessage) (any, *socketapi.Error) {
	var p struct{ Code, Name string }
	if json.Unmarshal(raw, &p) != nil {
		return nil, &socketapi.Error{Code: "invalid_params", Message: "Invalid pairing request"}
	}
	d, token, err := g.Devices.Request(ctx, p.Code, p.Name, time.Now())
	switch {
	case errors.Is(err, errDeviceName):
		return nil, &socketapi.Error{Code: "invalid_params", Message: errDeviceName.Error()}
	case errors.Is(err, errRate):
		return nil, &socketapi.Error{Code: "capacity", Message: "Retry later or request a new code"}
	case errors.Is(err, ErrPairing):
		return nil, &socketapi.Error{Code: "unauthorized", Message: "Invalid or expired code"}
	case errors.Is(err, errDenied):
		return nil, &socketapi.Error{Code: "denied", Message: "Pairing declined on the receiving machine"}
	case err != nil:
		return nil, &socketapi.Error{Code: "internal", Message: "Pairing failed"}
	}
	name, prefix := "", ""
	if g.MachineIdentity != nil {
		name, prefix = g.MachineIdentity()
	}
	return map[string]string{"machineName": name, "machinePrefix": prefix, "deviceId": d.ID, "token": token, "machineId": g.MachineID, "scope": string(d.Scope)}, nil
}

func (g *Gateway) NewCode(now time.Time) (string, error) { return g.Devices.PairCode(now) }
