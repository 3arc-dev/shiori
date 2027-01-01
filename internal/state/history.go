package state

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/3arc-dev/shiori/internal/domain"
)

const version = 1
const missingHistorySequence = "Missing history sequence number"
const strayHistoryFile = "Found a file outside the history sequence"

type metadata struct {
	Title     string `json:"title"`
	Provider  string `json:"provider"`
	CreatedAt string `json:"createdAt"`
	RepoKey   string `json:"repoKey,omitempty"`
}

type start struct {
	TurnID     string `json:"turnId"`
	Prompt     string `json:"prompt"`
	SentAt     string `json:"sentAt"`
	Generation uint64 `json:"generation"`
}

type Event struct {
	ID    string       `json:"id"`
	Value domain.Event `json:"value"`
}

const promptAttachmentEventID = "prompt-attachments"

type End struct {
	TurnID    string           `json:"turnId"`
	Status    string           `json:"status"`
	ExitCode  int              `json:"exitCode"`
	Error     *string          `json:"error"`
	ErrorKind domain.ErrorKind `json:"errorKind,omitempty"`
	ResetAt   string           `json:"resetAt,omitempty"`

	// Local completion details are not part of shared history.
	CodexTurnID     string `json:"-"`
	ReapUnconfirmed bool   `json:"-"`
}

// A pointer field would silently accept "handoff":null in pre-handoff changes.
type handoffChange domain.HandoffLink

func (h *handoffChange) UnmarshalJSON(data []byte) error {
	if err := json.Unmarshal(data, (*domain.HandoffLink)(h)); err != nil || h.HandoffID == "" {
		return errInvalidHistory
	}
	return nil
}

type change struct {
	Receipt  *historyReceipt            `json:"receipt,omitempty"`
	Purge    *purgeMarker               `json:"purge,omitempty"`
	Kind     string                     `json:"kind"`
	Handoff  handoffChange              `json:"handoff,omitzero"`
	Thread   *metadata                  `json:"thread,omitempty"`
	Start    *start                     `json:"start,omitempty"`
	Events   []Event                    `json:"events,omitempty"`
	Finish   *End                       `json:"finish,omitempty"`
	Commands *[]domain.AvailableCommand `json:"availableCommands,omitempty"`
	Value    *string                    `json:"value,omitempty"`
}

type batch struct {
	Version   int      `json:"version"`
	MachineID string   `json:"machineId"`
	Seq       uint64   `json:"seq"`
	ThreadID  string   `json:"threadId"`
	At        string   `json:"at"`
	Changes   []change `json:"changes"`
}

type historyThread struct {
	// An unsent fork can still point into a replaced conversation.
	replaced        [][]domain.Turn
	thread          domain.Thread
	handoff         *domain.HandoffLink
	repoKey         string
	generation      uint64
	deleted         bool
	partial         bool
	missingCreation bool
	purgeSeq        uint64
	eventIndex      map[string]int
	finish          *domain.Completion
}

type Diagnostic struct {
	MachineID string
	Seq       uint64
	Reason    string
	Kind      string
}

func (d Diagnostic) Error() string {
	if d.Seq == 0 {
		return fmt.Sprintf("History %s: %s", d.MachineID, d.Reason)
	}
	return fmt.Sprintf("History %s #%020d: %s", d.MachineID, d.Seq, d.Reason)
}

var seqPattern = regexp.MustCompile(`^[0-9]{20}\.json$`)
var conflictPattern = regexp.MustCompile(`^([0-9]{20})\..*sync-conflict-.*$`)
var errInvalidHistory = errors.New("Invalid history or state transition")

func fileName(seq uint64) string { return fmt.Sprintf("%020d.json", seq) }

func parseCanonicalSeq(name string) (uint64, bool) {
	if len(name) != len("00000000000000000000.json") || !strings.HasSuffix(name, ".json") || name[:20] > "18446744073709551615" {
		return 0, false
	}
	var seq uint64
	for i := 0; i < 20; i++ {
		c := name[i]
		if c < '0' || c > '9' {
			return 0, false
		}
		seq = seq*10 + uint64(c-'0')
	}
	if seq == 0 {
		return 0, false
	}
	return seq, true
}

func (tx *Tx) hasRemoteThreads() bool {
	for _, h := range tx.history {
		if h.thread.ID != "" && h.thread.OwnerMachineID != tx.store.machine {
			return true
		}
	}
	return false
}

func (tx *Tx) loadHistory() error {
	root := filepath.Join(tx.store.root, "history")
	machines, err := os.ReadDir(root)
	if err != nil {
		return err
	}
	// Resolve the local namespace first so received data cannot shadow it.
	tx.loadMachine(root, tx.store.machine, true)
	for _, dir := range machines {
		if dir.Name() == tx.store.machine || dir.Name() == ".stfolder" || strings.HasPrefix(dir.Name(), ".shiori-tmp-") {
			continue
		}
		if dir.IsDir() && domain.ValidMachineID(dir.Name()) {
			tx.loadMachine(root, dir.Name(), false)
		} else {
			tx.Diagnostics = append(tx.Diagnostics, Diagnostic{MachineID: dir.Name(), Reason: "Unexpected entry in the history root"})
		}
	}
	return nil
}

func (tx *Tx) loadMachine(root, machineID string, own bool) {
	dir := filepath.Join(root, machineID)
	diagnose := func(seq uint64, reason string, blocks bool) {
		d := Diagnostic{MachineID: machineID, Seq: seq, Reason: reason}
		tx.Diagnostics = append(tx.Diagnostics, d)
		if own && blocks {
			tx.damaged = d
		}
	}
	info, err := os.Lstat(dir)
	if os.IsNotExist(err) {
		return
	}
	if err != nil || !info.IsDir() {
		diagnose(0, "Could not inspect the directory", true)
		return
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		diagnose(0, "Could not read the directory", true)
		return
	}
	files := map[uint64]string{}
	conflicts := map[uint64]bool{}
	seqs := []uint64{}
	addSeq := func(seq uint64) {
		if _, ok := files[seq]; !ok && !conflicts[seq] {
			seqs = append(seqs, seq)
		}
	}
	for _, entry := range entries {
		name := entry.Name()
		switch {
		case strings.HasPrefix(name, ".shiori-tmp-"):
			// A writer may have crashed before publishing this file.
		case func() bool {
			seq, ok := parseCanonicalSeq(name)
			if !ok {
				return false
			}
			addSeq(seq)
			files[seq] = name
			return true
		}():
		case len(name) == len("00000000000000000000.json") && strings.HasSuffix(name, ".json"):
			allDigits := true
			for i := 0; i < 20; i++ {
				if name[i] < '0' || name[i] > '9' {
					allDigits = false
					break
				}
			}
			if allDigits {
				diagnose(0, "Invalid sequence file", true)
			} else {
				diagnose(0, strayHistoryFile, false)
			}
		case conflictPattern.MatchString(name):
			seq, err := strconv.ParseUint(name[:20], 10, 64)
			if err == nil && seq > 0 {
				addSeq(seq)
				conflicts[seq] = true
			} else {
				diagnose(0, "Conflicting file with an unknown sequence number", true)
			}
		default:
			diagnose(0, strayHistoryFile, false)
		}
	}
	sort.Slice(seqs, func(i, j int) bool { return seqs[i] < seqs[j] })
	for index, seq := range seqs {
		expected := uint64(index) + 1
		if seq != expected {
			diagnose(expected, missingHistorySequence, true)
			return
		}
		if conflicts[seq] {
			diagnose(seq, "Conflicting history sequence numbers", true)
			return
		}
		if ok, reason := tx.applySeqFile(dir, machineID, seq, files[seq], own); !ok {
			diagnose(seq, reason, true)
			return
		}
		if tx.applied == nil {
			tx.applied = map[string]uint64{}
		}
		tx.applied[machineID] = seq
		if own {
			tx.seq = seq
		}
	}
}

func (tx *Tx) applySeqFile(dir, machineID string, seq uint64, name string, own bool) (bool, string) {
	data, err := readHistoryBatch(filepath.Join(dir, name))
	if err != nil {
		return false, "Invalid history JSON"
	}
	return tx.applyBatch(data, machineID, seq, own)
}

func decodeHistoryBatch(data []byte) (batch, string) {
	var item batch
	if !utf8.Valid(data) || decodeJSON(data, &item, true) != nil {
		return item, "Invalid history JSON"
	}
	if item.Version != version {
		return item, "Unsupported history version"
	}
	// Retention and cross-machine handoff batches use exact writer encodings.
	// DisallowUnknownFields alone accepts duplicate, case-folded and null fields.
	for _, c := range item.Changes {
		if c.Kind == "receipt" || c.Receipt != nil || c.Purge != nil {
			if !validRetentionBatch(item, c, data) {
				return item, "Invalid retention batch encoding"
			}
			break
		}
		if c.Kind == "handoff" {
			canonical, err := json.Marshal(item)
			if err != nil || !bytes.Equal(bytes.TrimSpace(data), canonical) {
				return item, "Invalid handoff batch encoding"
			}
		}
	}
	return item, ""
}

func (tx *Tx) applyBatch(data []byte, machineID string, seq uint64, own bool) (bool, string) {
	item, problem := decodeHistoryBatch(data)
	if problem != "" {
		return false, problem
	}
	if !own && domain.ValidID(item.ThreadID) && tx.history[item.ThreadID].thread.ID == "" {
		if _, err := os.Lstat(tx.localFile(item.ThreadID)); !errors.Is(err, os.ErrNotExist) {
			return false, "Session ID conflicts with a local draft"
		}
	}
	if item.MachineID == tx.store.machine && machineID != tx.store.machine {
		return false, "Batch claims the local machine ID in another namespace; possible duplicate identity"
	}
	if item.Seq != seq || item.MachineID != machineID || tx.apply(item) != nil {
		return false, "Invalid history identifier, schema, or state transition"
	}
	tx.recordBatch(item, data)
	return true, ""
}

func (tx *Tx) apply(item batch) error {
	if !domain.ValidID(item.ThreadID) || !domain.ValidTime(item.At) || len(item.Changes) == 0 {
		return errInvalidHistory
	}
	previous := tx.history[item.ThreadID]
	if previous.deleted && !previous.partial || previous.thread.ID != "" && previous.thread.OwnerMachineID != item.MachineID {
		return errInvalidHistory
	}
	first := item.Changes[0]
	if first.Receipt != nil || first.Purge != nil || previous.partial {
		return tx.applyRetention(item, previous)
	}
	if tx.exclusive && len(item.Changes) == 1 && item.Changes[0].Kind == "events" {
		if ok, err := tx.applyEventsExclusive(&previous, item, item.Changes[0]); ok {
			if err != nil {
				return err
			}
			previous.thread.UpdatedAt = item.At
			tx.history[item.ThreadID] = previous
			return nil
		}
	}
	next := previous
	if len(previous.thread.Turns) > 0 {
		next.thread.Turns = append([]domain.Turn{}, previous.thread.Turns...)
	}
	for _, update := range item.Changes {
		if update.Handoff.HandoffID != "" {
			for _, h := range tx.history {
				if h.handoff != nil && h.thread.OwnerMachineID == item.MachineID && h.handoff.HandoffID == update.Handoff.HandoffID {
					return errInvalidHistory
				}
			}
		}
		// The first running event carries the immutable link. Older history
		// readers already accept additional fields on status events.
		for _, event := range update.Events {
			if event.ID == "running" && event.Value["rewindTurnId"] != nil {
				target, _ := event.Value["rewindTurnId"].(string)
				old := previous.thread.Turns
				if len(next.thread.Turns) != len(old)+1 || event.Value["status"] != "running" || event.Value["type"] != "status" {
					return errInvalidHistory
				}
				prefix, err := beforePrompt(old, target)
				if err != nil {
					return errInvalidHistory
				}
				next.replaced = append(previous.replaced, old)
				next.thread.Turns = append(prefix, next.thread.Turns[len(old)])
				next.thread.AvailableCommands = nil
			}
			if event.ID == "running" && event.Value["forkFrom"] != nil {
				from, _ := event.Value["forkFrom"].(string)
				turn, _ := event.Value["forkTurnId"].(string)
				if previous.thread.ID != "" || len(next.thread.Turns) != 1 || next.thread.ForkFrom != "" {
					return errInvalidHistory
				}
				if err := tx.inheritReplies(&next.thread, forkPoint{from, turn}); err != nil {
					return errInvalidHistory
				}
			}
		}
		if err := next.applyChange(item, update); err != nil {
			return err
		}
	}
	next.thread.UpdatedAt = item.At
	tx.history[item.ThreadID] = next
	return nil
}

func validHandoffLink(item batch, link domain.HandoffLink) bool {
	return len(item.Changes) == 2 && item.Changes[0].Kind == "create" &&
		CanonicalOwner(link.HandoffID) && CanonicalOwner(link.Child.MachineID) && CanonicalOwner(link.Child.ThreadID) &&
		link.Child.MachineID == item.MachineID && link.Child.ThreadID == item.ThreadID &&
		validHandoffParent(link.Parent, item.MachineID) && !strings.EqualFold(link.Parent.ThreadID, item.ThreadID)
}

func validHandoffParent(parent domain.ThreadRef, owner string) bool {
	// Sessions imported from the original store may predate UUID session IDs.
	return CanonicalOwner(parent.MachineID) && parent.MachineID != owner && domain.ValidID(parent.ThreadID) &&
		(!domain.ValidMachineID(parent.ThreadID) || CanonicalOwner(parent.ThreadID))
}

// Build the inverse relation from live children. Links belong to the child,
// even while the parent is missing, and do not change the parent's timestamps.
func (tx *Tx) applySharedHandoffs(threads []*domain.Thread) {
	byRef := make(map[domain.ThreadRef]*domain.Thread, len(threads))
	for _, t := range threads {
		t.Ref = &domain.ThreadRef{MachineID: t.OwnerMachineID, ThreadID: t.ID}
		byRef[*t.Ref] = t
	}
	for _, h := range tx.history {
		if h.handoff == nil || h.deleted {
			continue
		}
		link := *h.handoff
		if child := byRef[link.Child]; child != nil {
			child.ParentHandoff = &link
		}
		if parent := byRef[link.Parent]; parent != nil {
			parent.ChildHandoffs = append(parent.ChildHandoffs, link)
		}
	}
	for _, t := range threads {
		sort.Slice(t.ChildHandoffs, func(i, j int) bool {
			return t.ChildHandoffs[i].Child.ThreadID < t.ChildHandoffs[j].Child.ThreadID
		})
	}
}

// applyEventsExclusive validates and applies a single-change events batch in
// place during an unpublished history replay, avoiding O(E^2) slice and map
// cloning across thousands of sequential batches. If any check fails, nothing
// is mutated before returning errInvalidHistory.
func (tx *Tx) applyEventsExclusive(h *historyThread, item batch, c change) (bool, error) {
	for _, event := range c.Events {
		if event.ID == "running" && (event.Value["rewindTurnId"] != nil || event.Value["forkFrom"] != nil) {
			return false, nil
		}
	}
	if h.deleted || h.thread.ID == "" || !h.thread.Running() || len(c.Events) == 0 {
		return true, errInvalidHistory
	}
	if c.Thread != nil || c.Start != nil || c.Finish != nil || c.Commands != nil || c.Value != nil || c.Handoff.HandoffID != "" {
		return true, errInvalidHistory
	}
	last := &h.thread.Turns[len(h.thread.Turns)-1]
	hasAttachments := last.Attachments != nil
	var decodedAttachments []domain.Attachment
	type batchEventMeta struct {
		typ       any
		requestID any
	}
	var batchSeen map[string]batchEventMeta
	if len(c.Events) > 1 {
		batchSeen = make(map[string]batchEventMeta, len(c.Events))
	}
	// Validate every entry before mutating h so a bad batch never leaves partial state.
	for _, entry := range c.Events {
		if !domain.ValidID(entry.ID) || !validEvent(entry.Value) {
			return true, errInvalidHistory
		}
		if entry.ID == promptAttachmentEventID && entry.Value["type"] == "raw" {
			data, ok := entry.Value["attachments"].(string)
			var parsed []domain.Attachment
			if !ok || hasAttachments || decodeJSON([]byte(data), &parsed, true) != nil ||
				len(parsed) == 0 || !domain.ValidAttachments(parsed) {
				return true, errInvalidHistory
			}
			hasAttachments = true
			decodedAttachments = parsed
			continue
		}
		if prev, ok := batchSeen[entry.ID]; ok {
			if prev.typ != entry.Value["type"] ||
				(entry.Value["type"] == "permission" && prev.requestID != entry.Value["requestId"]) {
				return true, errInvalidHistory
			}
		} else if i, exists := h.eventIndex[entry.ID]; exists {
			existing := last.Events[i]
			if existing["type"] != entry.Value["type"] ||
				(entry.Value["type"] == "permission" && existing["requestId"] != entry.Value["requestId"]) {
				return true, errInvalidHistory
			}
		}
		if batchSeen != nil {
			batchSeen[entry.ID] = batchEventMeta{typ: entry.Value["type"], requestID: entry.Value["requestId"]}
		}
	}
	if h.eventIndex == nil {
		h.eventIndex = make(map[string]int, len(c.Events))
	}
	for _, entry := range c.Events {
		if entry.ID == promptAttachmentEventID && entry.Value["type"] == "raw" {
			last.Attachments = decodedAttachments
			continue
		}
		finished := toolFinished(entry.Value)
		if i, exists := h.eventIndex[entry.ID]; exists {
			finished = finished && !toolFinished(last.Events[i])
			last.Events[i] = entry.Value
		} else {
			h.eventIndex[entry.ID] = len(last.Events)
			last.Events = append(last.Events, entry.Value)
		}
		if entry.Value["type"] == "permission" {
			if last.ApprovalTimes == nil {
				last.ApprovalTimes = make(map[int]string, 1)
			}
			last.ApprovalTimes[h.eventIndex[entry.ID]] = item.At
		}
		if finished {
			last.ThinkingSince = item.At
		}
	}
	h.updatePermissionStatus(last, item.At)
	return true, nil
}

func (h *historyThread) updatePermissionStatus(last *domain.Turn, at string) {
	for i := range last.ApprovalTimes {
		if last.Events[i]["decision"] == nil {
			h.thread.Status = "waiting_permission"
			return
		}
	}
	if h.thread.Status == "waiting_permission" {
		last.ThinkingSince = at
	}
	h.thread.Status = "running"
}

// The caller owns the turns slice, but the last turn still shares its
// events and indexes with readers and the pre-write rollback snapshot.
func (h *historyThread) applyEvents(at string, events []Event, pending bool) error {
	if h.deleted || h.thread.ID == "" || len(events) == 0 || !h.thread.Running() {
		return errInvalidHistory
	}
	last := &h.thread.Turns[len(h.thread.Turns)-1]
	values := make([]domain.Event, len(last.Events), len(last.Events)+len(events))
	copy(values, last.Events)
	var index map[string]int
	copiedTimes := false
	for _, entry := range events {
		if !domain.ValidID(entry.ID) || !validEvent(entry.Value) {
			return errInvalidHistory
		}
		if entry.ID == promptAttachmentEventID && entry.Value["type"] == "raw" {
			data, ok := entry.Value["attachments"].(string)
			if !ok || last.Attachments != nil || decodeJSON([]byte(data), &last.Attachments, true) != nil ||
				len(last.Attachments) == 0 || !domain.ValidAttachments(last.Attachments) {
				return errInvalidHistory
			}
			continue
		}
		finished := toolFinished(entry.Value)
		i, exists := h.eventIndex[entry.ID]
		if !exists && index != nil {
			i, exists = index[entry.ID]
		}
		if exists {
			if values[i]["type"] != entry.Value["type"] ||
				entry.Value["type"] == "permission" && values[i]["requestId"] != entry.Value["requestId"] {
				return errInvalidHistory
			}
			finished = finished && !toolFinished(values[i])
			values[i] = entry.Value
		} else {
			// Pending views only need to track new IDs within this batch.
			if index == nil {
				if pending || len(h.eventIndex) == 0 {
					index = make(map[string]int, len(events))
				} else {
					index = maps.Clone(h.eventIndex)
				}
			}
			i = len(values)
			index[entry.ID] = i
			values = append(values, entry.Value)
		}
		if entry.Value["type"] == "permission" {
			if !copiedTimes {
				times := make(map[int]string, len(last.ApprovalTimes)+1)
				maps.Copy(times, last.ApprovalTimes)
				last.ApprovalTimes = times
				copiedTimes = true
			}
			last.ApprovalTimes[i] = at
		}
		if finished {
			last.ThinkingSince = at
		}
	}
	last.Events = values
	if index != nil && !pending {
		h.eventIndex = index
	}
	h.updatePermissionStatus(last, at)
	return nil
}

func (h *historyThread) applyChange(item batch, c change) error {
	if h.deleted || h.thread.ID == "" && c.Kind != "create" {
		return errInvalidHistory
	}
	fields := 0
	for _, present := range []bool{c.Thread != nil, c.Start != nil, c.Finish != nil, c.Commands != nil, c.Value != nil, c.Events != nil, c.Handoff.HandoffID != ""} {
		if present {
			fields++
		}
	}
	if (c.Kind == "delete" || c.Kind == "unarchive") && fields != 0 ||
		(c.Kind != "delete" && c.Kind != "unarchive") && fields != 1 {
		return errInvalidHistory
	}
	switch c.Kind {
	case "create":
		if h.thread.ID != "" || c.Thread == nil || !domain.ValidProvider(c.Thread.Provider) ||
			!domain.ValidTime(c.Thread.CreatedAt) || !domain.ValidRepoKey(c.Thread.RepoKey) {
			return errInvalidHistory
		}
		h.thread = domain.Thread{
			ID: item.ThreadID, Title: c.Thread.Title, Provider: c.Thread.Provider,
			CreatedAt: c.Thread.CreatedAt, OwnerMachineID: item.MachineID,
			Status: "draft", PermissionMode: domain.DefaultPermissionMode(c.Thread.Provider), Turns: []domain.Turn{},
		}
		h.repoKey = c.Thread.RepoKey
	case "handoff":
		link := domain.HandoffLink(c.Handoff)
		if !validHandoffLink(item, link) {
			return errInvalidHistory
		}
		h.handoff = &link
	case "start":
		if c.Start == nil || h.thread.Running() || domain.StringValue(h.thread.ArchivedAt) != nil ||
			!domain.ValidID(c.Start.TurnID) || !domain.ValidTime(c.Start.SentAt) || c.Start.Generation <= h.generation {
			return errInvalidHistory
		}
		for _, turn := range h.thread.Turns {
			if turn.ID == c.Start.TurnID {
				return errInvalidHistory
			}
		}
		h.thread.Turns = append(h.thread.Turns, domain.Turn{
			ID: c.Start.TurnID, Prompt: c.Start.Prompt, SentAt: c.Start.SentAt,
			Status: "running", Events: []domain.Event{}, ThinkingSince: c.Start.SentAt,
		})
		h.generation = c.Start.Generation
		h.eventIndex = map[string]int{}
		h.thread.Status = "running"
		h.thread.ErrorKind = ""
		h.thread.Error = ""
		h.thread.ErrorResetAt = ""
		h.finish = nil
	case "events":
		return h.applyEvents(item.At, c.Events, false)
	case "finish":
		if c.Finish == nil || !h.thread.Running() || c.Finish.ExitCode < 0 {
			return errInvalidHistory
		}
		if c.Finish.ErrorKind != "" && !domain.ValidErrorKind(c.Finish.ErrorKind) {
			return errInvalidHistory
		}
		last := &h.thread.Turns[len(h.thread.Turns)-1]
		if last.ID != c.Finish.TurnID || h.thread.Status == "waiting_permission" {
			return errInvalidHistory
		}
		switch c.Finish.Status {
		case "completed":
			h.thread.Status = "idle"
		case "stopped", "error", "needs_permission":
			h.thread.Status = c.Finish.Status
		default:
			return errInvalidHistory
		}
		last.Status = c.Finish.Status
		kind := c.Finish.ErrorKind
		errMsg := ""
		if c.Finish.Error != nil {
			errMsg = *c.Finish.Error
		}
		resetAt := c.Finish.ResetAt
		if c.Finish.Status == "error" {
			// For older threads without an error kind, infer it from the events or use unknown.
			if kind == "" || errMsg == "" || resetAt == "" {
				for i := len(last.Events) - 1; i >= 0; i-- {
					ev := last.Events[i]
					if ev["type"] != "error" {
						continue
					}
					if kind == "" {
						if k, ok := ev["kind"].(string); ok && domain.ValidErrorKind(domain.ErrorKind(k)) {
							kind = domain.ErrorKind(k)
						}
					}
					if errMsg == "" {
						if m, ok := ev["message"].(string); ok {
							errMsg = m
						}
					}
					if resetAt == "" {
						if r, ok := ev["resetAt"].(string); ok {
							resetAt = r
						}
					}
					break
				}
			}
			if kind == "" {
				kind = domain.ErrorKindUnknown
			}
			last.ErrorKind = kind
			last.Error = errMsg
			last.ErrorResetAt = resetAt
			h.thread.ErrorKind = kind
			h.thread.Error = errMsg
			h.thread.ErrorResetAt = resetAt
		} else if c.Finish.Status == "stopped" {
			if kind == "" {
				kind = domain.ErrorKindCanceled
			}
			last.ErrorKind = kind
			last.Error = errMsg
			last.ErrorResetAt = ""
			h.thread.ErrorKind = kind
			h.thread.Error = errMsg
			h.thread.ErrorResetAt = ""
		} else {
			h.thread.ErrorKind = ""
			h.thread.Error = ""
			h.thread.ErrorResetAt = ""
		}
		h.finish = &domain.Completion{
			Event: "turn.finished", Timestamp: item.At, ThreadID: item.ThreadID,
			TurnID: last.ID, Provider: h.thread.Provider, Status: last.Status,
			ThreadStatus: h.thread.Status, ExitCode: c.Finish.ExitCode, Error: c.Finish.Error,
			ErrorKind: kind, ErrorResetAt: resetAt,
		}
		h.eventIndex = nil
	case "commands":
		if c.Commands == nil {
			return errInvalidHistory
		}
		for _, command := range *c.Commands {
			if command.Name == "" {
				return errInvalidHistory
			}
		}
		h.thread.AvailableCommands = *c.Commands
	case "title":
		if c.Value == nil || len([]rune(*c.Value)) > 80 {
			return errInvalidHistory
		}
		h.thread.Title = *c.Value
	case "archive":
		if c.Value == nil || !domain.ValidTime(*c.Value) || h.thread.Running() {
			return errInvalidHistory
		}
		h.thread.ArchivedAt = domain.StringJSON(*c.Value)
	case "unarchive":
		if h.thread.Running() {
			return errInvalidHistory
		}
		h.thread.ArchivedAt = json.RawMessage("null")
	case "delete":
		if h.thread.Running() {
			return errInvalidHistory
		}
		h.deleted = true
	default:
		return errInvalidHistory
	}
	return nil
}

// RecentApprovalEvents uses the last recorded batch for each permission,
// including decisions on requests made earlier in a long-running turn.
func (tx *Tx) RecentApprovalEvents(limit int) []domain.Event {
	type record struct {
		at, turn string
		index    int
		event    domain.Event
	}
	var records []record
	seen := make(map[string]bool)
	for _, h := range tx.history {
		if h.deleted {
			continue
		}
		for _, turn := range h.thread.Turns {
			// Forks share the original turns.
			if len(turn.ApprovalTimes) == 0 || seen[turn.ID] {
				continue
			}
			seen[turn.ID] = true
			for i, at := range turn.ApprovalTimes {
				event := turn.Events[i]
				if source, _ := event["approvalSource"].(string); source != "" {
					records = append(records, record{at, turn.ID, i, event})
				}
			}
		}
	}
	sort.Slice(records, func(i, j int) bool {
		a, b := records[i], records[j]
		if a.at != b.at {
			return a.at > b.at
		}
		if a.turn != b.turn {
			return a.turn < b.turn
		}
		return a.index > b.index
	})
	records = records[:min(limit, len(records))]
	events := make([]domain.Event, 0, len(records))
	for _, r := range records {
		event := maps.Clone(r.event)
		event["requestId"] = fmt.Sprintf("%s:%d", r.turn, r.index)
		events = append(events, event)
	}
	return events
}

func toolFinished(event domain.Event) bool {
	if event["type"] != "tool" {
		return false
	}
	switch event["status"] {
	case "completed", "failed", "cancelled", "canceled":
		return true
	}
	return false
}

func validEvent(e domain.Event) bool {
	str := func(field string) bool { _, ok := e[field].(string); return ok }
	switch e["type"] {
	case "text", "thought":
		return str("text")
	case "raw":
		return str("line")
	case "tool":
		return str("name") && str("status")
	case "status":
		switch e["status"] {
		case "draft", "running", "idle", "error", "stopped", "waiting_permission", "needs_permission":
			return true
		}
	case "error":
		if !str("message") {
			return false
		}
		if e["kind"] != nil {
			k, ok := e["kind"].(string)
			if !ok || !domain.ValidErrorKind(domain.ErrorKind(k)) {
				return false
			}
		}
		if e["resetAt"] != nil && !str("resetAt") {
			return false
		}
		return true
	case "usage":
		switch e["used"].(type) {
		case json.Number, int, float64:
			return true
		}
	case "permission":
		// Model audit events must never be replayed as answerable requests.
		if e["autoApprovedReason"] == "model" {
			decision, ok := e["decision"].(string)
			if e["autoApproved"] != true || !ok || decision == "" {
				return false
			}
		}
		options, ok := e["options"].([]any)
		if !ok || !str("requestId") || !str("title") || (e["decision"] != nil && !str("decision")) {
			return false
		}
		for _, option := range options {
			fields, ok := option.(map[string]any)
			if !ok {
				return false
			}
			if _, valid := fields["optionId"].(string); !valid {
				return false
			}
			if _, valid := fields["name"].(string); !valid {
				return false
			}
		}
		return true
	}
	return false
}

func (tx *Tx) append(id string, at string, changes ...change) error {
	if err := tx.checkWriter(); err != nil {
		return err
	}
	item := batch{version, tx.store.machine, tx.seq + 1, id, at, changes}
	previous, exists := tx.history[id]
	if err := tx.apply(item); err != nil {
		return err
	}
	tx.historyDirty = true
	file := filepath.Join(tx.store.root, "history", item.MachineID, fileName(item.Seq))
	data, err := marshalLine(item)
	if err == nil {
		err = writeFile(file, data, true)
	}
	if err != nil {
		if exists {
			tx.history[id] = previous
		} else {
			delete(tx.history, id)
		}
		return err
	}
	tx.seq = item.Seq
	tx.recordBatch(item, data)
	if tx.applied == nil {
		tx.applied = map[string]uint64{}
	}
	tx.applied[item.MachineID] = item.Seq
	return nil
}
