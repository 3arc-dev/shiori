package domain

import "testing"

func TestShortIDs(t *testing.T) {
	t.Run("empty", func(t *testing.T) {
		if got := ShortIDs(nil); len(got) != 0 {
			t.Fatalf("expected empty map, got %v", got)
		}
	})

	t.Run("single uses minimum 2 chars", func(t *testing.T) {
		id := "a3f9c120-1111-4111-8111-111111111111"
		got := ShortIDs([]string{id})
		if got[id] != "a3" {
			t.Fatalf("got %q, want %q", got[id], "a3")
		}
	})

	t.Run("collisions extend only colliding ids", func(t *testing.T) {
		ids := []string{
			"a3f9c120-1111-4111-8111-111111111111",
			"a3120000-1111-4111-8111-111111111111",
			"a3f9d000-1111-4111-8111-111111111111",
			"b1000000-1111-4111-8111-111111111111",
		}
		got := ShortIDs(ids)
		want := map[string]string{
			ids[0]: "a3f9c",
			ids[1]: "a31",
			ids[2]: "a3f9d",
			ids[3]: "b1",
		}
		for id, w := range want {
			if got[id] != w {
				t.Fatalf("ShortIDs[%s] = %q, want %q (all=%v)", id, got[id], w, got)
			}
		}
	})

	t.Run("prefix containment and case insensitivity", func(t *testing.T) {
		ids := []string{"ab", "abc", "AB1", "z"}
		got := ShortIDs(ids)
		if got["ab"] != "ab" || got["abc"] != "abc" || got["AB1"] != "ab1" || got["z"] != "z" {
			t.Fatalf("unexpected short IDs: %v", got)
		}
	})
}

func TestNormalizeAndValidThreadRef(t *testing.T) {
	if got := NormalizeThreadRef("  #a3f  "); got != "a3f" {
		t.Fatalf("got %q, want %q", got, "a3f")
	}
	if !ValidThreadRef("#a3") || !ValidThreadRef("A3F9") || !ValidThreadRef("a") {
		t.Fatalf("expected valid thread refs")
	}
	for _, bad := range []string{"", "   ", "#", "##a3", "../etc", "a3/b"} {
		if ValidThreadRef(bad) {
			t.Fatalf("expected invalid thread ref for %q", bad)
		}
	}
}
