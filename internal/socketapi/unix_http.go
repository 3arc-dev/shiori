package socketapi

import (
	"context"
	"net"
	"net/http"
	"sync"
	"time"
)

func unixProtocols() *http.Protocols {
	var protocols http.Protocols
	protocols.SetUnencryptedHTTP2(true)
	return &protocols
}

func unixHTTP2Config() *http.HTTP2Config {
	return &http.HTTP2Config{
		SendPingTimeout:  2 * time.Minute,
		WriteByteTimeout: 10 * time.Second,
	}
}

// singleListener adapts one verified socket to http.Server.Serve. The second
// Accept waits for the peer to disconnect or the owner to cancel the server.
type singleListener struct {
	conn     net.Conn
	accepted bool
	lifetime context.Context
	cancel   context.CancelFunc
}

func (l *singleListener) Accept() (net.Conn, error) {
	if !l.accepted {
		l.accepted = true
		return l.conn, nil
	}
	<-l.lifetime.Done()
	return nil, net.ErrClosed
}

func (l *singleListener) Close() error   { l.cancel(); return nil }
func (l *singleListener) Addr() net.Addr { return l.conn.LocalAddr() }

// HTTP/2 flow control can block one stream without blocking socket writes.
// Bound that stream's writes independently of long-running RPC execution.
type streamWriter struct{ http.ResponseWriter }

func (w streamWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (w streamWriter) Write(b []byte) (int, error) {
	_ = http.NewResponseController(w.ResponseWriter).SetWriteDeadline(time.Now().Add(40 * time.Second))
	return w.ResponseWriter.Write(b)
}

func (w streamWriter) Flush() {
	ctl := http.NewResponseController(w.ResponseWriter)
	_ = ctl.SetWriteDeadline(time.Now().Add(40 * time.Second))
	_ = ctl.Flush()
}

func serveConnection(parent context.Context, conn net.Conn, mux http.Handler, disconnect context.CancelFunc, worker bool) {
	lifetime, cancel := context.WithCancel(parent)
	listener := &singleListener{conn: conn, lifetime: lifetime, cancel: cancel}
	var handlers sync.RWMutex
	server := &http.Server{
		Protocols:         unixProtocols(),
		HTTP2:             unixHTTP2Config(),
		ReadHeaderTimeout: 10 * time.Second,
		BaseContext:       func(net.Listener) context.Context { return lifetime },
		ConnContext: func(ctx context.Context, _ net.Conn) context.Context {
			return WithConnection(ctx, lifetime)
		},
		ConnState: func(_ net.Conn, state http.ConnState) {
			if state == http.StateClosed {
				cancel()
			}
		},
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			handlers.RLock()
			defer handlers.RUnlock()
			if lifetime.Err() != nil {
				http.Error(w, "Socket closed", http.StatusServiceUnavailable)
				return
			}
			mux.ServeHTTP(streamWriter{w}, r)
		}),
	}
	_ = server.Serve(listener)
	cancel()
	if worker && parent.Err() != nil {
		// A final answer can finish the run before HTTP/2 sends its reply.
		// Drain in-flight replies without letting a stalled peer keep the worker alive.
		ctx, stop := context.WithTimeout(context.Background(), time.Second)
		_ = server.Shutdown(ctx)
		stop()
	}
	_ = server.Close()
	if disconnect != nil {
		disconnect()
	}
	// Close interrupts streams but does not join HTTP/2 handlers. The write
	// lock drains active calls and late arrivals see a canceled lifetime.
	handlers.Lock()
	handlers.Unlock()
}
