package webhook

import (
	"reflect"
	"testing"
)

func TestLinuxSecretLookupCommand(t *testing.T) {
	name, args := secretLookupCommand("custom")
	if name != "secret-tool" || !reflect.DeepEqual(args, []string{"lookup", "service", "custom"}) {
		t.Fatalf("command = %q %v", name, args)
	}
}
