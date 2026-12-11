package cli

import (
	"context"
	"crypto/tls"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/3arc-dev/shiori/internal/domain"
	"github.com/3arc-dev/shiori/internal/remote"
	"github.com/3arc-dev/shiori/internal/remotetls"
	"github.com/3arc-dev/shiori/internal/socketapi"
	"github.com/3arc-dev/shiori/internal/state"
)

type remoteConfig struct {
	Enabled bool   `json:"enabled"`
	Bind    string `json:"bind"`
	DNSName string `json:"dnsName"`
}

func readRemoteConfig(root string) (remoteConfig, error) {
	var config struct {
		Remote remoteConfig `json:"remote"`
	}
	data, err := os.ReadFile(filepath.Join(root, "local", "config.json"))
	if errors.Is(err, os.ErrNotExist) {
		return remoteConfig{}, nil
	}
	if err != nil {
		return remoteConfig{}, err
	}
	if err = json.Unmarshal(data, &config); err != nil {
		return remoteConfig{}, fmt.Errorf("remote configuration: %w", err)
	}
	return config.Remote, nil
}

func setupRemote(ctx context.Context, store *state.Store, instance string, uiMethods, remoteMethods socketapi.Methods, warn func(error)) func() {
	root := store.Root()
	var mu sync.RWMutex
	var handlers socketapi.Methods
	var stop func()
	start := func(config remoteConfig, persist func() error) error {
		registered := socketapi.Methods{}
		shutdown, err := startRemote(ctx, root, instance, config, registered, remoteMethods, warn, persist)
		if err != nil {
			return err
		}
		handlers, stop = registered, shutdown
		return nil
	}
	config, err := readRemoteConfig(root)
	if err == nil && config.Enabled {
		err = start(config, nil)
	}
	if err != nil {
		warn(fmt.Errorf("could not start the iPhone connection: %w", err))
	}
	for _, method := range []string{"remote.pair", "remote.devices", "remote.revoke"} {
		uiMethods[method] = func(ctx context.Context, raw json.RawMessage) (any, *socketapi.Error) {
			mu.RLock()
			defer mu.RUnlock()
			if handlers == nil {
				return nil, &socketapi.Error{Code: "remote_disabled", Message: "iPhone connections are disabled"}
			}
			return handlers[method](ctx, raw)
		}
	}
	uiMethods["remote.enableAndPair"] = handle(func(requestCtx context.Context, _ struct{}) (any, error) {
		mu.Lock()
		defer mu.Unlock()
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if handlers == nil {
			config, err := readRemoteConfig(root)
			if err != nil {
				return nil, err
			}
			next, err := completeRemoteConfig(requestCtx, config)
			if err != nil {
				return nil, err
			}
			if err := start(next, func() error { return saveRemoteConfig(store, config, next) }); err != nil {
				return nil, err
			}
		}
		result, rpcErr := handlers["remote.pair"](requestCtx, nil)
		if rpcErr != nil {
			return nil, rpcErr
		}
		return result, nil
	})
	return func() {
		mu.Lock()
		defer mu.Unlock()
		if stop != nil {
			stop()
		}
	}
}

func completeRemoteConfig(ctx context.Context, config remoteConfig) (remoteConfig, error) {
	if config.Bind == "" {
		// Use Tailscale's actual address; other interfaces can also use CGNAT addresses.
		binary, err := exec.LookPath("tailscale")
		if err != nil && runtime.GOOS == "darwin" {
			binary = "/Applications/Tailscale.app/Contents/MacOS/Tailscale"
		}
		ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
		defer cancel()
		output, err := exec.CommandContext(ctx, binary, "ip", "-4").Output()
		ipv4, parseErr := netip.ParseAddr(strings.TrimSpace(string(output)))
		if err != nil || parseErr != nil || !ipv4.Is4() || !remotetls.IsTailscaleIP(ipv4) {
			return remoteConfig{}, domain.Invalid("Connect Tailscale on this machine and try again")
		}
		config.Bind = netip.AddrPortFrom(ipv4, 4318).String()
	}
	config.Enabled = true
	return config, nil
}

func saveRemoteConfig(store *state.Store, previous, next remoteConfig) error {
	return store.UpdateLocalConfig(func(config map[string]json.RawMessage) error {
		fields := map[string]json.RawMessage{}
		if raw := config["remote"]; raw != nil {
			var current remoteConfig
			if err := json.Unmarshal(raw, &current); err != nil {
				return err
			}
			if current != previous {
				return domain.ErrConflict
			}
			if err := json.Unmarshal(raw, &fields); err != nil {
				return err
			}
		} else if previous != (remoteConfig{}) {
			return domain.ErrConflict
		}
		if fields == nil {
			fields = map[string]json.RawMessage{}
		}
		bind, err := json.Marshal(next.Bind)
		if err != nil {
			return err
		}
		fields["enabled"], fields["bind"] = json.RawMessage("true"), bind
		config["remote"], err = json.Marshal(fields)
		return err
	})
}

func startRemote(ctx context.Context, root, instance string, config remoteConfig, methods, remoteMethods socketapi.Methods, warn func(error), persist func() error) (func(), error) {
	addr, err := remotetls.ValidateTailscaleBindAddr(config.Bind)
	if err != nil {
		return nil, err
	}
	bundle, err := remotetls.NewLiveBundle(remotetls.Options{Dir: filepath.Join(root, "local", "remote"), IPs: []netip.Addr{addr.Addr()}, DNSNames: []string{config.DNSName}})
	if err != nil {
		return nil, err
	}
	devices, err := remote.OpenDevices(filepath.Join(root, "local", "devices.json"))
	if err != nil {
		return nil, err
	}
	listener, err := net.Listen("tcp", addr.String())
	if err != nil {
		return nil, err
	}
	if persist != nil {
		if err := persist(); err != nil {
			listener.Close()
			return nil, err
		}
	}
	gateway := &remote.Gateway{Devices: devices, Instance: instance, Methods: remoteMethods, Audit: &remote.Audit{Path: filepath.Join(root, "events", "remote-audit.jsonl")}, Warn: warn}
	origin := "https://" + addr.String()
	methods["remote.pair"] = handle(func(_ context.Context, _ struct{}) (any, error) {
		code, err := gateway.NewCode(time.Now())
		if err != nil {
			return nil, err
		}
		q := url.Values{"url": {origin}, "pin": {bundle.CASPKIPin()}, "code": {code}}
		return map[string]string{"uri": "shiori-pair://v1?" + q.Encode()}, nil
	})
	methods["remote.devices"] = handle(func(_ context.Context, _ struct{}) (any, error) { return devices.List(), nil })
	methods["remote.revoke"] = handle(func(_ context.Context, p struct {
		ID string `json:"id"`
	}) (any, error) {
		if p.ID == "" || len(p.ID) > 128 {
			return nil, domain.Invalid("Invalid device ID")
		}
		return struct{}{}, devices.Revoke(p.ID)
	})
	remoteCtx, stop := context.WithCancel(ctx)
	server := &http.Server{Handler: gateway, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second, WriteTimeout: 35 * time.Second, IdleTimeout: 30 * time.Second, MaxHeaderBytes: 8192, TLSConfig: bundle.TLSConfig(),
		BaseContext: func(net.Listener) context.Context { return remoteCtx },
	}
	renewed := make(chan struct{})
	go func() {
		defer close(renewed)
		bundle.Run(remoteCtx, warn)
	}()
	done := make(chan struct{})
	go func() {
		defer close(done)
		if err := server.Serve(tls.NewListener(listener, server.TLSConfig)); err != nil && !errors.Is(err, http.ErrServerClosed) {
			warn(err)
		}
	}()
	return func() {
		stop()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		if err := server.Shutdown(shutdownCtx); err != nil {
			_ = server.Close()
		}
		<-done
		<-renewed
	}, nil
}

func (c *commandLine) remoteCommand(args []string) error {
	if len(args) > 0 {
		switch args[0] {
		case "targets", "projects", "run", "show", "answer":
			return c.remoteClientCommand(args[0], args[1:])
		}
	}
	if len(args) == 0 || (len(args) == 1 && (args[0] == "--help" || args[0] == "-h")) {
		const usage = "Usage: shiori remote pair | devices | revoke <deviceId> | targets | projects | run | show | answer\n"
		if len(args) == 1 {
			_, err := io.WriteString(c.out, usage)
			return err
		}
		return errors.New(strings.TrimRight(usage, "\n"))
	}
	method := args[0]
	var params any = struct{}{}
	switch method {
	case "pair", "devices":
		if len(args) != 1 {
			return errors.New("Unexpected arguments")
		}
	case "revoke":
		if len(args) != 2 {
			return errors.New("Device ID is required")
		}
		params = map[string]string{"id": args[1]}
	default:
		return errors.New("Unknown remote operation")
	}
	root, err := state.DefaultRoot()
	if err != nil {
		return err
	}
	conn, err := net.DialTimeout("unix", filepath.Join(root, "local", "run", "ui.sock"), 3*time.Second)
	if err != nil {
		return err
	}
	defer conn.Close()
	unixConn, ok := conn.(*net.UnixConn)
	if !ok {
		return errors.New("A Unix socket is required")
	}
	raw, err := unixConn.SyscallConn()
	if err != nil {
		return err
	}
	var peerErr error
	if err := raw.Control(func(fd uintptr) { peerErr = socketapi.VerifyPeerUID(int(fd), os.Getuid()) }); err != nil {
		return err
	}
	if peerErr != nil {
		return peerErr
	}
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	b, err := json.Marshal(map[string]any{"v": 1, "id": 1, "method": "remote." + method, "params": params})
	if err != nil {
		return err
	}
	if err = binary.Write(conn, binary.BigEndian, uint32(len(b))); err != nil {
		return err
	}
	if _, err = conn.Write(b); err != nil {
		return err
	}
	var n uint32
	if err = binary.Read(conn, binary.BigEndian, &n); err != nil {
		return err
	}
	if n > 1<<20 {
		return errors.New("Response is too large")
	}
	b = make([]byte, n)
	if _, err = io.ReadFull(conn, b); err != nil {
		return err
	}
	var reply struct {
		Result json.RawMessage  `json:"result"`
		Error  *socketapi.Error `json:"error"`
	}
	if err = json.Unmarshal(b, &reply); err != nil {
		return err
	}
	if reply.Error != nil {
		return errors.New(reply.Error.Message)
	}
	if method == "pair" {
		var p struct {
			URI string `json:"uri"`
		}
		if err = json.Unmarshal(reply.Result, &p); err != nil {
			return err
		}
		return writePairingOutput(c.out, p.URI)
	}
	_, err = fmt.Fprintln(c.out, string(reply.Result))
	return err
}
