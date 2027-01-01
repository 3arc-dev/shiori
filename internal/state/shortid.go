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

func (tx *Tx) activeThreadIDSet() (map[string]bool, error) {
	seen := make(map[string]bool, len(tx.history))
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
	return seen, nil
}

func (tx *Tx) activeThreadIDs() ([]string, error) {
	seen, err := tx.activeThreadIDSet()
	if err != nil {
		return nil, err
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

// A lookup belongs to one detail read. Writes in the same transaction can
// change the active IDs before the next lookup.
type threadLookup struct {
	id       string
	active   map[string]bool
	prefixes map[string]string
}

// Only the longest shared prefix with the requested ID affects its short ID.
func (tx *Tx) shortID(lookup threadLookup) string {
	id := lookup.id
	if !lookup.active[id] {
		return ""
	}
	owner := tx.ownerOf(id)
	scoped := len(lookup.prefixes) != 0
	if scoped && lookup.prefixes[owner] == "" {
		return id
	}
	lower := strings.ToLower(id)
	length := min(domain.MinShortIDLength, len(lower))
	for other := range lookup.active {
		if length == len(lower) {
			break
		}
		if other == id || (scoped && tx.ownerOf(other) != owner) {
			continue
		}
		for length < len(lower) && length <= len(other) && strings.EqualFold(other[:length], lower[:length]) {
			length++
		}
	}
	return lower[:length]
}

func (tx *Tx) ResolveThreadID(ref string) (string, error) {
	lookup, err := tx.lookupThread(ref)
	return lookup.id, err
}

// Unqualified references still need to identify a unique session globally.
func (tx *Tx) lookupThread(ref string) (threadLookup, error) {
	prefix, normalized := domain.SplitThreadRef(ref)
	if !domain.ValidID(normalized) {
		return threadLookup{}, domain.Invalid("Specify a valid session ID")
	}
	ids, err := tx.activeThreadIDSet()
	if err != nil {
		return threadLookup{}, err
	}
	lookup := threadLookup{active: ids}
	var owner string
	if prefix != "" {
		lookup.prefixes = tx.store.uniquePrefixes()
		for machine, value := range lookup.prefixes {
			if value == prefix {
				owner = machine
			}
		}
		if owner == "" {
			return threadLookup{}, domain.Invalid("Unknown or conflicting machine prefix")
		}
	}
	if ids[normalized] && (owner == "" || tx.ownerOf(normalized) == owner) {
		lookup.id = normalized
		return lookup, nil
	}
	ciExactMatches := []string{}
	matches := []string{}
	for id := range ids {
		if len(id) < len(normalized) || !strings.EqualFold(id[:len(normalized)], normalized) {
			continue
		}
		if owner != "" && tx.ownerOf(id) != owner {
			continue
		}
		if len(id) == len(normalized) {
			ciExactMatches = append(ciExactMatches, id)
		}
		matches = append(matches, id)
	}
	if len(ciExactMatches) == 1 {
		lookup.id = ciExactMatches[0]
		return lookup, nil
	}
	switch len(matches) {
	case 0:
		return threadLookup{}, domain.ErrNotFound
	case 1:
		lookup.id = matches[0]
		return lookup, nil
	default:
		sort.Strings(matches)
		if lookup.prefixes == nil {
			lookup.prefixes = tx.store.uniquePrefixes()
		}
		const maxCandidates = 5
		parts := make([]string, 0, min(len(matches), maxCandidates))
		for i, id := range matches {
			if i >= maxCandidates {
				break
			}
			lookup.id = id
			label := lookup.prefixes[tx.ownerOf(id)] + "#:" + tx.shortID(lookup)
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
		return threadLookup{}, domain.Invalid(message)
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
