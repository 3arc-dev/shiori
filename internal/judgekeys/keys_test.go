package judgekeys

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

type fakeKeychain struct {
	mu          sync.Mutex
	values      map[string]string
	unavailable bool
}

func (f *fakeKeychain) put(s, a, k string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.unavailable {
		return errUnavailable
	}
	id := s + ":" + a
	if _, ok := f.values[id]; ok {
		return errors.New("duplicate")
	}
	f.values[id] = k
	return nil
}
func (f *fakeKeychain) get(s, a string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	v, ok := f.values[s+":"+a]
	if !ok {
		return "", os.ErrNotExist
	}
	return v, nil
}
func (f *fakeKeychain) delete(s, a string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	id := s + ":" + a
	if _, ok := f.values[id]; !ok {
		return os.ErrNotExist
	}
	delete(f.values, id)
	return nil
}
func TestKeychainReferencesAreUniqueAndScoped(t *testing.T) {
	f := &fakeKeychain{values: map[string]string{}}
	s := store{f}
	root := t.TempDir()
	other := t.TempDir()
	a, err := s.put(root, "synthetic-one")
	if err != nil {
		t.Fatal(err)
	}
	b, err := s.put(root, "synthetic-two")
	if err != nil {
		t.Fatal(err)
	}
	if a == b || strings.Contains(a, "synthetic") {
		t.Fatal("reference is not opaque and unique")
	}
	if v, err := s.get(root, a); err != nil || v != "synthetic-one" {
		t.Fatalf("get: %q %v", v, err)
	}
	if _, err = s.get(other, a); err == nil {
		t.Fatal("cross-root read succeeded")
	}
	if err = s.delete(other, a); err == nil {
		t.Fatal("cross-root delete succeeded")
	}
	if err = s.delete(root, a); err != nil {
		t.Fatal(err)
	}
	if _, err = s.get(root, a); err == nil {
		t.Fatal("deleted key remains")
	}
	if v, err := s.get(root, b); err != nil || v != "synthetic-two" {
		t.Fatal("other key changed")
	}
}
func TestFileFallbackRejectsInsecurePaths(t *testing.T) {
	f := &fakeKeychain{unavailable: true}
	s := store{f}
	root := t.TempDir()
	ref, err := s.put(root, "synthetic")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "judge-keys", ref)
	other := t.TempDir()
	if err := os.Mkdir(filepath.Join(other, "judge-keys"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(other, "judge-keys", ref), []byte("synthetic"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.get(other, ref); err == nil {
		t.Fatal("copied reference accepted in another root")
	}
	if v, err := s.get(root, ref); err != nil || v != "synthetic" {
		t.Fatalf("get: %q %v", v, err)
	}
	if err = os.Chmod(path, 0644); err != nil {
		t.Fatal(err)
	}
	if _, err = s.get(root, ref); err == nil {
		t.Fatal("accepted insecure file")
	}
	if err = s.delete(root, ref); err == nil {
		t.Fatal("deleted insecure file")
	}
	if err = os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err = os.Symlink(filepath.Join(root, "outside"), path); err != nil {
		t.Fatal(err)
	}
	if _, err = s.get(root, ref); err == nil {
		t.Fatal("followed symlink")
	}
	if err = s.delete(root, ref); err == nil {
		t.Fatal("deleted symlink")
	}
	if err = os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err = os.Chmod(filepath.Join(root, "judge-keys"), 0755); err != nil {
		t.Fatal(err)
	}
	if _, err = s.put(root, "synthetic"); err == nil {
		t.Fatal("accepted insecure directory")
	}
}
func TestFallbackDelete(t *testing.T) {
	s := store{&fakeKeychain{unavailable: true}}
	root := t.TempDir()
	ref, err := s.put(root, "synthetic")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.delete(root, ref); err != nil {
		t.Fatal(err)
	}
	if _, err := s.get(root, ref); err == nil {
		t.Fatal("deleted key remains")
	}
}

func TestRejectInvalidReferencesAndRootSymlink(t *testing.T) {
	s := store{&fakeKeychain{unavailable: true}}
	root := t.TempDir()
	for _, ref := range []string{"../outside", "f" + strings.Repeat("0", 63) + "G", "k" + strings.Repeat("A", 64)} {
		if _, err := s.get(root, ref); err == nil {
			t.Fatal("invalid ref accepted")
		}
	}
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(root, link); err != nil {
		t.Fatal(err)
	}
	if _, err := s.put(link, "synthetic"); err == nil {
		t.Fatal("root symlink accepted")
	}
}
