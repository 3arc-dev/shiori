package state

import (
	"errors"
	"testing"
)

func TestUpdateObserverOnlyAfterSuccessfulUpdate(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	calls := 0
	s.SetUpdateObserver(func() { calls++ })
	if err := s.Read(func(*Tx) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if err := s.Update(func(*Tx) error { return errors.New("failed") }); err == nil {
		t.Fatal("expected failure")
	}
	if calls != 0 {
		t.Fatalf("unexpected notifications: %d", calls)
	}
	if err := s.Update(func(*Tx) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if calls != 1 {
		t.Fatalf("notifications: %d", calls)
	}
	s.SetUpdateObserver(nil)
	if err := s.Update(func(*Tx) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if calls != 1 {
		t.Fatalf("observer was not removed: %d", calls)
	}
}
