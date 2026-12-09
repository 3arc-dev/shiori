package runner

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The production executable dispatches this internal argument to ProviderChild.
func TestMain(m *testing.M) {
	if len(os.Args) == 3 && os.Args[1] == "_provider-child" {
		if err := ProviderChild(os.Args[2:]); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func TestCodexAppServerBidirectionalAndImages(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "codex")
	script := "#!/bin/sh\n[ \"$1\" = app-server ] || exit 1\nIFS= read -r line\nprintf '%s\\n' \"$line\"\n"
	if err := os.WriteFile(bin, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	command := Command{Provider: "codex", Cwd: dir, PermissionMode: "inherit", Env: append(os.Environ(), "SHIORI_CODEX_BIN="+bin)}
	server, err := StartCodexAppServer(ctx, command, [][]byte{[]byte("synthetic image")}, func(Identity) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	defer server.Out.Close()
	if len(server.ImagePaths) != 1 {
		t.Fatalf("image paths = %v", server.ImagePaths)
	}
	if image, err := os.ReadFile(server.ImagePaths[0]); err != nil || string(image) != "synthetic image" {
		t.Fatalf("image = %q, err = %v", image, err)
	}
	if _, err := fmt.Fprintln(server.In, `{"id":1,"method":"initialize"}`); err != nil {
		t.Fatal(err)
	}
	line, err := bufio.NewReader(server.Out).ReadString('\n')
	if err != nil || strings.TrimSpace(line) != `{"id":1,"method":"initialize"}` {
		t.Fatalf("response = %q, err = %v", line, err)
	}
	<-server.Done
	if server.Err != nil {
		t.Fatalf("server: %v; stderr: %s", server.Err, server.Stderr)
	}
	if _, err := os.Stat(server.ImagePaths[0]); !os.IsNotExist(err) {
		t.Fatalf("image remains after exit: %v", err)
	}
}

func TestCodexAppServerRejectsOtherProvider(t *testing.T) {
	_, err := StartCodexAppServer(context.Background(), Command{Provider: "pi"}, nil, func(Identity) error { return nil })
	if err == nil {
		t.Fatal("accepted a non-Codex provider")
	}
}
