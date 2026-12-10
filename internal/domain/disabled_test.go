package domain

import "testing"

// With SHIORI_DISABLED_PROVIDERS unset, all providers are enabled.
func TestDisabledProvidersDefault(t *testing.T) {
	for _, provider := range []string{"codex", "pi", "agy", "claude", "cursor", ""} {
		if ProviderDisabled(provider) {
			t.Fatalf("%q must not be disabled by default", provider)
		}
	}
}

// Reject only the providers on the disabled list.
func TestProviderDisabledSwitch(t *testing.T) {
	previous := DisabledProviders
	DisabledProviders = []string{"agy"}
	t.Cleanup(func() { DisabledProviders = previous })
	if !ProviderDisabled("agy") {
		t.Fatal("agy must be disabled while listed")
	}
	for _, provider := range []string{"codex", "pi", "claude", "cursor", ""} {
		if ProviderDisabled(provider) {
			t.Fatalf("%q must not be disabled", provider)
		}
	}
	err := ProviderDisabledError("agy")
	if err == nil || err.Error() != "agy is currently disabled" {
		t.Fatalf("bad disabled error: %v", err)
	}
}
