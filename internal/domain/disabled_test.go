package domain

import "testing"

// 既定（SHIORI_DISABLED_PROVIDERS 未設定）では無効化なし。
func TestDisabledProvidersDefault(t *testing.T) {
	for _, provider := range []string{"codex", "pi", "agy", "claude", "cursor", ""} {
		if ProviderDisabled(provider) {
			t.Fatalf("%q must not be disabled by default", provider)
		}
	}
}

// 無効化リストに入れたプロバイダだけが拒否される。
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
	if err == nil || err.Error() != "agy \u306f\u73fe\u5728\u7121\u52b9\u5316\u3055\u308c\u3066\u3044\u307e\u3059" {
		t.Fatalf("bad disabled error: %v", err)
	}
}
