package webhook

import (
	"context"
	"errors"
	"reflect"
	"testing"
)

func TestLookupSecret(t *testing.T) {
	name, args := secretLookupCommand("shiori-webhook")
	got := lookupSecret(context.Background(), "", func(_ context.Context, command string, arguments ...string) ([]byte, error) {
		if command != name || !reflect.DeepEqual(arguments, args) {
			t.Fatalf("command = %q %v", command, arguments)
		}
		return []byte("token\n"), nil
	})
	if got != "token" {
		t.Fatalf("lookup returned %q", got)
	}
	got = lookupSecret(context.Background(), "custom", func(_ context.Context, _ string, _ ...string) ([]byte, error) { return nil, errors.New("not found") })
	if got != "" {
		t.Fatal("failed lookup returned a secret")
	}
}
