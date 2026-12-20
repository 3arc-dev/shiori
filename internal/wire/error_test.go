package wire

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	pairing "github.com/3arc-dev/shiori/internal/gen/shiori/pairing/v1"
	rpc "github.com/3arc-dev/shiori/internal/gen/shiori/pairing/v1/pairingv1connect"
)

func TestApplicationErrorsSurviveConnect(t *testing.T) {
	server := connect.NewServer()
	server.Register(connect.Method{Spec: connect.Spec{Procedure: rpc.PairingServiceRequestPairingProcedure, StreamType: connect.StreamTypeUnary}, Handler: func(ctx context.Context, spec connect.Spec, stream connect.ServerStream) error {
		var req pairing.RequestPairingRequest
		if err := stream.Receive(&req); err != nil {
			return err
		}
		return Failure(req.Name, "operation failed")
	}})
	mux := http.NewServeMux()
	connecthttp.Mount(mux, server)
	httpServer := httptest.NewServer(mux)
	defer httpServer.Close()
	client := rpc.NewPairingServiceClient(connect.NewClient(connecthttp.NewTransport(httpServer.Client(), httpServer.URL)))
	for reason, code := range map[string]connect.Code{
		"capacity":           connect.CodeResourceExhausted,
		"response_too_large": connect.CodeResourceExhausted,
		"conflict":           connect.CodeAborted,
		"denied":             connect.CodePermissionDenied,
	} {
		_, err := client.RequestPairing(t.Context(), &pairing.RequestPairingRequest{Name: reason})
		if Reason(err) != reason || connect.CodeOf(err) != code {
			t.Errorf("got %q (%v), want %q (%v)", Reason(err), err, reason, code)
		}
	}
}
