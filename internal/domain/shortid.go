package domain

import (
	"sort"
	"strings"
)

const MinShortIDLength = 2

func ValidMachinePrefix(s string) bool {
	return len(s) >= 1 && len(s) <= 2 && strings.IndexFunc(s, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9')
	}) == -1
}

func DefaultMachinePrefix(name string) string {
	for _, r := range name {
		if ValidMachinePrefix(string(r)) {
			return strings.ToLower(string(r))
		}
	}
	return ""
}

// SplitThreadRef keeps the owner qualifier separate until the store resolves it.
func SplitThreadRef(ref string) (string, string) {
	s := strings.TrimSpace(ref)
	if owner, id, ok := strings.Cut(s, "#:"); ok && (owner == "" || ValidMachinePrefix(owner)) {
		return strings.ToLower(owner), id
	}
	return "", strings.TrimPrefix(s, "#")
}

// NormalizeThreadRef returns the ID component for comparison only.
func NormalizeThreadRef(ref string) string {
	_, id := SplitThreadRef(ref)
	return id
}

// ValidThreadRef reports whether ref is a valid full thread ID or short prefix reference.
func ValidThreadRef(ref string) bool {
	normalized := NormalizeThreadRef(ref)
	return normalized != "" && ValidID(normalized)
}

// ShortIDs computes the shortest unique case-insensitive prefix (at least
// MinShortIDLength characters, clamped to len(id)) for each ID in ids.
func ShortIDs(ids []string) map[string]string {
	result := make(map[string]string, len(ids))
	if len(ids) == 0 {
		return result
	}
	type entry struct {
		id    string
		lower string
	}
	seen := make(map[string]bool, len(ids))
	entries := make([]entry, 0, len(ids))
	for _, id := range ids {
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		entries = append(entries, entry{id: id, lower: strings.ToLower(id)})
	}
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].lower == entries[j].lower {
			return entries[i].id < entries[j].id
		}
		return entries[i].lower < entries[j].lower
	})
	for i, e := range entries {
		maxLCP := 0
		if i > 0 {
			if n := commonPrefixLen(e.lower, entries[i-1].lower); n > maxLCP {
				maxLCP = n
			}
		}
		if i+1 < len(entries) {
			if n := commonPrefixLen(e.lower, entries[i+1].lower); n > maxLCP {
				maxLCP = n
			}
		}
		length := maxLCP + 1
		if length < MinShortIDLength {
			length = MinShortIDLength
		}
		if length > len(e.lower) {
			length = len(e.lower)
		}
		result[e.id] = e.lower[:length]
	}
	return result
}

func commonPrefixLen(a, b string) int {
	n := len(a)
	if len(b) < n {
		n = len(b)
	}
	i := 0
	for i < n && a[i] == b[i] {
		i++
	}
	return i
}
