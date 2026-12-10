package runner

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"syscall"
	"time"

	"github.com/3arc-dev/shiori/internal/domain"
)

// CodexAppServer exposes the app-server JSON-RPC stream. Stderr and Err are
// available after Done closes. ImagePaths remain valid until the server exits.
type CodexAppServer struct {
	In         *os.File
	Out        *os.File
	Done       <-chan struct{}
	Stderr     string
	Err        error
	ImagePaths []string
}

// StartCodexAppServer starts a gated Codex child and supplies a writable stdin
// for JSON-RPC requests and responses. The caller owns Out and must drain it.
func StartCodexAppServer(ctx context.Context, command Command, images [][]byte, attach func(Identity) error) (*CodexAppServer, error) {
	if command.Provider != "codex" || !domain.ValidModeForProvider("codex", command.PermissionMode) {
		return nil, errors.New("Invalid Codex app-server execution settings")
	}
	var dir string
	if len(images) > 0 {
		var err error
		dir, err = os.MkdirTemp("", "shiori-images-*")
		if err != nil {
			return nil, err
		}
		for index, image := range images {
			path := filepath.Join(dir, "image-"+strconv.Itoa(index+1)+".jpg")
			if err := os.WriteFile(path, image, 0600); err != nil {
				_ = os.RemoveAll(dir)
				return nil, err
			}
			command.ImagePaths = append(command.ImagePaths, path)
		}
	}
	cleanup := func() {
		if dir != "" {
			_ = os.RemoveAll(dir)
		}
	}
	in, input, err := os.Pipe()
	if err != nil {
		cleanup()
		return nil, err
	}
	defer in.Close()
	command.AppServer = true
	p, err := startGated(ctx, command, []string{"_provider-child", "codex"}, in, attach)
	if p == nil {
		_ = input.Close()
		cleanup()
		return nil, err
	}
	if err != nil {
		_ = input.Close()
		_ = p.stdout.Close()
		_, waitErr := p.wait(context.Background(), syscall.SIGINT, 2*time.Second, 3*time.Second)
		cleanup()
		return nil, errors.Join(err, waitErr)
	}
	done := make(chan struct{})
	server := &CodexAppServer{In: input, Out: p.stdout, Done: done, ImagePaths: command.ImagePaths}
	go func() {
		defer close(done)
		defer input.Close()
		defer cleanup()
		server.Stderr, server.Err = p.wait(ctx, syscall.SIGINT, 2*time.Second, 3*time.Second)
	}()
	return server, nil
}
