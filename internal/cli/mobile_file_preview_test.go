package cli

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/3arc-dev/shiori/internal/domain"
	"github.com/3arc-dev/shiori/internal/remote"
	"github.com/3arc-dev/shiori/internal/socketapi"
	"github.com/3arc-dev/shiori/internal/state"
	"golang.org/x/sys/unix"
)

func TestMobileFilePreviewHTTP(t *testing.T) {
	store, err := state.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	cwd, extra, outside := t.TempDir(), t.TempDir(), t.TempDir()
	dirs := []string{extra}
	if _, err := store.SaveProject("", domain.Project{Cwd: cwd, AdditionalDirs: &dirs}); err != nil {
		t.Fatal(err)
	}
	var id, unregisteredID string
	err = store.Update(func(tx *state.Tx) error {
		draft, _, err := tx.SaveDraft(state.DraftInput{Cwd: cwd, AdditionalDirs: dirs, Draft: domain.Draft{Provider: "pi", Prompt: "test"}}, time.Now())
		id = draft.ID
		if err != nil {
			return err
		}
		draft, _, err = tx.SaveDraft(state.DraftInput{Cwd: outside, Draft: domain.Draft{Provider: "pi", Prompt: "unregistered"}}, time.Now())
		unregisteredID = draft.ID
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	write := func(p string, data []byte) {
		t.Helper()
		if err := os.WriteFile(p, data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(cwd, "ok.md"), []byte("hello"))
	write(filepath.Join(extra, "extra.txt"), []byte("extra"))
	write(filepath.Join(outside, "secret.txt"), []byte("secret"))
	write(filepath.Join(cwd, "large.txt"), bytes.Repeat([]byte("x"), previewLimit+1))
	write(filepath.Join(cwd, ".env.txt"), []byte("synthetic"))
	if err := os.Symlink(outside, filepath.Join(cwd, "link")); err != nil {
		t.Fatal(err)
	}
	if err := unix.Mkfifo(filepath.Join(cwd, "fifo.txt"), 0600); err != nil {
		t.Fatal(err)
	}
	devices, err := remote.OpenDevices(filepath.Join(t.TempDir(), "devices.json"))
	if err != nil {
		t.Fatal(err)
	}
	code, err := devices.PairCode(time.Now())
	if err != nil {
		t.Fatal(err)
	}
	_, token, err := devices.Exchange(code, "test", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	c := &commandLine{store: store}
	preview := c.uiMethods(nil, func(error) {})["threads.previewFile"]
	if preview == nil || c.readMethods(nil, func(error) {})["threads.previewFile"] != nil {
		t.Fatal("project files must be accessible on UI transports but not shiori.sock")
	}
	g := &remote.Gateway{Devices: devices, Methods: socketapi.Methods{"threads.previewFile": preview}}
	server := httptest.NewTLSServer(g)
	defer server.Close()
	for _, tc := range []struct{ name, id, path, want, content string }{
		{"relative", id, "ok.md", "", "hello"}, {"absolute", id, filepath.Join(cwd, "ok.md"), "", "hello"}, {"additional", id, filepath.Join(extra, "extra.txt"), "", "extra"},
		{"missing thread", "00000000-0000-0000-0000-000000000000", "ok.md", "not_found", ""},
		{"unregistered work directory", unregisteredID, "secret.txt", "forbidden", ""},
		{"outside", id, filepath.Join(outside, "secret.txt"), "forbidden", ""}, {"traversal", id, "../outside.txt", "forbidden", ""},
		{"symlink", id, "link/secret.txt", "forbidden", ""}, {"fifo", id, "fifo.txt", "forbidden", ""},
		{"oversize", id, "large.txt", "invalid_params", ""}, {"secret name", id, ".env.txt", "forbidden", ""}, {"url", id, "https://example.org/ok.md", "invalid_params", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body, _ := json.Marshal(map[string]any{"v": 1, "id": 1, "method": "threads.previewFile", "params": map[string]string{"id": tc.id, "path": tc.path}})
			req, _ := http.NewRequest("POST", server.URL+"/rpc", bytes.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Authorization", "Bearer "+token)
			resp, err := server.Client().Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			var result struct {
				Result mobileFilePreview `json:"result"`
				Error  *socketapi.Error  `json:"error"`
			}
			if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
				t.Fatal(err)
			}
			if tc.want != "" {
				if result.Error == nil || result.Error.Code != tc.want {
					t.Fatalf("error = %+v, want %s", result.Error, tc.want)
				}
				return
			}
			if result.Error != nil || string(result.Result.Data) != tc.content {
				t.Fatalf("result=%+v error=%+v", result.Result, result.Error)
			}
		})
	}
}

func TestPreviewOpenDuringSymlinkReplacement(t *testing.T) {
	root, outside := t.TempDir(), t.TempDir()
	target := filepath.Join(root, "file.txt")
	if err := os.WriteFile(target, []byte("inside"), 0600); err != nil {
		t.Fatal(err)
	}
	secret := filepath.Join(outside, "secret.txt")
	if err := os.WriteFile(secret, []byte("outside"), 0600); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < 500; i++ {
			tmp := filepath.Join(root, "swap")
			if i%2 == 0 {
				_ = os.Symlink(secret, tmp)
			} else {
				_ = os.WriteFile(tmp, []byte("inside"), 0600)
			}
			_ = os.Rename(tmp, target)
		}
	}()
	for i := 0; i < 500; i++ {
		data, err := readPreview(root, "file.txt")
		if err == nil && string(data) != "inside" {
			t.Fatalf("read outside root: %q", data)
		}
	}
	<-done
}
