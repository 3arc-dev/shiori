package app

import (
	"context"
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/3arc-dev/shiori/internal/socketapi"
)

// PermissionReachability probes HTTP/2 only. It cannot determine whether a run ended.
func PermissionReachability(root, threadID string) string {
	path, err := permissionSocketPath(root, threadID)
	if err != nil {
		return "unknown"
	}
	dir, err := os.Lstat(filepath.Dir(path))
	if errors.Is(err, os.ErrNotExist) {
		return "unreachable"
	}
	if err != nil || !dir.IsDir() || !validOwned(dir, 0700) {
		return "unknown"
	}
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return "unreachable"
	}
	if err != nil || info.Mode()&os.ModeSocket == 0 || !validOwned(info, 0600) {
		return "unknown"
	}

	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	conn, err := (&net.Dialer{}).DialContext(ctx, "unix", path)
	if err != nil {
		return "unreachable"
	}
	defer conn.Close()
	raw, err := conn.(*net.UnixConn).SyscallConn()
	if err != nil {
		return "unknown"
	}
	var peerErr error
	if err := raw.Control(func(fd uintptr) { peerErr = socketapi.VerifyPeerUID(int(fd), os.Getuid()) }); err != nil || peerErr != nil {
		return "unknown"
	}

	var protocols http.Protocols
	protocols.SetUnencryptedHTTP2(true)
	transport := &http.Transport{
		Protocols:   &protocols,
		DialContext: func(context.Context, string, string) (net.Conn, error) { return conn, nil },
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://localhost/", nil)
	if err != nil {
		return "unknown"
	}
	// RoundTrip never follows redirects. Even a 404 confirms the server responded.
	resp, err := transport.RoundTrip(req)
	if err != nil {
		return "unreachable"
	}
	resp.Body.Close()
	return "reachable"
}
