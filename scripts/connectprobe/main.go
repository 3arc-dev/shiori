// Command connectprobe runs synthetic RPCs only, with disposable keys and sockets.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"github.com/3arc-dev/shiori/internal/remotetls"
	"github.com/3arc-dev/shiori/internal/socketapi"
	"google.golang.org/protobuf/types/known/wrapperspb"
)

const service = "/probe.v1.ProbeService/"

// Each listener runs one Watch. A second RPC confirms cancellation on the server.
func routes(methods ...string) *http.ServeMux {
	server := connect.NewServer()
	canceled := make(chan string, 1)
	echo := func(ctx context.Context, spec connect.Spec, stream connect.ServerStream) error {
		var input wrapperspb.StringValue
		if err := stream.Receive(&input); err != nil {
			return err
		}
		switch spec.Procedure {
		case service + "Watch":
			if err := stream.Send(&input); err != nil {
				return err
			}
			select {
			case <-ctx.Done():
			case <-time.After(15 * time.Second):
				return connect.NewError(connect.CodeDeadlineExceeded, "watch was not canceled")
			}
			select {
			case canceled <- input.Value:
			default:
			}
			return ctx.Err()
		case service + "Canceled":
			select {
			case id := <-canceled:
				if id != input.Value {
					return connect.NewError(connect.CodeFailedPrecondition, "unexpected watch ID")
				}
			case <-time.After(3 * time.Second):
				return connect.NewError(connect.CodeDeadlineExceeded, "watch still active")
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		return stream.Send(&input)
	}
	for _, name := range methods {
		spec := connect.Spec{Procedure: service + name, StreamType: connect.StreamTypeUnary}
		if name == "Watch" {
			spec.StreamType = connect.StreamTypeServer
		}
		server.Register(connect.Method{Spec: spec, Handler: echo})
	}
	mux := http.NewServeMux()
	connecthttp.Mount(mux, server, connecthttp.WithReadMaxBytes(4096))
	return mux
}

func uiHandler() *http.ServeMux {
	return routes("Echo", "Watch", "Canceled", "SetTitle", "AddProject")
}

func httpsHandler() http.Handler {
	mux := routes("Echo", "Watch", "Canceled")
	mux.Handle(service+"Redirect", http.RedirectHandler(service+"Echo", http.StatusTemporaryRedirect))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer probe-only" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 4096)
		mux.ServeHTTP(w, r)
	})
}

type verifiedListener struct {
	*net.UnixListener
	uid int
}

func (l verifiedListener) Accept() (net.Conn, error) {
	for {
		c, err := l.AcceptUnix()
		if err != nil {
			return nil, err
		}
		raw, err := c.SyscallConn()
		var peerErr error
		if err == nil {
			err = raw.Control(func(fd uintptr) { peerErr = socketapi.VerifyPeerUID(int(fd), l.uid) })
		}
		if err == nil && peerErr == nil {
			return c, nil
		}
		c.Close()
		if err != nil {
			return nil, err
		}
	}
}

// Keep Serve alive until net/http has finished the inherited connection.
type singleListener struct {
	conn     net.Conn
	accepted bool
	done     chan struct{}
}

func (l *singleListener) Addr() net.Addr { return l.conn.LocalAddr() }
func (l *singleListener) Close() error   { return l.conn.Close() }
func (l *singleListener) Accept() (net.Conn, error) {
	if !l.accepted {
		l.accepted = true
		return l.conn, nil
	}
	<-l.done
	return nil, net.ErrClosed
}

func run(ip netip.Addr, standalone bool) error {
	root, err := os.MkdirTemp("/tmp", "shiori-probe-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(root)
	bundle, err := remotetls.EnsureBundle(remotetls.Options{Dir: filepath.Join(root, "tls"), IPs: []netip.Addr{ip}})
	if err != nil {
		return err
	}
	tcp, err := net.Listen("tcp", net.JoinHostPort(ip.String(), "0"))
	if err != nil {
		return err
	}
	web := &http.Server{Handler: httpsHandler(), TLSConfig: bundle.TLSConfig(), ReadHeaderTimeout: 5 * time.Second}
	defer web.Close()
	errs := make(chan error, 4)
	go func() { errs <- web.ServeTLS(tcp, "", "") }()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	fmt.Printf("https://%s %s\n", tcp.Addr(), bundle.CASPKIPin)
	if !standalone {
		inherited, err := socketapi.Inherited(os.Stdin)
		if err != nil {
			return err
		}
		defer inherited.Close()
		if err = os.Mkdir(filepath.Join(root, "local"), 0700); err != nil {
			return err
		}
		protocols := new(http.Protocols)
		protocols.SetUnencryptedHTTP2(true)
		for _, endpoint := range []struct {
			listen  func(string) (*net.UnixListener, func(), error)
			handler http.Handler
		}{
			{socketapi.Listen, routes("Echo", "Notify", "NotifySubsessionQueue")},
			{socketapi.ListenUI, uiHandler()},
		} {
			listener, cleanup, err := endpoint.listen(root)
			if err != nil {
				return err
			}
			defer cleanup()
			server := &http.Server{Protocols: protocols, Handler: endpoint.handler}
			defer server.Close()
			go func() { errs <- server.Serve(verifiedListener{listener, os.Getuid()}) }()
		}
		pair := &singleListener{conn: inherited, done: make(chan struct{})}
		server := &http.Server{Protocols: protocols, Handler: uiHandler(), ConnState: func(_ net.Conn, state http.ConnState) {
			if state == http.StateClosed {
				close(pair.done)
			}
		}}
		fmt.Println(root)
		go func() {
			err := server.Serve(pair)
			if errors.Is(err, net.ErrClosed) {
				err = nil
			}
			errs <- err
		}()
	}
	select {
	case err := <-errs:
		return err
	case <-ctx.Done():
		return nil
	}
}

func main() {
	addr := flag.String("https", "", "serve only HTTPS on a loopback or local Tailscale IP")
	flag.Parse()
	ip := netip.MustParseAddr("127.0.0.1")
	if *addr != "" {
		var err error
		ip, err = netip.ParseAddr(*addr)
		if err != nil || (!ip.IsLoopback() && !remotetls.IsTailscaleIP(ip)) {
			log.Fatal("expected loopback or Tailscale address")
		}
	}
	if err := run(ip, *addr != ""); err != nil {
		log.Fatal(err)
	}
}
