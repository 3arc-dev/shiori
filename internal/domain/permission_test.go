package domain

import "testing"

func TestValidModeAcceptsAllKnownValues(t *testing.T) {
	for _, mode := range []string{"ask", "read_only", "allow_all", "inherit",
		"agy_plan", "agy_accept_edits", "agy_auto", "agy_turbo",
		"sandbox_read_only", "sandbox_workspace_write", "sandbox_danger_full_access", "tools_read_only",
		"claude_plan", "claude_accept_edits", "claude_auto", "claude_dont_ask", "claude_bypass",
		"cursor_ask", "cursor_plan", "cursor_sandbox", "cursor_force"} {
		if !ValidMode(mode) {
			t.Fatalf("ValidMode(%q) = false", mode)
		}
	}
	for _, mode := range []string{"", "nope", "read-only", "INHERIT"} {
		if ValidMode(mode) {
			t.Fatalf("ValidMode(%q) = true", mode)
		}
	}
}

func TestValidModeForProvider(t *testing.T) {
	tests := []struct {
		provider string
		mode     string
		want     bool
	}{
		{"agy", "inherit", true},
		{"agy", "agy_plan", true},
		{"agy", "agy_accept_edits", true},
		{"agy", "agy_auto", true},
		{"agy", "allow_all", true},
		{"agy", "agy_turbo", true},
		{"agy", "ask", true},
		{"agy", "read_only", true},
		{"agy", "sandbox_read_only", false},
		{"agy", "tools_read_only", false},
		{"agy", "claude_plan", false},
		{"agy", "nope", false},

		{"codex", "inherit", true},
		{"codex", "sandbox_read_only", true},
		{"codex", "sandbox_workspace_write", true},
		{"codex", "sandbox_danger_full_access", true},
		{"codex", "ask", true},
		{"codex", "read_only", true},
		{"codex", "allow_all", true},
		{"codex", "agy_plan", false},
		{"codex", "tools_read_only", false},
		{"codex", "nope", false},

		{"pi", "inherit", true},
		{"pi", "tools_read_only", true},
		{"pi", "ask", true},
		{"pi", "read_only", true},
		{"pi", "allow_all", true},
		{"pi", "agy_plan", false},
		{"pi", "sandbox_read_only", false},
		{"pi", "sandbox_danger_full_access", false},
		{"pi", "nope", false},

		{"claude", "inherit", true},
		{"claude", "claude_plan", true},
		{"claude", "claude_accept_edits", true},
		{"claude", "claude_auto", true},
		{"claude", "claude_dont_ask", true},
		{"claude", "claude_bypass", true},
		{"claude", "ask", true},
		{"claude", "read_only", true},
		{"claude", "allow_all", true},
		{"claude", "agy_auto", false},
		{"claude", "cursor_ask", false},
		{"claude", "sandbox_read_only", false},

		{"cursor", "inherit", true},
		{"cursor", "cursor_ask", true},
		{"cursor", "cursor_plan", true},
		{"cursor", "cursor_sandbox", true},
		{"cursor", "cursor_force", true},
		{"cursor", "ask", true},
		{"cursor", "read_only", true},
		{"cursor", "allow_all", true},
		{"cursor", "agy_turbo", false},
		{"cursor", "claude_plan", false},
		{"cursor", "sandbox_read_only", false},

		{"", "inherit", true},
		{"", "ask", true},
		{"", "read_only", true},
		{"", "allow_all", true},
		{"", "agy_plan", false},
		{"", "sandbox_read_only", false},
		{"", "tools_read_only", false},
		{"", "nope", false},
	}
	for _, test := range tests {
		if got := ValidModeForProvider(test.provider, test.mode); got != test.want {
			t.Fatalf("ValidModeForProvider(%q, %q) = %v want %v", test.provider, test.mode, got, test.want)
		}
	}
}

func TestDefaultPermissionMode(t *testing.T) {
	tests := map[string]string{
		"agy":    "inherit",
		"codex":  "inherit",
		"pi":     "inherit",
		"claude": "inherit",
		"cursor": "inherit",
		"":       "inherit",
	}
	for provider, want := range tests {
		if got := DefaultPermissionMode(provider); got != want {
			t.Fatalf("DefaultPermissionMode(%q) = %q want %q", provider, got, want)
		}
	}
}

func TestEffectivePermissionMode(t *testing.T) {
	tests := []struct {
		provider string
		mode     string
		want     string
	}{
		{"agy", "inherit", "inherit"},
		{"agy", "agy_plan", "agy_plan"},
		{"agy", "agy_accept_edits", "agy_accept_edits"},
		{"agy", "agy_auto", "agy_auto"},
		{"agy", "allow_all", "allow_all"},
		{"agy", "agy_turbo", "agy_turbo"},
		{"agy", "ask", "inherit"},
		{"agy", "read_only", "inherit"},
		{"agy", "sandbox_read_only", "inherit"},
		{"agy", "", "inherit"},

		{"codex", "inherit", "inherit"},
		{"codex", "sandbox_read_only", "sandbox_read_only"},
		{"codex", "sandbox_workspace_write", "sandbox_workspace_write"},
		{"codex", "sandbox_danger_full_access", "sandbox_danger_full_access"},
		{"codex", "ask", "inherit"},
		{"codex", "read_only", "inherit"},
		{"codex", "allow_all", "inherit"},
		{"codex", "", "inherit"},
		{"codex", "tools_read_only", "inherit"},
		{"codex", "nope", "inherit"},

		{"pi", "inherit", "inherit"},
		{"pi", "tools_read_only", "tools_read_only"},
		{"pi", "ask", "inherit"},
		{"pi", "read_only", "inherit"},
		{"pi", "allow_all", "inherit"},
		{"pi", "", "inherit"},
		{"pi", "sandbox_read_only", "inherit"},
		{"pi", "nope", "inherit"},

		{"claude", "inherit", "inherit"},
		{"claude", "claude_plan", "claude_plan"},
		{"claude", "claude_bypass", "claude_bypass"},
		{"claude", "read_only", "inherit"},
		{"claude", "cursor_ask", "inherit"},

		{"cursor", "inherit", "inherit"},
		{"cursor", "cursor_ask", "cursor_ask"},
		{"cursor", "cursor_sandbox", "cursor_sandbox"},
		{"cursor", "cursor_force", "cursor_force"},
		{"cursor", "allow_all", "inherit"},
		{"cursor", "claude_plan", "inherit"},
	}
	for _, test := range tests {
		if got := EffectivePermissionMode(test.provider, test.mode); got != test.want {
			t.Fatalf("EffectivePermissionMode(%q, %q) = %q want %q", test.provider, test.mode, got, test.want)
		}
	}
}

func TestAgyACPLaunchProfile(t *testing.T) {
	tests := []struct {
		mode string
		want string
	}{
		{"inherit", "standard"},
		{"agy_plan", "standard"},
		{"agy_accept_edits", "standard"},
		{"agy_auto", "standard"},
		{"ask", "standard"},
		{"read_only", "standard"},
		{"allow_all", "allow_all"},
		{"agy_turbo", "agy_turbo"},
	}
	for _, tc := range tests {
		if got := AgyACPLaunchProfile(tc.mode); got != tc.want {
			t.Fatalf("AgyACPLaunchProfile(%q) = %q, want %q", tc.mode, got, tc.want)
		}
	}
}

func TestHandoffPermissionModeSameProviderKeepsValidValues(t *testing.T) {
	tests := []struct {
		provider string
		mode     string
		want     string
	}{
		{"agy", "inherit", "inherit"},
		{"agy", "agy_plan", "agy_plan"},
		{"agy", "agy_accept_edits", "agy_accept_edits"},
		{"agy", "agy_auto", "agy_auto"},
		{"agy", "allow_all", "allow_all"},
		{"agy", "agy_turbo", "agy_turbo"},
		{"agy", "ask", "ask"},
		{"agy", "read_only", "read_only"},
		{"agy", "sandbox_read_only", "inherit"},
		{"agy", "", "inherit"},
		{"codex", "inherit", "inherit"},
		{"codex", "sandbox_read_only", "sandbox_read_only"},
		{"codex", "sandbox_workspace_write", "sandbox_workspace_write"},
		{"codex", "sandbox_danger_full_access", "sandbox_danger_full_access"},
		{"codex", "read_only", "read_only"},
		{"codex", "tools_read_only", "inherit"},
		{"codex", "", "inherit"},
		{"pi", "tools_read_only", "tools_read_only"},
		{"pi", "read_only", "read_only"},
		{"pi", "sandbox_read_only", "inherit"},
	}
	for _, test := range tests {
		if got := HandoffPermissionMode(test.mode, test.provider, test.provider); got != test.want {
			t.Fatalf("HandoffPermissionMode(%q, %q, %q) = %q want %q",
				test.mode, test.provider, test.provider, got, test.want)
		}
	}
}

func TestHandoffPermissionModeCrossProvider(t *testing.T) {
	tests := []struct {
		parent string
		from   string
		to     string
		want   string
	}{
		// 読み取り専用・計画モードどうしは先の読み取り専用へ。
		{"agy_plan", "agy", "codex", "sandbox_read_only"},
		{"agy_plan", "agy", "pi", "tools_read_only"},
		{"agy_plan", "agy", "claude", "claude_plan"},
		{"agy_plan", "agy", "cursor", "cursor_ask"},
		{"sandbox_read_only", "codex", "agy", "agy_plan"},
		{"sandbox_read_only", "codex", "pi", "tools_read_only"},
		{"tools_read_only", "pi", "agy", "agy_plan"},
		{"tools_read_only", "pi", "codex", "sandbox_read_only"},
		{"claude_plan", "claude", "agy", "agy_plan"},
		{"claude_plan", "claude", "codex", "sandbox_read_only"},
		{"claude_plan", "claude", "cursor", "cursor_ask"},
		{"cursor_plan", "cursor", "agy", "agy_plan"},
		{"cursor_plan", "cursor", "claude", "claude_plan"},
		{"cursor_ask", "cursor", "agy", "agy_plan"},

		// 危険モード・自動許可モードは自動では写さない。
		{"agy_turbo", "agy", "codex", "inherit"},
		{"agy_turbo", "agy", "pi", "inherit"},
		{"agy_turbo", "agy", "claude", "inherit"},
		{"agy_turbo", "agy", "cursor", "inherit"},
		{"allow_all", "agy", "codex", "inherit"},
		{"allow_all", "agy", "pi", "inherit"},
		{"allow_all", "agy", "claude", "inherit"},
		{"allow_all", "agy", "cursor", "inherit"},
		{"sandbox_danger_full_access", "codex", "agy", "inherit"},
		{"sandbox_danger_full_access", "codex", "pi", "inherit"},
		{"claude_bypass", "claude", "agy", "inherit"},
		{"claude_bypass", "claude", "cursor", "inherit"},
		{"cursor_force", "cursor", "agy", "inherit"},
		{"cursor_force", "cursor", "claude", "inherit"},

		// それ以外（旧互換値・既定・自動編集等）は先の既定へ。
		{"inherit", "codex", "agy", "inherit"},
		{"inherit", "codex", "pi", "inherit"},
		{"inherit", "agy", "codex", "inherit"},
		{"agy_auto", "agy", "codex", "inherit"},
		{"agy_accept_edits", "agy", "claude", "inherit"},
		{"read_only", "agy", "codex", "inherit"},
		{"ask", "agy", "pi", "inherit"},
		{"sandbox_workspace_write", "codex", "agy", "inherit"},
		{"sandbox_workspace_write", "codex", "pi", "inherit"},
		{"read_only", "codex", "agy", "inherit"},
		{"read_only", "codex", "pi", "inherit"},
		{"allow_all", "codex", "agy", "inherit"},
		{"allow_all", "codex", "pi", "inherit"},
		{"inherit", "pi", "agy", "inherit"},
		{"inherit", "pi", "codex", "inherit"},
		{"", "pi", "agy", "inherit"},
		{"nope", "codex", "pi", "inherit"},
	}
	for _, test := range tests {
		if got := HandoffPermissionMode(test.parent, test.from, test.to); got != test.want {
			t.Fatalf("HandoffPermissionMode(%q, %q, %q) = %q want %q",
				test.parent, test.from, test.to, got, test.want)
		}
	}
}

func TestValidDefaultPermissionMode(t *testing.T) {
	valid := [][2]string{
		{"agy", "inherit"},
		{"agy", "agy_plan"},
		{"agy", "agy_accept_edits"},
		{"agy", "agy_auto"},
		{"agy", "allow_all"},
		{"codex", "inherit"},
		{"codex", "sandbox_read_only"},
		{"codex", "sandbox_workspace_write"},
		{"pi", "inherit"},
		{"pi", "tools_read_only"},
		{"claude", "inherit"},
		{"claude", "claude_plan"},
		{"claude", "claude_accept_edits"},
		{"claude", "claude_auto"},
		{"claude", "claude_dont_ask"},
		{"cursor", "inherit"},
		{"cursor", "cursor_ask"},
		{"cursor", "cursor_plan"},
		{"cursor", "cursor_sandbox"},
	}
	for _, tc := range valid {
		if !ValidDefaultPermissionMode(tc[0], tc[1]) {
			t.Fatalf("ValidDefaultPermissionMode(%q, %q) = false, want true", tc[0], tc[1])
		}
	}
	invalid := [][2]string{
		{"agy", "agy_turbo"},
		{"agy", "ask"},
		{"agy", "read_only"},
		{"agy", "sandbox_workspace_write"},
		{"codex", "sandbox_danger_full_access"},
		{"codex", "allow_all"},
		{"claude", "claude_bypass"},
		{"cursor", "cursor_force"},
		{"pi", "allow_all"},
		{"unknown", "inherit"},
		{"agy", ""},
	}
	for _, tc := range invalid {
		if ValidDefaultPermissionMode(tc[0], tc[1]) {
			t.Fatalf("ValidDefaultPermissionMode(%q, %q) = true, want false", tc[0], tc[1])
		}
	}
}

func TestHandoffPermissionModeWithDefault(t *testing.T) {
	tests := []struct {
		parent, from, to, fallback, want string
	}{
		// 親と別プロバイダの通常・書き込み可モードは既定値を使う。
		{"inherit", "codex", "agy", "allow_all", "allow_all"},
		{"sandbox_workspace_write", "codex", "agy", "allow_all", "allow_all"},
		{"sandbox_danger_full_access", "codex", "agy", "allow_all", "allow_all"},
		{"inherit", "codex", "agy", "agy_auto", "agy_auto"},
		{"inherit", "agy", "codex", "sandbox_workspace_write", "sandbox_workspace_write"},

		// 親が読み取り専用・プラン系なら既定値より優先して子の読み取り専用にする。
		{"sandbox_read_only", "codex", "agy", "allow_all", "agy_plan"},
		{"claude_plan", "claude", "agy", "allow_all", "agy_plan"},
		{"cursor_ask", "cursor", "agy", "allow_all", "agy_plan"},
		{"cursor_plan", "cursor", "agy", "allow_all", "agy_plan"},
		{"tools_read_only", "pi", "agy", "allow_all", "agy_plan"},
		{"agy_plan", "agy", "codex", "sandbox_workspace_write", "sandbox_read_only"},

		// 同一プロバイダでは親の有効なモードをそのまま引き継ぐ。
		{"inherit", "agy", "agy", "allow_all", "inherit"},
		{"agy_plan", "agy", "agy", "allow_all", "agy_plan"},
		{"agy_turbo", "agy", "agy", "allow_all", "agy_turbo"},
		{"", "agy", "agy", "allow_all", "allow_all"},

		// 危険モードや不正な既定値は無視して inherit に落とす。
		{"inherit", "codex", "agy", "agy_turbo", "inherit"},
		{"inherit", "agy", "codex", "sandbox_danger_full_access", "inherit"},
		{"inherit", "codex", "claude", "claude_bypass", "inherit"},
		{"inherit", "codex", "cursor", "cursor_force", "inherit"},
		{"inherit", "codex", "agy", "sandbox_workspace_write", "inherit"},
	}
	for _, tc := range tests {
		if got := HandoffPermissionModeWithDefault(tc.parent, tc.from, tc.to, tc.fallback); got != tc.want {
			t.Fatalf("HandoffPermissionModeWithDefault(%q, %q, %q, %q) = %q want %q",
				tc.parent, tc.from, tc.to, tc.fallback, got, tc.want)
		}
	}
}
