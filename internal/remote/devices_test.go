package remote

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func TestExchangeOnceAndRevoke(t *testing.T) {
	path := filepath.Join(t.TempDir(), "devices.json")
	d, err := OpenDevices(path)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	code, err := d.PairCode(now)
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	var mu sync.Mutex
	var device Device
	var token string
	count := 0
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			got, secret, err := d.Exchange(code, "test", now)
			if err == nil {
				mu.Lock()
				count++
				device, token = got, secret
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	if count != 1 {
		t.Fatalf("exchanges: %d", count)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(b, []byte(token)) || bytes.Contains(b, []byte(code)) {
		t.Fatal("plaintext secret persisted")
	}
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("permissions: %v %v", info, err)
	}
	d, err = OpenDevices(path)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel, ok := d.WaitContext(context.Background(), token)
	if !ok {
		t.Fatal("authentication failed")
	}
	defer cancel()
	if err := d.Revoke(device.ID); err != nil {
		t.Fatal(err)
	}
	select {
	case <-ctx.Done():
	default:
		t.Fatal("wait not canceled")
	}
	if _, ok := d.Authenticate(token); ok {
		t.Fatal("revoked token accepted")
	}
}

func TestPairCodeExpiry(t *testing.T) {
	d, err := OpenDevices(filepath.Join(t.TempDir(), "devices.json"))
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	code, err := d.PairCode(now)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := d.Exchange("wrong", "test", now); err != ErrPairing {
		t.Fatal(err)
	}
	if _, _, err := d.Exchange(code, "test", now.Add(3*time.Minute)); err != ErrPairing {
		t.Fatal(err)
	}
}
