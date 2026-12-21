package state

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/3arc-dev/shiori/internal/domain"
)

type HistoryNamespace struct {
	MachineID        string `json:"machineId"`
	ReplayedSequence uint64 `json:"replayedSequence"`
}
type HistoryFinding struct {
	MachineID string `json:"machineId"`
	Sequence  uint64 `json:"sequence"`
	File      string `json:"file,omitempty"`
	Reason    string `json:"reason"`
	Recovery  string `json:"recovery"`
}
type ProjectMappingHint struct {
	MachineID string `json:"machineId"`
	ThreadID  string `json:"sessionId"`
	RepoKey   string `json:"repoKey"`
	Status    string `json:"status"`
}
type HistoryReport struct {
	LocalMachineID  string               `json:"localMachineId,omitempty"`
	Namespaces      []HistoryNamespace   `json:"namespaces"`
	Findings        []HistoryFinding     `json:"findings"`
	ProjectMappings []ProjectMappingHint `json:"projectMappings"`
}

// DiagnoseHistory inspects existing state without creating locks or changing files.
func DiagnoseHistory(root string) (HistoryReport, error) {
	report := HistoryReport{Namespaces: []HistoryNamespace{}, Findings: []HistoryFinding{}, ProjectMappings: []ProjectMappingHint{}}
	var machine struct {
		ID string `json:"id"`
	}
	err := readJSON(filepath.Join(root, "local", "machine.json"), &machine, true)
	if errors.Is(err, os.ErrNotExist) {
		return report, nil
	}
	if err != nil || !domain.ValidMachineID(machine.ID) {
		return report, errors.New("machine.json is invalid or missing")
	}
	report.LocalMachineID = machine.ID
	store := &Store{root: root, machine: machine.ID}
	var stop HistoryFinding
	if err := readJSON(store.stopPath(), &stop, true); err == nil {
		report.Findings = append(report.Findings, stop)
	} else if !errors.Is(err, os.ErrNotExist) {
		return report, fmt.Errorf("Cannot read history writer stop: %w", err)
	}
	tx := &Tx{store: store, history: map[string]historyThread{}, exclusive: true}
	if err := tx.loadHistory(); err != nil {
		return report, err
	}
	tx.exclusive = false
	historyRoot := filepath.Join(root, "history")
	entries, err := os.ReadDir(historyRoot)
	if err != nil {
		return report, err
	}
	for _, entry := range entries {
		if !entry.IsDir() || !domain.ValidMachineID(entry.Name()) {
			if entry.Name() == ".stfolder" {
				continue
			}
			report.Findings = append(report.Findings, HistoryFinding{entry.Name(), 0, entry.Name(), "Temporary or stray entry in history root", historyRecovery})
			continue
		}
		id := entry.Name()
		report.Namespaces = append(report.Namespaces, HistoryNamespace{id, tx.applied[id]})
		files, err := os.ReadDir(filepath.Join(historyRoot, id))
		if err != nil {
			continue
		}
		for _, file := range files {
			name := file.Name()
			if match := conflictPattern.FindStringSubmatch(name); match != nil {
				seq, _ := strconv.ParseUint(match[1], 10, 64)
				reason := "Conflict copy"
				if id == machine.ID {
					reason += "; possible duplicate machine identity"
				}
				report.Findings = append(report.Findings, HistoryFinding{id, seq, name, reason, historyRecovery})
			} else if _, ok := parseCanonicalSeq(name); strings.HasPrefix(name, ".shiori-tmp-") || !ok {
				report.Findings = append(report.Findings, HistoryFinding{id, 0, name, "Temporary or stray file", historyRecovery})
			}
		}
	}
	for _, d := range tx.Diagnostics {
		if d.Reason == "Conflicting history sequence numbers" || d.Reason == strayHistoryFile || d.Reason == "Unexpected entry in the history root" {
			continue
		}
		reason := d.Reason
		if reason == "Missing history sequence number" {
			reason = fmt.Sprintf("Waiting for missing batch %d", d.Seq)
		}
		report.Findings = append(report.Findings, HistoryFinding{d.MachineID, d.Seq, "", reason, historyRecovery})
	}
	projects, err := store.readProjectsUnlocked()
	if err != nil {
		return report, err
	}
	for id, h := range tx.history {
		if h.deleted || h.thread.OwnerMachineID == machine.ID || h.repoKey == "" {
			continue
		}
		count := 0
		for _, p := range projects {
			if p.RepoKey == h.repoKey {
				count++
			}
		}
		status := ""
		if count == 0 {
			status = "missing"
		} else if count > 1 {
			status = "ambiguous"
		}
		if status != "" {
			report.ProjectMappings = append(report.ProjectMappings, ProjectMappingHint{h.thread.OwnerMachineID, id, h.repoKey, status})
		}
	}
	sort.Slice(report.ProjectMappings, func(i, j int) bool { return report.ProjectMappings[i].ThreadID < report.ProjectMappings[j].ThreadID })
	return report, nil
}

const historyRecovery = "Pause the affected writer and sync; restore verified original batches before proceeding."
