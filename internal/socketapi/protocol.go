// Package socketapi connects Shiori clients to listener-specific Connect services.
package socketapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"connectrpc.com/connect/v2/connectproto"
	history "github.com/3arc-dev/shiori/internal/gen/shiori/history/v1"
	observation "github.com/3arc-dev/shiori/internal/gen/shiori/observation/v1"
	watchrpc "github.com/3arc-dev/shiori/internal/gen/shiori/observation/v1/observationv1connect"
	"github.com/3arc-dev/shiori/internal/wire"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
)

const (
	RequestLimit  = 1 << 20
	ResponseLimit = 64 << 20
)

type Error struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func (e *Error) Error() string { return e.Message }

// Handler operates on the same application models as the CLI. The JSON here
// is process-local, never an RPC envelope.
type Handler func(context.Context, json.RawMessage) (any, *Error)
type Methods map[string]Handler

// BatchStream keeps file bytes out of the in-process JSON adapter.
type BatchStream func(func(uint64, []byte) error) error

type connectionKey struct{}
type connectionState struct {
	lifetime               context.Context
	controls, reads, waits chan struct{}
}

func WithConnection(ctx, lifetime context.Context) context.Context {
	return context.WithValue(ctx, connectionKey{}, &connectionState{lifetime: lifetime, controls: make(chan struct{}, 32), reads: make(chan struct{}, 32), waits: make(chan struct{}, 32)})
}

// AfterPeerClose is used only for the one-shot run.stop connection. A request
// context can end before HTTP/2 has flushed the acknowledgement. Its caller
// closes the descriptor after reading the reply.
func AfterPeerClose(ctx context.Context, f func()) {
	c := ctx.Value(connectionKey{}).(*connectionState)
	lifetime, stop := context.WithTimeout(c.lifetime, 10*time.Second)
	context.AfterFunc(lifetime, func() { stop(); f() })
}

func localCapacity(next connect.ServerFunc) connect.ServerFunc {
	return func(ctx context.Context, spec connect.Spec, stream connect.ServerStream) error {
		if slots, ok := ctx.Value(connectionKey{}).(*connectionState); ok {
			pool := slots.reads
			switch wire.ByPath(spec.Procedure).Name {
			case "ui.waitChanges", "events.watch":
				pool = slots.waits
			case "threads.stop", "threads.answerPermission", "targets.control", "run.stop", "permission.answer":
				pool = slots.controls
			}
			select {
			case pool <- struct{}{}:
				defer func() { <-pool }()
			default:
				return wire.Failure("capacity", "This connection has reached its concurrent request limit")
			}
		}
		return next(ctx, spec, stream)
	}
}

func NewMux(listener wire.Listener, methods Methods, limit int, interceptors ...connect.ServerInterceptor) *http.ServeMux {
	server := connect.NewServer(append(interceptors, localCapacity)...)
	for name, handle := range methods {
		m := wire.ByName(name)
		if m == nil || m.Listeners&listener == 0 || handle == nil {
			continue
		}
		server.Register(connect.Method{Spec: m.Spec, Handler: func(ctx context.Context, spec connect.Spec, stream connect.ServerStream) error {
			req := m.Input.New().Interface()
			if err := stream.Receive(req); err != nil {
				return err
			}
			if hasUnknown(req.ProtoReflect()) {
				return wire.Failure("invalid_params", "Unrecognized request field")
			}
			if name == "ui.waitChanges" {
				return watchChanges(ctx, handle, stream)
			}
			raw, err := wire.ModelJSON(req)
			if err != nil {
				return wire.Failure("invalid_params", "Invalid request")
			}
			result, rpcErr := handle(ctx, raw)
			if rpcErr != nil {
				return wire.Failure(rpcErr.Code, rpcErr.Message)
			}
			if name == "history.batch" {
				return result.(BatchStream)(func(offset uint64, data []byte) error {
					return stream.Send(&history.GetBatchResponse{Offset: offset, Data: data})
				})
			}
			reply := m.Output.New().Interface()
			if err := wire.Encode(result, reply); err != nil {
				return wire.Failure("internal", "Invalid response from "+name).WithCause(err)
			}
			if proto.Size(reply) > limit {
				return wire.Failure("response_too_large", fmt.Sprintf("The response exceeds %d MiB", limit>>20))
			}
			return stream.Send(reply)
		}})
	}
	mux := http.NewServeMux()
	connecthttp.Mount(mux, server, connecthttp.WithCodecs(connectproto.NewBinaryCodec()), connecthttp.WithReadMaxBytes(RequestLimit), connecthttp.WithSendMaxBytes(limit), connecthttp.WithConditionalOptions(func(spec connect.Spec) []connecthttp.Option {
		if route := wire.ByPath(spec.Procedure); route != nil && route.Minimum == wire.PairCode {
			return []connecthttp.Option{connecthttp.WithReadMaxBytes(4096)}
		}
		return nil
	}))
	return mux
}

func hasUnknown(m protoreflect.Message) bool {
	if len(m.GetUnknown()) != 0 {
		return true
	}
	unknown := false
	m.Range(func(f protoreflect.FieldDescriptor, v protoreflect.Value) bool {
		switch {
		case f.IsMap():
			if f.MapValue().Message() != nil {
				v.Map().Range(func(_ protoreflect.MapKey, entry protoreflect.Value) bool {
					unknown = hasUnknown(entry.Message())
					return !unknown
				})
			}
		case f.Message() == nil:
		case f.IsList():
			l := v.List()
			for i := 0; i < l.Len() && !unknown; i++ {
				unknown = hasUnknown(l.Get(i).Message())
			}
		default:
			unknown = hasUnknown(v.Message())
		}
		return !unknown
	})
	return unknown
}

func watchChanges(ctx context.Context, handle Handler, stream connect.ServerStream) error {
	var raw = json.RawMessage(`{}`)
	for ctx.Err() == nil {
		result, rpcErr := handle(ctx, raw)
		if rpcErr != nil {
			return wire.Failure(rpcErr.Code, rpcErr.Message)
		}
		var notice observation.WatchChangesResponse
		if err := wire.Encode(result, &notice); err != nil || notice.Generation == nil || notice.GetDaemonInstanceId() == "" {
			return wire.Failure("internal", "Invalid change notification")
		}
		if err := stream.Send(&notice); err != nil {
			return err
		}
		raw, _ = json.Marshal(map[string]uint64{"generation": notice.GetGeneration()})
	}
	return ctx.Err()
}

func Call(ctx context.Context, client *connect.Client, name string, params, result any) error {
	m := wire.ByName(name)
	if m == nil || m.Spec.StreamType != connect.StreamTypeUnary {
		return &Error{"method_not_found", "Unknown unary procedure"}
	}
	req := m.Input.New().Interface()
	if err := wire.Encode(params, req); err != nil {
		return &Error{"invalid_params", fmt.Sprintf("Invalid request for %s: %v", name, err)}
	}
	if proto.Size(req) > RequestLimit {
		return &Error{"request_too_large", "Request exceeds 1 MiB"}
	}
	reply := m.Output.New().Interface()
	if err := client.CallUnary(ctx, m.Spec, req, reply); err != nil {
		return applicationError(ctx, err)
	}
	if result == nil {
		return nil
	}
	data, err := wire.ModelJSON(reply)
	if err != nil {
		return err
	}
	return json.Unmarshal(data, result)
}

func applicationError(ctx context.Context, err error) error {
	var e *connect.Error
	if errors.As(err, &e) {
		if reason := wire.Reason(e); reason != "" {
			return &Error{reason, e.Message()}
		}
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return err
}

// Watch delivers the subscription snapshot first. Each subsequent value
// invalidates it, including periodic heartbeats for missed local notifications.
func Watch(ctx context.Context, client *connect.Client, notify func(string, uint64)) error {
	sub, err := watchrpc.NewObservationServiceClient(client).WatchChanges(ctx, &observation.WatchChangesRequest{})
	if err != nil {
		return applicationError(ctx, err)
	}
	defer sub.Close()
	for {
		update, err := sub.Receive()
		if err != nil {
			return applicationError(ctx, err)
		}
		if update.GetDaemonInstanceId() == "" || update.Generation == nil {
			return errors.New("Invalid change notification")
		}
		notify(update.GetDaemonInstanceId(), update.GetGeneration())
	}
}
