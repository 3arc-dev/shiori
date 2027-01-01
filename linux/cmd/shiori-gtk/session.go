package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/3arc-dev/shiori/internal/domain"
	"github.com/3arc-dev/shiori/internal/socketclient"
)

// List and detail share the same wire fields. Only a detail has turns and an
// editable draft. Keep the server's optional capabilities distinct from false.
type session struct {
	liveTurns map[string]liveTurn
	gapBefore string
	domain.Thread
	OwnerDisplayName                             string
	Project                                      *domain.ProjectRef
	Generation                                   uint64 `json:"draftGeneration"`
	FinishedTurnCount, QueuedCount               int
	HasDraft                                     bool
	CurrentTurnID                                string
	LastTurnStatus                               string
	CanStop, CanAnswerPermission, CanSteerQueued *bool
	ExecutionOwner                               string
	RunningTools                                 []domain.Event
}

func (s session) archived() bool { return domain.StringValue(s.ArchivedAt) != nil }
func (s session) writable() bool { return !s.ReadOnly && !s.archived() }
func (s session) name() string {
	if strings.TrimSpace(s.Title) == "" {
		return tr("Untitled session")
	}
	return strings.Join(strings.Fields(s.Title), " ")
}
func (s session) ref() string {
	if s.ShortID != "" {
		return s.OwnerPrefix + "#:" + s.ShortID
	}
	return s.OwnerPrefix + "#:" + s.ID
}
func (s session) last() domain.Turn {
	if len(s.Turns) == 0 {
		return domain.Turn{}
	}
	return s.Turns[len(s.Turns)-1]
}

func (s session) loadedFinished() int {
	loaded := len(s.Turns)
	if s.last().Status == "running" {
		loaded--
	}
	return loaded
}

func (s session) finishedCount() int { return max(s.FinishedTurnCount, s.loadedFinished()) }
func (s session) earlierCount() int  { return s.finishedCount() - s.loadedFinished() }

const recentTurnLimit = 6

// Use the summary count to preserve the first loaded turn as replies arrive.
// A negative start means the session has no reading position in this window.
func (s session) detailArgs(start int) params {
	args := params{"id": s.ID}
	count := s.FinishedTurnCount
	if s.LastTurnStatus == "running" {
		count++
	}
	if start < 0 || start >= count {
		start = count - recentTurnLimit
	}
	if start > 0 {
		args["turnLimit"] = count - start
	}
	return args
}

// Both slices end at their respective latest turn. Require an overlap
// including the old (possibly running) last turn, and replace it in full.
func (s *session) restoreHistory(previous session) bool {
	if s.ID != previous.ID || s.OwnerMachineID != previous.OwnerMachineID ||
		!reflect.DeepEqual(s.Ref, previous.Ref) || s.RewindTurnID != previous.RewindTurnID ||
		s.finishedCount() < previous.finishedCount() {
		return false
	}
	start := s.earlierCount() - previous.earlierCount()
	if start <= 0 || start >= len(previous.Turns) || len(previous.Turns)-start > len(s.Turns) {
		return false
	}
	for i, turn := range previous.Turns[start:] {
		if turn.ID == "" || turn.ID != s.Turns[i].ID {
			return false
		}
	}
	s.Turns = slices.Concat(previous.Turns[:start], s.Turns)
	if previous.earlierCount() == 0 {
		s.FinishedTurnCount = 0
	}
	return true
}

func (s session) forkDraft() bool {
	return s.RewindTurnID == "" && s.ForkFrom != "" && s.ForkTurnID != "" &&
		(s.last().ID == s.ForkTurnID || len(s.Turns) == 0 && s.Status == "draft")
}

func (s session) canRewind() bool {
	return s.writable() && !s.Running() && !s.forkDraft() && s.RewindTurnID == "" &&
		len(s.QueuedMessages) == 0 && s.QueuedCount == 0 && len(s.Turns) > 0
}

func (s session) canHandoff() bool {
	return s.writable() && !s.Running() && !s.forkDraft() && s.RewindTurnID == "" &&
		(len(s.Turns) > 0 || s.FinishedTurnCount > 0)
}

func (s session) projectName() string {
	if s.Project != nil {
		return s.Project.Name
	}
	if s.ReadOnly {
		return tr("Other machines")
	}
	if s.Cwd == "" {
		return tr("Unassigned")
	}
	return filepath.Base(s.Cwd)
}
func (s session) matches(query string) bool {
	haystack := strings.ToLower(strings.Join([]string{s.name(), s.projectName(), s.Provider, providerName(s.Provider), s.Cwd, s.OwnerMachineID}, " "))
	for _, word := range strings.Fields(strings.ToLower(query)) {
		if strings.HasPrefix(word, "#") || strings.Contains(word, "#:") {
			owner, id := domain.SplitThreadRef(word)
			if owner != "" && owner != s.OwnerPrefix {
				return false
			}
			if id == "" || !strings.HasPrefix(strings.ToLower(s.ID), id) && !strings.HasPrefix(strings.ToLower(s.ShortID), id) {
				return false
			}
		} else if !strings.Contains(haystack, word) {
			return false
		}
	}
	return true
}

func linkRef(raw string) (string, error) {
	if id, ok := socketclient.ParseThreadURL(raw); ok {
		return id, nil
	}
	return "", errors.New(tr("Invalid Shiori session link"))
}

func resolve(sessions []session, ref string) (string, error) {
	owner, idPart := domain.SplitThreadRef(ref)
	ref = strings.ToLower(idPart)
	if !domain.ValidID(ref) {
		return "", errors.New(tr("Invalid session reference"))
	}
	var found string
	ambiguous := false
	for _, s := range sessions {
		if owner != "" && s.OwnerPrefix != owner {
			continue
		}
		id := strings.ToLower(s.ID)
		if id == ref {
			return s.ID, nil
		}
		if strings.HasPrefix(id, ref) {
			ambiguous = found != ""
			found = s.ID
		}
	}
	if ambiguous {
		return "", fmt.Errorf(tr("More than one session matches #:%s"), ref)
	}
	if found == "" {
		return "", fmt.Errorf(tr("No session matches #:%s"), ref)
	}
	return found, nil
}

type visits struct {
	ids   []string
	index int
}

func (h *visits) record(id string) {
	if id == "" {
		return
	}
	if len(h.ids) > 0 {
		if h.ids[h.index] == id {
			return
		}
		h.ids = h.ids[:h.index+1]
	}
	h.ids = append(h.ids, id)
	h.index = len(h.ids) - 1
}

func (h *visits) target(delta int, list []session) int {
	for i := h.index + delta; i >= 0 && i < len(h.ids); i += delta {
		if slices.ContainsFunc(list, func(s session) bool { return s.ID == h.ids[i] }) {
			return i
		}
	}
	return -1
}

var providers = []string{"codex", "claude", "pi", "agy", "cursor"}

func providerName(id string) string {
	switch id {
	case "codex":
		return "Codex"
	case "claude":
		return "Claude Code"
	case "pi":
		return "Pi"
	case "agy":
		return "Antigravity"
	case "cursor":
		return "Grok Build"
	}
	return id
}

func permissionModes(provider string, defaults bool) []string {
	var modes []string
	for _, m := range []string{"inherit", "sandbox_read_only", "sandbox_workspace_write", "sandbox_danger_full_access", "tools_read_only", "claude_plan", "claude_accept_edits", "claude_auto", "claude_dont_ask", "claude_bypass", "agy_plan", "agy_accept_edits", "agy_auto", "allow_all", "agy_turbo", "cursor_ask", "cursor_plan", "cursor_sandbox", "cursor_force"} {
		if domain.EffectivePermissionMode(provider, m) == m && (!defaults || domain.ValidDefaultPermissionMode(provider, m)) {
			modes = append(modes, m)
		}
	}
	return modes
}

func modeName(m string) string {
	switch m {
	case "inherit":
		return tr("Inherit")
	case "sandbox_read_only", "tools_read_only", "read_only":
		return tr("Read only")
	case "sandbox_workspace_write":
		return tr("Workspace write")
	case "allow_all":
		return tr("Sandbox")
	case "sandbox_danger_full_access":
		return tr("Full access without sandbox (dangerous)")
	case "claude_accept_edits", "agy_accept_edits":
		return tr("Auto-approve edits")
	case "claude_dont_ask":
		return tr("Previously approved actions only (no prompts)")
	case "claude_plan":
		return tr("Read only (plan)")
	case "agy_plan", "cursor_plan":
		return tr("Plan only (plan)")
	case "claude_auto", "agy_auto":
		return tr("Automatic (auto)")
	case "claude_bypass":
		return tr("Skip all approval prompts (dangerous)")
	case "agy_turbo":
		return tr("Turbo (no sandbox, dangerous)")
	case "ask":
		return tr("Ask every time")
	case "cursor_ask":
		return tr("Read only (ask)")
	case "cursor_sandbox":
		return tr("Sandbox")
	case "cursor_force":
		return tr("Auto-approve everything (dangerous)")
	default:
		return m
	}
}

type modelOption struct {
	ID, Label, DefaultEffort, ResolvedModel string
	Efforts                                 []string
	variants                                map[string]string
}
type catalog struct {
	Codex, Claude, Pi, Agy, Cursor []modelOption
	Errors                         map[string]string
}

func (m *catalog) options(p string) []modelOption {
	switch p {
	case "codex":
		return m.Codex
	case "claude":
		return m.Claude
	case "pi":
		return m.Pi
	case "agy":
		return m.Agy
	case "cursor":
		return m.Cursor
	}
	return nil
}

func textValue(v *string) string {
	if v != nil {
		return *v
	}
	return ""
}

func prettyTime(raw string) string {
	t, err := time.Parse(time.RFC3339Nano, raw)
	if err != nil {
		return ""
	}
	if t.Local().Format(time.DateOnly) == time.Now().Format(time.DateOnly) {
		return t.Local().Format("15:04")
	}
	return t.Local().Format(tr("Jan 2"))
}

type mutation struct {
	ID, TurnID, MessageID, StartError string
	Sent                              bool
	Problem                           string
	DraftGeneration                   uint64
	MemoFailed                        bool
	Message                           domain.QueuedMessage
}

type params = map[string]any

func sameDraft(a, b domain.Draft) bool {
	return a.Prompt == b.Prompt && sameAgent(a, b) && slices.EqualFunc(a.Attachments, b.Attachments, attachmentEqual)
}

func sameAgent(a, b domain.Draft) bool {
	return a.Provider == b.Provider && textValue(a.Model) == textValue(b.Model) &&
		textValue(domain.StringValue(a.Effort)) == textValue(domain.StringValue(b.Effort)) && a.Fast == b.Fast
}

func (s session) draft() domain.Draft {
	if s.Draft != nil {
		return *s.Draft
	}
	return domain.Draft{Provider: s.Provider, Model: s.Model, Effort: s.Effort, Fast: s.Fast != nil && *s.Fast}
}

// The wire contract represents a cleared effort as JSON null.
func effortValue(value string) json.RawMessage {
	if value == "" {
		return nil
	}
	return domain.StringJSON(value)
}
