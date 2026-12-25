package app

import (
	"github.com/3arc-dev/shiori/internal/domain"
	"testing"
)

func TestLifecycleApprovalSupersessionAndReverseManual(t *testing.T) {
	l, _, old := lifecycleFixture(t)
	if err := l.cancel(old, 1); err != nil {
		t.Fatal(err)
	}
	next, _ := domain.NewID()
	other, _ := domain.NewID()
	if err := l.reserveManual(other, "other", 3); err != nil {
		t.Fatal(err)
	}
	if err := l.reserveManual(next, "private-provider-reference", 2); err != nil {
		t.Fatal(err)
	}
	if err := l.allow(old, 1, true, false, func() bool { return true }, func() error { t.Fatal("stale send"); return nil }); err == nil {
		t.Fatal("old request allowed")
	}
	if err := l.allow(other, 3, true, false, func() bool { return true }, func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	if err := l.allow(next, 2, true, false, func() bool { return true }, func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	if err := l.completed("private-provider-reference"); err != nil {
		t.Fatal(err)
	}
	if lifecycleProgress(t, l, next).State != "completed" {
		t.Fatal("wrong completion")
	}
	if err := l.completed("private-provider-reference"); err == nil {
		t.Fatal("duplicate accepted")
	}
	another, _ := domain.NewID()
	if err := l.reserveManual(another, "private-provider-reference", 4); err == nil {
		t.Fatal("sent reference reused")
	}
}
func TestLifecycleApprovalPublicModel(t *testing.T) {
	if domain.PublicApprovalModel("gpt-4.1-mini") != "gpt-4.1-mini" || domain.PublicApprovalModel("private-key-value") != "redacted" {
		t.Fatal("unsafe model projection")
	}
}
