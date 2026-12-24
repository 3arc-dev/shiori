package main

import (
	"testing"

	"github.com/3arc-dev/shiori/internal/remote"
)

func TestDeviceRefreshPreservesOnlyUnchangedControls(t *testing.T) {
	old := peerDevice{ID: "peer", Scope: "full"}
	next := old
	next.LastSeenAt = "2026-01-02T00:00:00Z"
	next.Delivery = &remote.HistoryDelivery{Active: 1}
	if !sameDeviceControls(old, next) || old.detail() == next.detail() || deliveryText(old.Delivery) == deliveryText(next.Delivery) {
		t.Fatal("activity must refresh labels without replacing the scope selector")
	}
	next.Scope = "read-only"
	if sameDeviceControls(old, next) {
		t.Fatal("scope change must replace the selector and its confirmation")
	}
}
