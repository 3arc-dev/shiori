package app

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/3arc-dev/shiori/internal/judgekeys"
	"github.com/3arc-dev/shiori/internal/state"
	"golang.org/x/sys/unix"
)

var errJudgeCredential = errors.New("judge credential unavailable")

// judgeCredentialBinding mirrors autoApprove.judgeCredential in local config.
type judgeCredentialBinding struct {
	Ref     string `json:"ref"`
	Preset  string `json:"preset"`
	BaseURL string `json:"baseURL"`
}
type judgeCredentialInput struct {
	Settings  state.JudgeSettings
	ProjectID string
	Binding   judgeCredentialBinding
	// BindingVerified is set only after the caller verifies current project and gate.
	BindingVerified bool
	StateRoot       string
	OpenCodeKey     string // Snapshot of local config's opencodeGo.apiKey.
	Home            string
}
type judgeCredentialResult struct {
	Key      string
	Identity string // Process-local keyed fingerprint; never persist or log.
	Source   string
	// False for environment: the process cannot refresh its parent environment.
	Refreshable bool
}
type judgeCredentialResolver struct {
	fingerprintKey [32]byte
	managed        func(context.Context, string, string) (string, error)
	getenv         func(string) string
	readAuth       func(context.Context, string) (string, error)
}

func newJudgeCredentialResolver() (*judgeCredentialResolver, error) {
	r := &judgeCredentialResolver{managed: judgekeys.GetContext, getenv: os.Getenv, readAuth: readJudgeOpenCodeAuth}
	if _, err := rand.Read(r.fingerprintKey[:]); err != nil {
		return nil, errJudgeCredential
	}
	return r, nil
}

// resolve returns a secret only for a validated effective destination matching
// the global destination. Call again at every boundary and compare Identity.
func (r *judgeCredentialResolver) resolve(ctx context.Context, in judgeCredentialInput) (judgeCredentialResult, error) {
	fail := func() (judgeCredentialResult, error) { return judgeCredentialResult{}, errJudgeCredential }
	if ctx == nil || ctx.Err() != nil || !in.BindingVerified {
		return fail()
	}
	global := in.Settings
	if global.Validate() != nil {
		return fail()
	}
	effective, err := global.Effective(in.ProjectID)
	if err != nil || !effective.Enabled || effective.BaseURL == "" || effective.Preset != global.Preset || effective.BaseURL != global.BaseURL {
		return fail()
	}
	b := in.Binding
	if b.Ref != "" && (b.Preset != effective.Preset || b.BaseURL != effective.BaseURL) {
		return fail()
	}
	if b.Ref == "" && (b.Preset != "" || b.BaseURL != "") {
		return fail()
	}
	var key, source, sourceID string
	refreshable := true
	switch {
	case b.Ref != "":
		if r.managed == nil || !filepath.IsAbs(in.StateRoot) {
			return fail()
		}
		key, err = r.managed(ctx, filepath.Join(in.StateRoot, "local"), b.Ref)
		source = "managed"
	case effective.Preset == "opencodeGo" && effective.BaseURL == state.JudgeOpenCodeGoURL:
		switch {
		case strings.TrimSpace(in.OpenCodeKey) != "":
			key = strings.TrimSpace(in.OpenCodeKey)
			source = "config"
		default:
			if r.getenv != nil {
				key = strings.TrimSpace(r.getenv("OPENCODE_API_KEY"))
			}
			if key != "" {
				source = "environment"
				refreshable = false
			} else {
				if r.readAuth == nil || !filepath.IsAbs(in.Home) {
					return fail()
				}
				sourceID = filepath.Join(in.Home, ".local", "share", "opencode", "auth.json")
				key, err = r.readAuth(ctx, sourceID)
				source = "auth-file"
			}
		}
	default:
		return fail()
	}
	if err != nil || ctx.Err() != nil || key == "" || len(key) > 4096 || strings.ContainsAny(key, "\x00\r\n") {
		return fail()
	}
	mac := hmac.New(sha256.New, r.fingerprintKey[:])
	for _, v := range []string{source, sourceID, effective.Preset, effective.BaseURL, b.Ref, key} {
		mac.Write([]byte{0})
		mac.Write([]byte(v))
	}
	return judgeCredentialResult{Key: key, Identity: hex.EncodeToString(mac.Sum(nil)), Source: source, Refreshable: refreshable}, nil
}

// Read twice through no-follow descriptors; instability or ambiguity fails closed.
func readJudgeOpenCodeAuth(ctx context.Context, path string) (string, error) {
	read := func() ([]byte, os.FileInfo, error) {
		if ctx.Err() != nil {
			return nil, nil, errJudgeCredential
		}
		fd, err := unix.Open(path, unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
		if err != nil {
			return nil, nil, errJudgeCredential
		}
		f := os.NewFile(uintptr(fd), "auth")
		defer f.Close()
		info, err := f.Stat()
		if err != nil || !info.Mode().IsRegular() {
			return nil, nil, errJudgeCredential
		}
		data, err := io.ReadAll(io.LimitReader(f, 1<<20+1))
		if err != nil || len(data) > 1<<20 {
			return nil, nil, errJudgeCredential
		}
		after, err := f.Stat()
		if err != nil || !os.SameFile(info, after) || info.Size() != after.Size() || !info.ModTime().Equal(after.ModTime()) {
			return nil, nil, errJudgeCredential
		}
		return data, after, nil
	}
	a, ai, err := read()
	if err != nil {
		return "", errJudgeCredential
	}
	b, bi, err := read()
	if err != nil || !os.SameFile(ai, bi) || ai.Size() != bi.Size() || !ai.ModTime().Equal(bi.ModTime()) || !hmac.Equal(a, b) || ctx.Err() != nil {
		return "", errJudgeCredential
	}
	var doc map[string]json.RawMessage
	if !judgeCredentialJSONUnique(a) || json.Unmarshal(a, &doc) != nil {
		return "", errJudgeCredential
	}
	var item struct {
		Key string `json:"key"`
	}
	if json.Unmarshal(doc["opencode-go"], &item) != nil {
		return "", errJudgeCredential
	}
	return strings.TrimSpace(item.Key), nil
}

// Reject duplicate object fields, including inside the provider record.
func judgeCredentialJSONUnique(data []byte) bool {
	d := json.NewDecoder(bytes.NewReader(data))
	var scan func() error
	scan = func() error {
		t, err := d.Token()
		if err != nil {
			return err
		}
		delim, ok := t.(json.Delim)
		if !ok {
			return nil
		}
		switch delim {
		case '{':
			seen := map[string]bool{}
			for d.More() {
				t, err := d.Token()
				if err != nil {
					return err
				}
				k, ok := t.(string)
				if !ok || seen[k] {
					return errJudgeCredential
				}
				seen[k] = true
				if err := scan(); err != nil {
					return err
				}
			}
		case '[':
			for d.More() {
				if err := scan(); err != nil {
					return err
				}
			}
		default:
			return errJudgeCredential
		}
		_, err = d.Token()
		return err
	}
	if scan() != nil {
		return false
	}
	_, err := d.Token()
	return errors.Is(err, io.EOF)
}
