package cli

import (
	"context"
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
	"github.com/3arc-dev/shiori/internal/wire"
)

type remoteConfig struct {
	MachinePrefix string `json:"machinePrefix,omitempty"`
	MachineName   string `json:"machineName"`
	AllowLAN      bool   `json:"allowLAN"`
	Enabled       bool   `json:"enabled"`
	Bind          string `json:"bind"`
	DNSName       string `json:"dnsName"`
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

func machineIdentity(store *state.Store, config remoteConfig, name string, supplied *string) (remoteConfig, error) {
	if !remote.ValidDeviceName(name) {
		return config, domain.Invalid("Enter a machine name of up to 128 bytes without surrounding spaces or control characters")
	}
	prefix := config.MachinePrefix
	if supplied != nil {
		prefix = *supplied
	}
	if prefix == "" {
		prefix = domain.DefaultMachinePrefix(name)
	}
	if !domain.ValidMachinePrefix(prefix) {
		return config, domain.Invalid("Enter a machine prefix using ASCII letters or digits")
	}
	prefix = strings.ToLower(prefix)
	prefixes, err := store.MachinePrefixes()
	if err != nil {
		return config, err
	}
	for owner, other := range prefixes {
		if owner != store.MachineID() && other == prefix {
			return config, domain.Invalid("This machine prefix is already in use")
		}
	}
	config.MachineName, config.MachinePrefix = name, prefix
	return config, nil
}

func initialMachineIdentity(store *state.Store, config remoteConfig, fallback string) (remoteConfig, error) {
	if config.MachinePrefix != "" {
		return config, nil
	}
	name := config.MachineName
	if name == "" {
		name = fallback
	}
	if name == "" {
		name, _ = os.Hostname()
	}
	return machineIdentity(store, config, name, nil)
}

// Freeze a default once for older installations.
func ensureMachineIdentity(store *state.Store, fallback string) error {
	config, err := readRemoteConfig(store.Root())
	if err != nil {
		return err
	}
	next, err := initialMachineIdentity(store, config, fallback)
	if err != nil || next == config {
		return err
	}
	return saveRemoteConfig(store, config, next)
}

func setupRemote(ctx context.Context, store *state.Store, instance string, uiMethods, remoteMethods socketapi.Methods, warn func(error)) func() {
	root := store.Root()
	if prefixes, err := store.MachinePrefixes(); err == nil && len(prefixes) > 0 {
		if err := ensureMachineIdentity(store, ""); err != nil {
			warn(err)
		}
	}
	syncer := remote.StartSync(ctx, store, warn, applyPreferences)
	registerTargetMethods(store, syncer, uiMethods)
	uiMethods["remote.handoffWrites"] = handle(func(_ context.Context, p struct {
		Action            string
		AllReadersUpdated bool
	}) (any, error) {
		switch p.Action {
		case "status":
		case "enable", "disable":
			if p.Action == "enable" && !p.AllReadersUpdated {
				return nil, domain.Invalid("Update all readers first. Downgrades are unsupported after writing a handoff")
			}
			if err := store.SetHandoffWrites(p.Action == "enable"); err != nil {
				return nil, err
			}
		default:
			return nil, domain.Invalid("Choose handoff write status, enable or disable")
		}
		enabled, err := store.HandoffWrites()
		return map[string]bool{"enabled": enabled}, err
	})
	uiMethods["sync.status"] = handle(func(_ context.Context, p struct{ Name string }) (any, error) {
		return syncer.Status(p.Name)
	})
	uiMethods["sync.set"] = handle(func(_ context.Context, p struct {
		Name, DeviceID string
		Enabled        *bool
	}) (any, error) {
		if p.Enabled == nil {
			return nil, domain.Invalid("Specify whether to sync history")
		}
		status, err := syncer.Set(p.Name, p.DeviceID, *p.Enabled)
		return map[string]any{"status": status}, err
	})
	uiMethods["sync.pull"] = handle(func(ctx context.Context, p struct{ Name, DeviceID string }) (any, error) {
		status, err := syncer.Pull(ctx, p.Name, p.DeviceID)
		return map[string]any{"status": status}, err
	})
	var mu sync.RWMutex
	handlers := socketapi.Methods{}
	devices, openErr := remote.OpenDevices(store)
	var gateway *remote.Gateway
	if openErr == nil {
		registerDeviceManagement(handlers, devices)
		gateway = newRemoteGateway(store, devices, instance, remoteMethods, warn)
	} else {
		warn(fmt.Errorf("Could not read the local device registry: %w", openErr))
	}
	var stop func()
	start := func(config remoteConfig, persist func() error) error {
		if openErr != nil {
			return openErr
		}
		shutdown, err := startRemote(ctx, root, config, handlers, gateway, warn, persist)
		if err != nil {
			return err
		}
		stop = shutdown
		return nil
	}
	config, err := readRemoteConfig(root)
	if err == nil && config.Enabled {
		err = start(config, nil)
	}
	if err != nil {
		warn(fmt.Errorf("could not start remote connections: %w", err))
	}
	for _, method := range []string{"remote.pair", "remote.devices", "remote.revoke", "remote.pending", "remote.decide", "remote.scope"} {
		uiMethods[method] = func(ctx context.Context, raw json.RawMessage) (any, *socketapi.Error) {
			mu.RLock()
			defer mu.RUnlock()
			if openErr != nil {
				return nil, &socketapi.Error{Code: "internal", Message: "Could not read local device registry"}
			}
			if handlers[method] == nil {
				return nil, &socketapi.Error{Code: "remote_disabled", Message: "Remote connections are disabled"}
			}
			return handlers[method](ctx, raw)
		}
	}
	enable := func(requestCtx context.Context, config, identity remoteConfig) (remoteConfig, error) {
		if stop != nil {
			return config, nil
		}
		next, err := completeRemoteConfig(requestCtx, identity)
		if err != nil {
			return config, err
		}
		return next, start(next, func() error { return saveRemoteConfig(store, config, next) })
	}
	uiMethods["remote.sharing"] = handle(func(requestCtx context.Context, p struct {
		Action, MachineName, Code string
		MachinePrefix             *string
	}) (any, error) {
		mu.Lock()
		defer mu.Unlock()
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if openErr != nil {
			return nil, openErr
		}
		config, err := readRemoteConfig(root)
		if err != nil {
			return nil, err
		}
		switch p.Action {
		case "status":
		case "enable", "rename":
			next, identityErr := machineIdentity(store, config, p.MachineName, p.MachinePrefix)
			if identityErr != nil {
				return nil, identityErr
			}
			if p.Action == "enable" && stop == nil {
				config, err = enable(requestCtx, config, next)
			} else {
				err = saveRemoteConfig(store, config, next)
				config = next
			}
		case "disable":
			next := config
			next.Enabled = false
			if err = saveRemoteConfig(store, config, next); err == nil {
				if stop != nil {
					stop()
					stop = nil
				}
				delete(handlers, "remote.pair")
				devices.CancelCode("")
			}
		case "cancel":
			if p.Code == "" {
				return nil, domain.Invalid("Missing pairing code")
			}
			devices.CancelCode(p.Code)
		default:
			return nil, domain.Invalid("Unknown sharing action")
		}
		if err != nil {
			return nil, err
		}
		writes, err := store.HandoffWrites()
		return map[string]any{"enabled": stop != nil, "machineName": config.MachineName, "machinePrefix": config.MachinePrefix, "handoffWrites": writes}, err
	})
	uiMethods["remote.enableAndPair"] = handle(func(requestCtx context.Context, params pairParams) (any, error) {
		mu.Lock()
		defer mu.Unlock()
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if stop == nil {
			config, err := readRemoteConfig(root)
			if err != nil {
				return nil, err
			}
			name := config.MachineName
			if name == "" {
				name, _ = os.Hostname()
			}
			next, err := machineIdentity(store, config, name, nil)
			if err != nil {
				return nil, err
			}
			if _, err := enable(requestCtx, config, next); err != nil {
				return nil, err
			}
		}
		raw, err := json.Marshal(params)
		if err != nil {
			return nil, err
		}
		result, rpcErr := handlers["remote.pair"](requestCtx, raw)
		if rpcErr != nil {
			return nil, rpcErr
		}
		return result, nil
	})
	return func() {
		syncer.Close()
		mu.Lock()
		defer mu.Unlock()
		if stop != nil {
			stop()
		}
	}
}

type pairParams struct {
	ReplacementToken *string `json:"replacementToken,omitempty"`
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
		fields["enabled"], _ = json.Marshal(next.Enabled)
		fields["bind"] = bind
		if next.MachinePrefix != "" {
			fields["machinePrefix"], _ = json.Marshal(next.MachinePrefix)
		}
		if next.MachineName != "" {
			fields["machineName"], _ = json.Marshal(next.MachineName)
		}
		config["remote"], err = json.Marshal(fields)
		return err
	})
}

func registerDeviceManagement(methods socketapi.Methods, devices *remote.Devices) {
	methods["remote.devices"] = handle(func(_ context.Context, _ struct{}) (any, error) { return devices.List() })
	methods["remote.pending"] = handle(func(_ context.Context, _ struct{}) (any, error) { return devices.Pending(), nil })
	methods["remote.decide"] = handle(func(_ context.Context, p struct {
		ID          string
		Approve     *bool
		AllProjects bool
		Scope       wire.Scope
	}) (any, error) {
		if p.Approve == nil || p.ID == "" {
			return nil, domain.Invalid("Select a pending device and a decision")
		}
		return struct{}{}, devices.DecideProjects(p.ID, *p.Approve, p.Scope, p.AllProjects)
	})
	methods["remote.scope"] = handle(func(_ context.Context, p struct {
		ID    string
		Scope wire.Scope
	}) (any, error) {
		return struct{}{}, devices.SetScope(p.ID, p.Scope)
	})
	methods["remote.revoke"] = handle(func(_ context.Context, p struct {
		ID string `json:"id"`
	}) (any, error) {
		if p.ID == "" || len(p.ID) > 128 {
			return nil, domain.Invalid("Invalid device ID")
		}
		return struct{}{}, devices.Revoke(p.ID)
	})
}

func newRemoteGateway(store *state.Store, devices *remote.Devices, instance string, methods socketapi.Methods, warn func(error)) *remote.Gateway {
	devices.Warn = warn
	return &remote.Gateway{MachineIdentity: func() (string, string) {
		config, _ := readRemoteConfig(store.Root())
		return config.MachineName, config.MachinePrefix
	}, Devices: devices, Instance: instance, MachineID: store.MachineID(), Methods: methods, Audit: store.RemoteAudit(), Warn: warn}
}

func startRemote(ctx context.Context, root string, config remoteConfig, methods socketapi.Methods, gateway *remote.Gateway, warn func(error), persist func() error) (func(), error) {
	addr, err := remotetls.ValidateGatewayBindAddr(config.Bind, config.AllowLAN)
	if err != nil {
		return nil, err
	}
	bundle, err := remotetls.NewLiveBundle(remotetls.Options{Dir: filepath.Join(root, "local", "remote"), IPs: []netip.Addr{addr.Addr()}, DNSNames: []string{config.DNSName}})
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
	origin := "https://" + addr.String()
	methods["remote.pair"] = handle(func(_ context.Context, params pairParams) (any, error) {
		code, token, err := gateway.Devices.IssuePairCode(time.Now(), params.ReplacementToken)
		if token != "" {
			return map[string]string{"replacementToken": token}, nil
		}
		if err != nil {
			return nil, err
		}
		q := url.Values{"url": {origin}, "pin": {bundle.CASPKIPin()}, "code": {code}}
		return map[string]string{"uri": "shiori-pair://v1?" + q.Encode()}, nil
	})
	remoteCtx, stop := context.WithCancel(ctx)
	server := &http.Server{Handler: gateway, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second, HTTP2: &http.HTTP2Config{WriteByteTimeout: 10 * time.Second, SendPingTimeout: 20 * time.Second, PingTimeout: 10 * time.Second}, IdleTimeout: 30 * time.Second, MaxHeaderBytes: 8192, TLSConfig: bundle.TLSConfig(),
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
		if err := server.ServeTLS(listener, "", ""); err != nil && !errors.Is(err, http.ErrServerClosed) {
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

const sharingUsage = "shiori remote sharing status | enable NAME [PREFIX] | rename NAME [PREFIX] | disable | cancel (read pairing URI from stdin)"

func (c *commandLine) remoteCommand(args []string) error {
	if len(args) > 0 {
		switch args[0] {
		case "sharing":
			if len(args) == 2 && (args[1] == "--help" || args[1] == "-h") {
				_, err := fmt.Fprintln(c.out, "Usage: "+sharingUsage)
				return err
			}
		case "handoff":
			return c.remoteHandoffCommand(args[1:])
		case "targets", "projects", "run", "show", "answer", "continue", "rewind", "undo-rewind":
			return c.remoteClientCommand(args[0], args[1:])
		}
	}
	if len(args) == 0 || (len(args) == 1 && (args[0] == "--help" || args[0] == "-h")) {
		const usage = "Usage: shiori remote pair | enable-and-pair | pending | approve ID SCOPE [--all-projects] | deny ID | devices | scope ID SCOPE | revoke ID | allowed-projects | allow-project PROJECT_ID on|off | handoff-writes status|disable|enable --all-readers-updated | targets | sync [NAME [status|on|off|now]] | projects | run | show | answer\nSCOPE: read-only, execute or full. Only full accepts --all-projects.\n" + sharingUsage + "\nshiori remote ntfy-endpoint (read endpoint from stdin)\n" + remoteHandoffUsage
		if len(args) == 1 {
			_, err := io.WriteString(c.out, usage)
			return err
		}
		return errors.New(strings.TrimRight(usage, "\n"))
	}
	method, params, err := remoteCommandRequest(args)
	if err != nil {
		return err
	}
	root, err := state.DefaultRoot()
	if err != nil {
		return err
	}
	if method == "remote.sharing" && params["action"] == "cancel" {
		b, err := io.ReadAll(io.LimitReader(c.in, 2049))
		if err != nil {
			return err
		}
		_, code, err := remote.ParseOffer(string(b))
		if err != nil {
			return err
		}
		params["code"] = code
	}
	var endpoint string
	if method == "mobileNotifications.set" {
		endpoint, err = readNotificationEndpoint(c.in)
		if err != nil {
			return err
		}
	}
	timeout := 5 * time.Second
	if method == "sync.pull" {
		timeout = 30 * time.Minute
	}
	ctx, cancel := context.WithTimeout(c.ctx, timeout)
	defer cancel()
	client, err := socketapi.DialUI(ctx, root)
	if err != nil {
		return err
	}
	defer client.Close()
	if method == "mobileNotifications.set" {
		var current mobileNotificationsConfig
		if err := client.Call(ctx, "mobileNotifications.get", nil, &current); err != nil {
			return err
		}
		current.Endpoint = endpoint
		// Never print the endpoint returned by the settings API.
		return client.Call(ctx, method, current, nil)
	}
	var result json.RawMessage
	if err = client.Call(ctx, method, params, &result); err != nil {
		return err
	}
	if method == "remote.pair" || method == "remote.enableAndPair" {
		var p struct {
			URI string `json:"uri"`
		}
		if err = json.Unmarshal(result, &p); err != nil {
			return err
		}
		return writePairingOutput(c.out, p.URI)
	}
	_, err = fmt.Fprintln(c.out, string(result))
	return err
}

func readNotificationEndpoint(in io.Reader) (string, error) {
	const maxBytes = 2048
	// Allow a trailing CRLF and one extra byte to detect truncated input.
	b, err := io.ReadAll(io.LimitReader(in, maxBytes+3))
	if err != nil {
		return "", err
	}
	endpoint := strings.TrimSpace(string(b))
	if len(b) == maxBytes+3 || endpoint == "" || len(endpoint) > maxBytes {
		return "", errors.New("read a nonempty ntfy endpoint of up to 2048 bytes from stdin")
	}
	return endpoint, nil
}

func remoteCommandRequest(args []string) (string, map[string]any, error) {
	if len(args) == 0 {
		return "", nil, errors.New("Remote operation is required")
	}
	switch args[0] {
	case "sharing":
		if len(args) == 2 && (args[1] == "status" || args[1] == "disable" || args[1] == "cancel") {
			return "remote.sharing", map[string]any{"action": args[1]}, nil
		}
		if (len(args) == 3 || len(args) == 4) && (args[1] == "enable" || args[1] == "rename") && remote.ValidDeviceName(args[2]) {
			params := map[string]any{"action": args[1], "machineName": args[2]}
			if len(args) == 4 {
				if args[3] != "" && !domain.ValidMachinePrefix(args[3]) {
					return "", nil, errors.New("use one or two ASCII letters or digits for the machine prefix")
				}
				params["machinePrefix"] = args[3]
			}
			return "remote.sharing", params, nil
		}
		return "", nil, errors.New("Usage: " + sharingUsage)
	case "ntfy-endpoint":
		if len(args) != 1 {
			return "", nil, errors.New("Usage: shiori remote ntfy-endpoint (read endpoint from stdin)")
		}
		return "mobileNotifications.set", map[string]any{}, nil
	case "handoff-writes":
		if len(args) == 2 && (args[1] == "status" || args[1] == "disable") {
			return "remote.handoffWrites", map[string]any{"action": args[1]}, nil
		}
		if len(args) == 3 && args[1] == "enable" && args[2] == "--all-readers-updated" {
			return "remote.handoffWrites", map[string]any{"action": "enable", "allReadersUpdated": true}, nil
		}
		return "", nil, errors.New("Usage: shiori remote handoff-writes status | disable | enable --all-readers-updated (no downgrades after first use)")
	case "pair", "devices", "pending", "enable-and-pair", "allowed-projects":
		if len(args) != 1 {
			return "", nil, errors.New("Unexpected arguments")
		}
		method := "remote." + args[0]
		switch args[0] {
		case "enable-and-pair":
			method = "remote.enableAndPair"
		case "allowed-projects":
			method = "executionProjects.get"
		}
		return method, map[string]any{}, nil
	case "revoke", "deny":
		if len(args) != 2 || strings.TrimSpace(args[1]) == "" {
			return "", nil, fmt.Errorf("Usage: shiori remote %s <id>", args[0])
		}
		if args[0] == "deny" {
			return "remote.decide", map[string]any{"id": args[1], "approve": false}, nil
		}
		return "remote.revoke", map[string]any{"id": args[1]}, nil
	case "approve", "scope":
		if len(args) == 4 && args[0] == "approve" && strings.TrimSpace(args[1]) != "" && args[2] == "full" && args[3] == "--all-projects" {
			return "remote.decide", map[string]any{"id": args[1], "approve": true, "scope": "full", "allProjects": true}, nil
		}
		if len(args) != 3 || strings.TrimSpace(args[1]) == "" || (args[2] != "read-only" && args[2] != "execute" && args[2] != "full") {
			return "", nil, fmt.Errorf("Usage: shiori remote %s <id> <read-only|execute|full>", args[0])
		}
		params := map[string]any{"id": args[1], "scope": args[2]}
		if args[0] == "approve" {
			params["approve"] = true
			return "remote.decide", params, nil
		}
		return "remote.scope", params, nil
	case "sync":
		if len(args) == 1 {
			return "sync.status", map[string]any{}, nil
		}
		const usage = "Usage: shiori remote sync [NAME [status|on|off|now]]"
		if len(args) > 3 || strings.TrimSpace(args[1]) == "" {
			return "", nil, errors.New(usage)
		}
		params := map[string]any{"name": args[1]}
		if len(args) == 2 || args[2] == "status" {
			return "sync.status", params, nil
		}
		switch args[2] {
		case "on", "off":
			params["enabled"] = args[2] == "on"
			return "sync.set", params, nil
		case "now":
			return "sync.pull", params, nil
		default:
			return "", nil, errors.New(usage)
		}
	case "allow-project":
		if len(args) != 3 || strings.TrimSpace(args[1]) == "" || (args[2] != "on" && args[2] != "off") {
			return "", nil, errors.New("Usage: shiori remote allow-project <projectId> <on|off>")
		}
		return "executionProjects.set", map[string]any{"projectId": args[1], "allow": args[2] == "on"}, nil
	default:
		return "", nil, errors.New("Unknown remote operation")
	}
}
