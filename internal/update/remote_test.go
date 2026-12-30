package update

import (
	"errors"
	"os"
	"testing"
	"time"

	"github.com/3arc-dev/shiori/internal/domain"
	"github.com/3arc-dev/shiori/internal/state"
)

func TestHostGrantBoundToRegistration(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("SHIORI_STATE_DIR", t.TempDir())
	i, err := paths()
	if err != nil {
		t.Fatal(err)
	}
	if err = os.MkdirAll(i.dir, 0700); err != nil {
		t.Fatal(err)
	}
	store, err := state.Open(i.root)
	if err != nil {
		t.Fatal(err)
	}
	device := state.RemoteDevice{ID: "phone", CreatedAt: time.Now(), TokenHash: "test-registration", Scope: domain.RemoteFull}
	save := func() {
		t.Helper()
		if err := store.SaveRemoteDevices([]state.RemoteDevice{device}); err != nil {
			t.Fatal(err)
		}
	}
	save()
	a := authority{Device: device.ID, Binding: registration(device)}
	if i.authorized(a) {
		t.Fatal("existing Full device gained access")
	}
	if err = i.save("grants", map[string]string{device.ID: a.Binding}); err != nil {
		t.Fatal(err)
	}
	if !i.authorized(a) {
		t.Fatal("explicit grant rejected")
	}
	id, _ := domain.NewID()
	if _, err := Remote(t.Context(), device.ID, Request{Action: "recover", RequestID: id}); !errors.Is(err, usage) {
		t.Fatal("remote recovery", err)
	}
	if err = i.save("receipt", receipt{Root: i.root}); err != nil {
		t.Fatal(err)
	}
	device.Scope = domain.RemoteExecute
	save()
	if i.authorized(a) {
		t.Fatal("scope reduction ignored")
	}
	if err = ForgetGrant(i.root, device.ID); err != nil {
		t.Fatal(err)
	}
	device.Scope = domain.RemoteFull
	save()
	if i.authorized(a) {
		t.Fatal("forgotten grant was reused")
	}
	if err = i.save("grants", map[string]string{device.ID: a.Binding}); err != nil {
		t.Fatal(err)
	}
	device.TokenHash = "replacement"
	save()
	if i.authorized(a) {
		t.Fatal("re-pairing inherited old access")
	}
}
