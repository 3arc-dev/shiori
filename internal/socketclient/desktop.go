package socketclient

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/3arc-dev/shiori/internal/socketapi"
	"github.com/3arc-dev/shiori/internal/state"
	"golang.org/x/sys/unix"
)

// Open uses ctx only for startup. The caller must close the returned client.
func Open(ctx context.Context, binary string) (*Client, error) {
	if !filepath.IsAbs(binary) {
		return nil, errors.New("Specify an absolute path to the Shiori binary")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	root, err := state.DefaultRoot()
	if err != nil {
		return nil, err
	}
	enabled, err := daemonEnabled(root)
	if err != nil {
		return nil, err
	}
	if enabled {
		return openDaemon(ctx, binary, root)
	}
	c, err := LaunchCore(binary, nil)
	if err != nil {
		return nil, err
	}
	// Confirm the core opened its store and acquired the serve lock.
	if err := c.Call(ctx, "app.status", nil, nil); err != nil {
		if ctx.Err() != nil {
			_ = c.cmd.Process.Kill()
		}
		closeErr := c.Close()
		if strings.HasPrefix(c.Stderr(), "Could not acquire serve.lock.") {
			return nil, errors.New("Another Shiori core is using this state directory. Close the other core or set daemon.enabled to true in local/config.json to connect to the running daemon.")
		}
		return nil, errors.Join(err, closeErr)
	}
	return c, nil
}

func daemonEnabled(root string) (bool, error) {
	data, err := os.ReadFile(filepath.Join(root, "local", "config.json"))
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	var config map[string]any
	if json.Unmarshal(data, &config) != nil || config == nil {
		return false, errors.New("Invalid local/config.json")
	}
	value, exists := config["daemon"]
	if !exists {
		return false, nil
	}
	daemon, ok := value.(map[string]any)
	if !ok {
		return false, errors.New("Invalid daemon configuration")
	}
	value, exists = daemon["enabled"]
	enabled, ok := value.(bool)
	if exists && !ok {
		return false, errors.New("daemon.enabled must be a boolean")
	}
	return enabled, nil
}

func openDaemon(ctx context.Context, binary, root string) (*Client, error) {
	output, err := exec.CommandContext(ctx, binary, "--version").Output()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil {
		return nil, fmt.Errorf("read Shiori version: %w", err)
	}
	version := strings.TrimSpace(string(output))
	if version == "" {
		return nil, errors.New("Missing Shiori version")
	}
	rpc, err := connectDaemon(ctx, binary, root)
	if err != nil {
		return nil, err
	}
	var status struct {
		StateRoot    string   `json:"stateRoot"`
		Instance     string   `json:"daemonInstanceId"`
		Capabilities []string `json:"capabilities"`
		Version      string   `json:"version"`
	}
	if err := rpc.Call(ctx, "app.status", nil, &status); err != nil {
		rpc.Close()
		return nil, err
	}
	if status.StateRoot != root || status.Instance == "" ||
		!slices.Contains(status.Capabilities, "daemon") ||
		!slices.Contains(status.Capabilities, "draft-generation") ||
		!slices.Contains(status.Capabilities, "stop-turn") {
		rpc.Close()
		return nil, errors.New("Incompatible Shiori daemon or mismatched state root")
	}
	if version != status.Version {
		fmt.Fprintf(os.Stderr, "Shiori daemon version %q differs from CLI version %q. Run shiori daemon restart to update it.\n", status.Version, version)
	}
	return &Client{rpc: rpc}, nil
}

func connectDaemon(ctx context.Context, binary, root string) (*socketapi.Client, error) {
	var startErr error
	var deadline time.Time
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		rpc, err := socketapi.DialUI(ctx, root)
		if err == nil || !(errors.Is(err, os.ErrNotExist) || errors.Is(err, unix.ECONNREFUSED)) {
			return rpc, err
		}
		if deadline.IsZero() {
			output, err := exec.CommandContext(ctx, binary, "daemon", "start").CombinedOutput()
			deadline = time.Now().Add(15 * time.Second)
			if err != nil {
				// Another launcher may be starting the service concurrently.
				startErr = fmt.Errorf("shiori daemon start: %w: %s", err, strings.TrimSpace(string(output)))
				deadline = time.Now().Add(3 * time.Second)
			}
			continue
		}
		if time.Now().After(deadline) {
			return nil, errors.Join(err, startErr)
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
}
