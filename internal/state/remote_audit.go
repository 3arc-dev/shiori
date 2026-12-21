package state

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/3arc-dev/shiori/internal/domain"
)

type RemoteAuditRecord struct {
	Scope      domain.RemoteScope `json:"scope,omitempty"`
	At         time.Time          `json:"at"`
	DeviceID   string             `json:"deviceId"`
	Method     string             `json:"method"`
	ThreadID   string             `json:"threadId,omitempty"`
	TurnID     string             `json:"turnId,omitempty"`
	ResultCode string             `json:"resultCode"`
}

type RemoteAudit struct {
	Path string
	mu   sync.Mutex
}

func (a *RemoteAudit) Append(record RemoteAuditRecord) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if err := os.MkdirAll(filepath.Dir(a.Path), 0700); err != nil {
		return err
	}
	f, err := os.OpenFile(a.Path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	err = json.NewEncoder(f).Encode(record)
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	return err
}

func (s *Store) RemoteAudit() *RemoteAudit {
	return &RemoteAudit{Path: filepath.Join(s.root, "events", "remote-audit.jsonl")}
}
