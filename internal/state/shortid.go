package state

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/3arc-dev/shiori/internal/domain"
)

func (tx *Tx) activeThreadIDs() ([]string, error) {
	seen := map[string]bool{}
	for id, h := range tx.history {
		if !h.deleted && h.thread.ID != "" {
			seen[id] = true
		}
	}
	entries, err := os.ReadDir(filepath.Dir(tx.localFile("x")))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	for _, entry := range entries {
		id := strings.TrimSuffix(entry.Name(), ".json")
		if id != entry.Name() && domain.ValidID(id) && !tx.history[id].deleted {
			seen[id] = true
		}
	}
	ids := make([]string, 0, len(seen))
	for id := range seen {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids, nil
}

// ShortIDs returns the shortest unique prefix (minimum 2 characters) for every
// non-deleted thread, including archived and read-only threads.
func (tx *Tx) ShortIDs() (map[string]string, error) {
	ids, err := tx.activeThreadIDs()
	if err != nil {
		return nil, err
	}
	return domain.ShortIDs(ids), nil
}

// ResolveThreadID resolves a full thread ID or unique short prefix (optionally
// prefixed with '#') against all non-deleted threads (including archived ones).
func (tx *Tx) ResolveThreadID(ref string) (string, error) {
	normalized := domain.NormalizeThreadRef(ref)
	if !domain.ValidID(normalized) {
		return "", domain.Invalid("Specify a valid session ID")
	}
	ids, err := tx.activeThreadIDs()
	if err != nil {
		return "", err
	}
	lower := strings.ToLower(normalized)
	ciExactMatches := []string{}
	matches := []string{}
	for _, id := range ids {
		if id == normalized {
			return id, nil
		}
		lowerID := strings.ToLower(id)
		if lowerID == lower {
			ciExactMatches = append(ciExactMatches, id)
		}
		if strings.HasPrefix(lowerID, lower) {
			matches = append(matches, id)
		}
	}
	if len(ciExactMatches) == 1 {
		return ciExactMatches[0], nil
	}
	switch len(matches) {
	case 0:
		return "", domain.ErrNotFound
	case 1:
		return matches[0], nil
	default:
		shorts := domain.ShortIDs(ids)
		const maxCandidates = 5
		parts := make([]string, 0, min(len(matches), maxCandidates))
		for i, id := range matches {
			if i >= maxCandidates {
				break
			}
			label := shorts[id]
			if title := tx.threadTitleSummary(id); title != "" {
				parts = append(parts, fmt.Sprintf("%s (%s)", label, title))
			} else {
				parts = append(parts, label)
			}
		}
		message := fmt.Sprintf("Multiple sessions match session number %q: %s", normalized, strings.Join(parts, ", "))
		if len(matches) > maxCandidates {
			message += fmt.Sprintf(" and %d more", len(matches)-maxCandidates)
		}
		return "", domain.Invalid(message)
	}
}

func (tx *Tx) threadTitleSummary(id string) string {
	if h := tx.history[id]; h.thread.ID != "" && h.thread.Title != "" {
		return h.thread.Title
	}
	if local, err := tx.readLocal(id); err == nil && local != nil {
		return local.Metadata.Title
	}
	return ""
}
