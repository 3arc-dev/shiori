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

// MachinePrefixes reads only the identity fields of active registrations.
// A sync status belongs to one grant, never to a reusable target name.
func (s *Store) MachinePrefixes() (map[string]string, error) {
	var config struct {
		Remote struct {
			Enabled       bool
			MachinePrefix string
		}
	}
	if err := readJSON(filepath.Join(s.root, "local", "config.json"), &config, false); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	dir := filepath.Join(s.root, "local", "targets")
	entries, err := os.ReadDir(dir)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	prefixes := map[string]string{}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		var t struct {
			Version                                               int
			MachineID, MachinePrefix, MachineName, Name, DeviceID string
		}
		if err := readJSON(filepath.Join(dir, entry.Name()), &t, false); err != nil {
			return nil, err
		}
		if t.Version != 2 {
			continue
		}
		if !domain.ValidMachineID(t.MachineID) || t.MachineID == s.machine || entry.Name() != t.Name+".json" {
			return nil, domain.Invalid("Invalid machine registration")
		}
		status, err := s.ReadSyncStatus(t.DeviceID, t.Name, t.MachineID)
		if err != nil {
			return nil, err
		}
		prefix := t.MachinePrefix
		if status.MachinePrefix != "" {
			prefix = status.MachinePrefix
		} else if prefix == "" {
			// Pre-prefix registrations have an immutable pairing name.
			prefix = domain.DefaultMachinePrefix(t.MachineName)
		}
		if domain.ValidMachinePrefix(prefix) {
			prefix = strings.ToLower(prefix)
		}
		if previous, ok := prefixes[t.MachineID]; ok && previous != prefix {
			prefix = ""
		}
		prefixes[t.MachineID] = prefix
	}
	if config.Remote.Enabled || len(prefixes) > 0 {
		prefix := config.Remote.MachinePrefix
		if domain.ValidMachinePrefix(prefix) {
			prefix = strings.ToLower(prefix)
		}
		prefixes[s.machine] = prefix
	}
	return prefixes, nil
}

func (s *Store) uniquePrefixes() map[string]string {
	prefixes, err := s.MachinePrefixes()
	if err != nil {
		return nil
	}
	counts := map[string]int{}
	for _, prefix := range prefixes {
		counts[prefix]++
	}
	for owner, prefix := range prefixes {
		if !domain.ValidMachinePrefix(prefix) || counts[prefix] != 1 {
			prefixes[owner] = ""
		}
	}
	return prefixes
}

func (tx *Tx) ownerOf(id string) string {
	if owner := tx.history[id].thread.OwnerMachineID; owner != "" {
		return owner
	}
	return tx.store.machine
}

func (tx *Tx) shortIDs(ids []string, prefixes map[string]string) map[string]string {
	if len(prefixes) == 0 {
		return domain.ShortIDs(ids)
	}
	shorts := map[string]string{}
	groups := map[string][]string{}
	for _, id := range ids {
		owner := tx.ownerOf(id)
		if prefixes[owner] == "" {
			// Unknown or conflicting owners must not produce an ambiguous copy target.
			shorts[id] = id
			continue
		}
		groups[owner] = append(groups[owner], id)
	}
	for _, group := range groups {
		for id, short := range domain.ShortIDs(group) {
			shorts[id] = short
		}
	}
	return shorts
}

func (tx *Tx) ShortIDs() (map[string]string, error) {
	ids, err := tx.activeThreadIDs()
	if err != nil {
		return nil, err
	}
	return tx.shortIDs(ids, tx.store.uniquePrefixes()), nil
}

// Unqualified references still need to identify a unique session globally.
func (tx *Tx) ResolveThreadID(ref string) (string, error) {
	prefix, normalized := domain.SplitThreadRef(ref)
	if !domain.ValidID(normalized) {
		return "", domain.Invalid("Specify a valid session ID")
	}
	ids, err := tx.activeThreadIDs()
	if err != nil {
		return "", err
	}
	if prefix != "" {
		var owner string
		for machine, value := range tx.store.uniquePrefixes() {
			if value == prefix {
				owner = machine
			}
		}
		if owner == "" {
			return "", domain.Invalid("Unknown or conflicting machine prefix")
		}
		filtered := ids[:0]
		for _, id := range ids {
			if tx.ownerOf(id) == owner {
				filtered = append(filtered, id)
			}
		}
		ids = filtered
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
		prefixes := tx.store.uniquePrefixes()
		shorts := tx.shortIDs(ids, prefixes)
		const maxCandidates = 5
		parts := make([]string, 0, min(len(matches), maxCandidates))
		for i, id := range matches {
			if i >= maxCandidates {
				break
			}
			label := prefixes[tx.ownerOf(id)] + "#:" + shorts[id]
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
