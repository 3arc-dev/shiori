package remote

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"time"
)

type auditRecord struct {
	At         time.Time `json:"at"`
	DeviceID   string    `json:"deviceId"`
	Method     string    `json:"method"`
	ThreadID   string    `json:"threadId,omitempty"`
	TurnID     string    `json:"turnId,omitempty"`
	ResultCode string    `json:"resultCode"`
}

type Audit struct {
	Path string
	mu   sync.Mutex
}

func (a *Audit) append(record auditRecord) error {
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
