package state

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/3arc-dev/shiori/internal/domain"
)

type MigrationReport struct {
	Threads     int      `json:"sessions"`
	Turns       int      `json:"turns"`
	Projects    int      `json:"projects"`
	Completions int      `json:"completions"`
	Stopped     int      `json:"stopped"`
	Notes       []string `json:"notes"`
}

type migrationData struct {
	report   MigrationReport
	projects []domain.Project
	threads  []domain.Thread
	assets   map[string][]byte
}

// Migrate validates a legacy backup and writes a separate Go state root.
// layout.json is the final marker. The backup is opened only for reading.
func Migrate(from, to string) (MigrationReport, error) {
	return migrate(from, to, os.Rename)
}

func migrate(from, to string, rename func(string, string) error) (MigrationReport, error) {
	report := MigrationReport{Notes: []string{}}
	if from == "" || to == "" {
		return report, errors.New("Specify --from and --to")
	}
	source, err := filepath.EvalSymlinks(from)
	if err != nil {
		return report, err
	}
	source, err = filepath.Abs(source)
	if err != nil {
		return report, err
	}
	destination, err := filepath.Abs(to)
	if err != nil {
		return report, err
	}
	parent, err := filepath.EvalSymlinks(filepath.Dir(destination))
	if err != nil {
		return report, err
	}
	destination = filepath.Join(parent, filepath.Base(destination))
	if destination == source || strings.HasPrefix(destination, source+string(os.PathSeparator)) {
		return report, errors.New("The destination must be outside the backup")
	}
	if _, err := os.Lstat(filepath.Join(source, "layout.json")); !errors.Is(err, os.ErrNotExist) {
		return report, errors.New("The source must use the legacy TypeScript format")
	}
	d := migrationData{report: report, assets: map[string][]byte{}}
	if err := d.load(source); err != nil {
		return d.report, err
	}
	staging, err := os.MkdirTemp(parent, ".shiori-migrate-")
	if err != nil {
		return d.report, err
	}
	// Keep a verified staging tree when the final rename fails so that the
	// migration can be inspected or retried without converting the backup again.
	defer func() {
		if staging != "" {
			_ = os.RemoveAll(staging)
		}
	}()
	store, err := Open(staging)
	if err != nil {
		return d.report, err
	}
	if err := removeFile(filepath.Join(staging, "layout.json")); err != nil {
		return d.report, err
	}
	if err := store.Update(func(tx *Tx) error { return d.convert(tx) }); err != nil {
		return d.report, err
	}
	if err := store.Read(func(tx *Tx) error { return d.verify(tx) }); err != nil {
		return d.report, err
	}
	if err := writeJSON(filepath.Join(staging, "layout.json"), struct {
		Version int `json:"version"`
	}{version}, true); err != nil {
		return d.report, err
	}
	// mkdir reserves a previously absent target without replacing anything.
	// An existing target must be an empty real directory.
	reserved := false
	if err := os.Mkdir(destination, 0700); err == nil {
		reserved = true
	} else if !errors.Is(err, os.ErrExist) {
		return d.report, err
	}
	if !reserved {
		fi, err := os.Lstat(destination)
		if err != nil || !fi.IsDir() {
			return d.report, errors.New("Specify an empty directory as the destination")
		}
		entries, err := os.ReadDir(destination)
		if err != nil || len(entries) > 0 {
			return d.report, errors.New("Specify an empty directory as the destination")
		}
	}
	// Darwin cannot rename over an empty directory. Remove only an empty
	// destination; a populated destination remains untouched.
	if err := os.Remove(destination); err != nil {
		return d.report, err
	}
	if err := rename(staging, destination); err != nil {
		retained := staging
		staging = ""
		return d.report, fmt.Errorf("Could not rename the migrated state to its destination. Verified data was retained at %s: %w", retained, err)
	}
	staging = ""
	return d.report, syncDir(parent)
}

func (d *migrationData) load(source string) error {
	threadDir := filepath.Join(source, "threads")
	var files []os.DirEntry
	found := false
	if info, err := os.Lstat(threadDir); err == nil && info.IsDir() {
		files, err = os.ReadDir(threadDir)
		found = true
		if err != nil {
			return errors.New("Could not read the source threads directory")
		}
	} else if errors.Is(err, os.ErrNotExist) {
		d.report.Notes = append(d.report.Notes, "No threads directory found")
	} else {
		return errors.New("Invalid source threads directory")
	}
	var failures []error
	problem := func(file string) {
		failures = append(failures, fmt.Errorf("%s is corrupt or has an invalid format", file))
	}
	var projects projectsFile
	err := readJSON(filepath.Join(source, "projects.json"), &projects, false)
	switch {
	case errors.Is(err, os.ErrNotExist):
		d.report.Notes = append(d.report.Notes, "No projects.json found")
	case err != nil || projects.Projects == nil:
		problem("projects.json")
	default:
		found = true
		ids := map[string]bool{}
		for i := range projects.Projects {
			p := &projects.Projects[i]
			if err := validateProject(*p); err != nil || ids[p.ID] {
				problem("projects.json")
				break
			}
			ids[p.ID] = true
			p.RepoKey = RepoKey(p.Cwd)
			if p.RepoKey == "" {
				d.report.Notes = append(d.report.Notes, "Project without a repoKey: "+p.ID)
			}
		}
		d.projects = projects.Projects
		d.report.Projects = len(d.projects)
	}
	for _, file := range files {
		name := file.Name()
		if !strings.HasSuffix(name, ".json") {
			continue
		}
		id := strings.TrimSuffix(name, ".json")
		var t domain.Thread
		if !domain.ValidID(id) || readJSON(filepath.Join(source, "threads", name), &t, false) != nil ||
			t.ID != id || !validLegacy(t) {
			problem("threads/" + name)
			continue
		}
		if t.PermissionMode == "" {
			t.PermissionMode = "read_only"
		}
		d.threads = append(d.threads, t)
		d.report.Threads++
		d.report.Turns += len(t.Turns)
	}
	for _, name := range []string{"config.json", "allowed-commands.json"} {
		data, err := readFile(filepath.Join(source, name))
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		var value any
		if err != nil || !utf8.Valid(data) || decodeJSON(data, &value, false) != nil || value == nil {
			problem(name)
			continue
		}
		if _, ok := value.(map[string]any); name == "config.json" && !ok {
			problem(name)
			continue
		}
		found = true
		d.assets[filepath.Join("local", name)] = data
	}
	log := filepath.Join("events", "completions.jsonl")
	data, err := readFile(filepath.Join(source, log))
	if err == nil {
		found = true
		end := bytes.LastIndexByte(data, '\n') + 1
		if end != len(data) {
			d.assets[log+".partial-migration"] = data[end:]
			d.report.Notes = append(d.report.Notes, "Saved the trailing completion-log entry that lacked a newline")
		}
		data = data[:end]
		for _, line := range bytes.Split(data, []byte{'\n'}) {
			if len(bytes.TrimSpace(line)) == 0 {
				continue
			}
			var entry domain.Completion
			if !utf8.Valid(line) || decodeJSON(line, &entry, false) != nil ||
				entry.Event != "turn.finished" || !domain.ValidID(entry.ThreadID) || !domain.ValidID(entry.TurnID) {
				problem(log)
				break
			}
			d.report.Completions++
		}
		d.assets[log] = data
	} else if !errors.Is(err, os.ErrNotExist) {
		problem(log)
	}
	if !found && len(failures) == 0 {
		return errors.New("No legacy TypeScript state found in the source")
	}
	return errors.Join(failures...)
}

func validLegacy(t domain.Thread) bool {
	if !domain.ValidID(t.ID) || !domain.ValidProvider(t.Provider) || !domain.ValidModel(t.Model) ||
		!domain.ValidSession(t.Provider, t.ProviderSessionID) || !domain.ValidEffortJSON(t.Effort) ||
		!filepath.IsAbs(t.Cwd) || !domain.ValidTime(t.CreatedAt) || !domain.ValidTime(t.UpdatedAt) ||
		(t.PermissionMode != "" && !domain.ValidMode(t.PermissionMode)) || t.Turns == nil ||
		(t.Draft != nil && (!domain.ValidDraft(*t.Draft) || t.Draft.Provider != t.Provider)) {
		return false
	}
	switch t.Status {
	case "draft", "running", "idle", "error", "stopped", "waiting_permission", "needs_permission":
	default:
		return false
	}
	if !domain.ValidTimeJSON(t.ArchivedAt) {
		return false
	}
	if t.Running() && len(t.Turns) == 0 {
		return false
	}
	seen := map[string]bool{}
	for i, turn := range t.Turns {
		if !domain.ValidID(turn.ID) || seen[turn.ID] || !domain.ValidTime(turn.SentAt) || turn.Events == nil {
			return false
		}
		seen[turn.ID] = true
		switch turn.Status {
		case "completed", "error", "stopped", "needs_permission":
		case "running":
			if i != len(t.Turns)-1 {
				return false
			}
		default:
			return false
		}
		for _, event := range turn.Events {
			if !validEvent(event) {
				return false
			}
		}
	}
	return true
}

func (d *migrationData) convert(tx *Tx) error {
	if d.projects != nil {
		if err := writeJSON(filepath.Join(tx.store.root, "local", "projects.json"), projectsFile{d.projects}, false); err != nil {
			return err
		}
	}
	for name, data := range d.assets {
		if err := writeFile(filepath.Join(tx.store.root, name), data, true); err != nil {
			return err
		}
	}
	byCwd := map[string]string{}
	for _, p := range d.projects {
		byCwd[p.Cwd] = p.RepoKey
	}
	for _, t := range d.threads {
		key, found := byCwd[t.Cwd]
		if !found {
			key = RepoKey(t.Cwd)
		}
		if key == "" {
			d.report.Notes = append(d.report.Notes, "Session without a repoKey: "+t.ID)
		}
		metadata := metadata{t.Title, t.Provider, t.CreatedAt, key}
		local := localThread{
			Metadata: metadata, UpdatedAt: t.UpdatedAt, Cwd: t.Cwd, AdditionalDirs: t.AdditionalDirs,
			PermissionMode: t.PermissionMode, Model: t.Model, Effort: t.Effort,
			Fast: t.Fast, SessionID: t.ProviderSessionID, Draft: t.Draft, Generation: uint64(len(t.Turns)) + 1,
		}
		if len(t.Turns) == 0 {
			local.ArchivedAt = t.ArchivedAt
			local.AvailableCommands = t.AvailableCommands
		}
		if err := writeJSON(tx.localFile(t.ID), local, true); err != nil {
			return err
		}
		for i, turn := range t.Turns {
			status := turn.Status
			stopped := status == "running" || (t.Running() && i == len(t.Turns)-1)
			if stopped {
				status = "stopped"
				d.report.Stopped++
			}
			changes := []change{}
			if i == 0 {
				changes = append(changes, change{Kind: "create", Thread: &metadata})
			}
			changes = append(changes, change{Kind: "start", Start: &start{turn.ID, turn.Prompt, turn.SentAt, uint64(i) + 1}})
			events := make([]Event, 0, len(turn.Events)+1)
			for j, e := range turn.Events {
				if e["type"] == "permission" && e["decision"] == nil {
					e["decision"] = "cancelled"
				}
				events = append(events, Event{fmt.Sprintf("e%d", j+1), e})
			}
			if stopped {
				events = append(events, Event{"migration-stopped", domain.Event{"type": "status", "status": "stopped"}})
			}
			if len(events) > 0 {
				changes = append(changes, change{Kind: "events", Events: events})
			}
			exitCode := 1
			if status == "completed" {
				exitCode = 0
			}
			changes = append(changes, change{Kind: "finish", Finish: &End{TurnID: turn.ID, Status: status, ExitCode: exitCode}})
			if i == len(t.Turns)-1 {
				if t.AvailableCommands != nil {
					changes = append(changes, change{Kind: "commands", Commands: &t.AvailableCommands})
				}
				if archive := domain.StringValue(t.ArchivedAt); archive != nil {
					changes = append(changes, change{Kind: "archive", Value: archive})
				} else if t.ArchivedAt != nil {
					changes = append(changes, change{Kind: "unarchive"})
				}
			}
			if err := tx.append(t.ID, t.UpdatedAt, changes...); err != nil {
				return fmt.Errorf("Could not migrate session %s: %w", t.ID, err)
			}
		}
	}
	return nil
}

func (d *migrationData) verify(tx *Tx) error {
	if len(tx.Diagnostics) != 0 {
		return tx.Diagnostics[0]
	}
	projects, err := tx.Projects()
	if err != nil || len(projects) != d.report.Projects {
		return errors.New("Could not verify the project count")
	}
	threads, err := tx.List(projects)
	if err != nil || len(threads) != d.report.Threads || len(tx.Diagnostics) != 0 {
		return errors.New("Could not verify the session count")
	}
	for _, source := range d.threads {
		target, err := tx.Get(source.ID, projects)
		if err != nil || len(source.Turns) != len(target.Turns) ||
			target.Provider != source.Provider || target.Title != source.Title || target.Cwd != source.Cwd ||
			target.CreatedAt != source.CreatedAt || target.UpdatedAt != source.UpdatedAt ||
			!sameJSON(source.ArchivedAt, target.ArchivedAt) ||
			len(target.AvailableCommands) != len(source.AvailableCommands) ||
			!sameJSON(source.Draft, target.Draft) || !sameJSON(source.ProviderSessionID, target.ProviderSessionID) {
			return fmt.Errorf("Could not verify metadata or turn count for session %s", source.ID)
		}
		for i, oldTurn := range source.Turns {
			newTurn := target.Turns[i]
			if oldTurn.ID != newTurn.ID || oldTurn.SentAt != newTurn.SentAt || oldTurn.Prompt != newTurn.Prompt ||
				len(newTurn.Events) < len(oldTurn.Events) || len(newTurn.Events) > len(oldTurn.Events)+1 {
				return fmt.Errorf("Could not verify history for session %s", source.ID)
			}
			for j, expected := range oldTurn.Events {
				if !sameJSON(expected, newTurn.Events[j]) {
					return fmt.Errorf("Could not verify events for session %s", source.ID)
				}
			}
		}
	}
	for name, expected := range d.assets {
		got, err := readFile(filepath.Join(tx.store.root, name))
		if err != nil || !bytes.Equal(got, expected) {
			return fmt.Errorf("Could not verify %s", name)
		}
	}
	return nil
}

func sameJSON(left, right any) bool {
	a, errA := json.Marshal(left)
	b, errB := json.Marshal(right)
	return errA == nil && errB == nil && bytes.Equal(a, b)
}
