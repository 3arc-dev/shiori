package cli

import (
	"encoding/json"
	"fmt"
	"github.com/3arc-dev/shiori/internal/app"
	"strconv"
	"unicode/utf8"

	"github.com/3arc-dev/shiori/internal/domain"
)

const (
	mobileTurnLimit     = 256 << 10
	mobileResponseLimit = 4 << 20
	mobileTextLimit     = 32 << 10
	// A valid RFC3339 timestamp is bounded; anything longer is not one.
	mobileTimestampLimit  = 64
	mobileInitialTurns    = 3
	mobileTurnPageDefault = 10
	mobileTurnPageMax     = 20
)

type mobileAttachment struct {
	Type string `json:"type"`
	Size int    `json:"size"`
}

type mobileDraft struct {
	Attachments []mobileAttachment `json:"attachments,omitempty"`
	Prompt      string             `json:"prompt"`
	Provider    string             `json:"provider"`
	Model       *string            `json:"model"`
	Effort      json.RawMessage    `json:"effort,omitempty"`
	Fast        bool               `json:"fast,omitempty"`
}

type mobileTurn struct {
	Attachments  []mobileAttachment `json:"attachments,omitempty"`
	ID           string             `json:"id"`
	Prompt       string             `json:"prompt"`
	SentAt       string             `json:"sentAt"`
	Events       []domain.Event     `json:"events"`
	Status       string             `json:"status"`
	ErrorKind    domain.ErrorKind   `json:"errorKind,omitempty"`
	Error        string             `json:"error,omitempty"`
	ErrorResetAt string             `json:"errorResetAt,omitempty"`
	Truncated    bool               `json:"truncated,omitempty"`
}

type mobileDetails struct {
	SupportsContinuationSettings bool               `json:"supportsContinuationSettings,omitempty"`
	SupportsRewind               bool               `json:"supportsRewind,omitempty"`
	LatestTurnID                 string             `json:"latestTurnId,omitempty"`
	DeviceScope                  domain.RemoteScope `json:"deviceScope,omitempty"`
	ExecutionBlock               string             `json:"executionBlock,omitempty"`
	HasMoreTurns                 bool               `json:"hasMoreTurns,omitempty"`
	NextCursor                   string             `json:"nextCursor,omitempty"`
	domain.Thread
	executionInfo
	DraftGeneration   uint64             `json:"draftGeneration"`
	FinishedTurnCount int                `json:"finishedTurnCount"`
	Project           *domain.ProjectRef `json:"project"`
	ThinkingSince     string             `json:"thinkingSince,omitempty"`
	RunningTools      []domain.Event     `json:"runningTools,omitempty"`
	CritConnection    string             `json:"critConnection,omitempty"`
	Turns             []mobileTurn       `json:"turns"`
	Draft             *mobileDraft       `json:"draft"`
	Truncated         bool               `json:"truncated,omitempty"`
}

type mobileTurnPage struct {
	ThreadID     string       `json:"threadId"`
	Turns        []mobileTurn `json:"turns"`
	HasMoreTurns bool         `json:"hasMoreTurns"`
	NextCursor   string       `json:"nextCursor,omitempty"`
}

func mobileAttachments(in []domain.Attachment) []mobileAttachment {
	var out []mobileAttachment
	for _, a := range in {
		if len(a.Image) > 0 {
			out = append(out, mobileAttachment{Type: "image", Size: len(a.Image)})
		} else {
			out = append(out, mobileAttachment{Type: "text", Size: len(a.Text)})
		}
	}
	return out
}

func mobileText(s string, truncated *bool) string {
	if len(s) <= mobileTextLimit {
		return s
	}
	*truncated = true
	end := mobileTextLimit
	for end > 0 && !utf8.RuneStart(s[end]) {
		end--
	}
	return s[:end]
}

func mobileRawThought(e domain.Event, truncated *bool) domain.Event {
	line, ok := e["line"].(string)
	if !ok || line == "" {
		return nil
	}
	var obj map[string]any
	if err := json.Unmarshal([]byte(line), &obj); err != nil {
		return nil
	}
	update := obj
	if _, ok := update["sessionUpdate"].(string); !ok {
		params, _ := obj["params"].(map[string]any)
		update, _ = params["update"].(map[string]any)
	}
	if update["sessionUpdate"] != "agent_thought_chunk" {
		return nil
	}
	content, _ := update["content"].(map[string]any)
	if content["type"] != "text" {
		return nil
	}
	text, _ := content["text"].(string)
	if text == "" {
		return nil
	}
	return domain.Event{"type": "thought", "text": mobileText(text, truncated)}
}

func mobileFileChanges(raw any, truncated *bool) []any {
	items, ok := raw.([]any)
	if !ok || len(items) == 0 {
		return nil
	}
	const maxChanges = 50
	if len(items) > maxChanges {
		items = items[:maxChanges]
		*truncated = true
	}
	out := make([]any, 0, len(items))
	for _, entry := range items {
		m, ok := entry.(map[string]any)
		if !ok {
			continue
		}
		path, ok := m["path"].(string)
		if !ok || path == "" {
			continue
		}
		clean := map[string]any{"path": mobileText(path, truncated)}
		switch kind := m["kind"].(type) {
		case string:
			if kind != "" {
				clean["kind"] = mobileText(kind, truncated)
			}
		case map[string]any:
			if t, ok := kind["type"].(string); ok && t != "" {
				clean["kind"] = map[string]any{"type": mobileText(t, truncated)}
			}
		}
		out = append(out, clean)
	}
	return out
}

// mobileEvent keeps display fields only; raw events and arbitrary nested data never leave the process.
func mobileEvent(e domain.Event, truncated *bool) domain.Event {
	if e["type"] == "raw" {
		return mobileRawThought(e, truncated)
	}
	if e["type"] == "permission" && e["autoApprovedReason"] == "model" {
		if e["autoApproved"] != true {
			*truncated = true
			return nil
		}
		return mobileModelApproval(e, truncated)
	}
	out := domain.Event{}
	copyApprovalScores(out, e)
	for _, key := range []string{"type", "text", "name", "status", "input", "output", "message", "kind", "resetAt", "startedAt", "title", "requestId", "decision", "appName", "bundleId", "serverName", "approvalSummary", "approvalReason", "used", "size"} {
		switch v := e[key].(type) {
		case string:
			out[key] = mobileText(v, truncated)
		case float64, int, json.Number, bool:
			out[key] = v
		case map[string]any:
			if key != "input" {
				continue
			}
			fields := map[string]any{}
			for _, k := range []string{"command", "cmd", "CommandLine", "path", "Path", "file_path", "image_path", "displayName", "pattern", "Pattern", "query", "Query", "url"} {
				if s, ok := v[k].(string); ok {
					fields[k] = mobileText(s, truncated)
				}
			}
			if e["name"] == "file_change" {
				if changes := mobileFileChanges(v["changes"], truncated); len(changes) > 0 {
					fields["changes"] = changes
				}
			}
			out[key] = fields
		case []any:
			if key != "input" || e["name"] != "file_change" {
				continue
			}
			if changes := mobileFileChanges(v, truncated); len(changes) > 0 {
				out[key] = changes
			}
		}
	}
	if e["type"] == "permission" && e["autoApproved"] == true {
		out["autoApproved"] = true
		if _, ok := out["decision"]; !ok {
			out["decision"] = "automatic"
		}
		if reason, ok := e["autoApprovedReason"].(string); ok && (reason == "allowed_list" || reason == "turn" || reason == "read_only") {
			out["autoApprovedReason"] = reason
		}
	}
	return out
}

func copyApprovalScores(out, event domain.Event) {
	if danger, threshold := app.ApprovalScores(event); danger != nil {
		out["approvalDanger"], out["approvalDangerThreshold"] = *danger, *threshold
	}
}

func mobileModelApproval(e domain.Event, truncated *bool) domain.Event {
	out := domain.Event{"type": "permission", "title": "Model decision", "options": []any{}, "decision": "unknown", "autoApproved": true, "autoApprovedReason": "model", "model": "redacted"}
	copyApprovalScores(out, e)
	if decision, ok := e["decision"].(string); ok {
		switch decision {
		case "allow_once", "accept", "decline", "cancelled":
			out["decision"] = decision
		default:
			*truncated = true
		}
	} else {
		*truncated = true
	}
	if e["reasonCode"] == "allowed" {
		out["reasonCode"] = "allowed"
	} else {
		*truncated = true
	}
	if id, ok := e["requestId"].(string); ok && domain.ValidMachineID(id) {
		out["requestId"] = id
	} else {
		*truncated = true
	}
	if command, ok := e["command"].(string); ok && command != "" {
		out["command"] = mobileText(command, truncated)
	}
	if model, ok := e["model"].(string); ok {
		switch model {
		case "redacted", "gpt-4.1-mini", "gpt-4.1-nano", "gpt-4o-mini", "gemini-2.5-flash", "gemini-2.5-flash-lite":
			out["model"] = model
		default:
			*truncated = true
		}
	}
	if ts, ok := e["timestamp"].(string); ok && len(ts) <= mobileTimestampLimit && domain.ValidTime(ts) {
		out["timestamp"] = ts
	} else {
		*truncated = true
	}
	if outcome, ok := e["outcome"].(string); ok {
		switch outcome {
		case "decision_recorded", "response_sent", "completed", "outcome_unknown", "manual":
			out["outcome"] = outcome
		default:
			*truncated = true
		}
	}
	var latency int64
	var err error
	switch n := e["latencyMs"].(type) {
	case json.Number:
		latency, err = n.Int64()
	case float64:
		latency, err = strconv.ParseInt(strconv.FormatFloat(n, 'f', -1, 64), 10, 64)
	case int:
		latency = int64(n)
	case int64:
		latency = n
	default:
		err = fmt.Errorf("invalid latency")
	}
	if err == nil && latency >= 0 && latency <= 86400000 {
		out["latencyMs"] = latency
	} else {
		*truncated = true
	}
	return out
}

func mobileSize(v any) (int, error) { b, err := json.Marshal(v); return len(b), err }

// makeMobileDetails is a pure projection. An error means mandatory metadata or
// the complete pending permission cannot fit within the advertised limits.
func makeMobileDetails(detail threadDetails) (mobileDetails, error) {
	result := mobileDetails{Thread: detail.Thread, executionInfo: detail.executionInfo, DraftGeneration: detail.DraftGeneration, Project: detail.Project, ThinkingSince: detail.ThinkingSince, Turns: []mobileTurn{}}
	result.Thread.Turns, result.Thread.Draft, result.Thread.QueuedMessages = nil, nil, nil
	for _, msg := range detail.QueuedMessages {
		result.Thread.QueuedMessages = append(result.Thread.QueuedMessages, domain.QueuedMessage{
			ID: msg.ID, Prompt: mobileText(msg.Prompt, &result.Truncated), CreatedAt: msg.CreatedAt,
		})
	}
	if turn := runningTurn(detail.Thread); turn != nil {
		if result.ThinkingSince == "" {
			result.ThinkingSince = turn.ThinkingSince
		}
		tools, critConn := runningToolSummary(turn)
		if len(tools) > 0 {
			projected := make([]domain.Event, 0, len(tools))
			for _, tool := range tools {
				if item := mobileEvent(tool, &result.Truncated); item != nil {
					projected = append(projected, item)
				}
			}
			result.RunningTools = projected
		}
		result.CritConnection = critConn
	}
	if d := detail.Draft; d != nil {
		result.Draft = &mobileDraft{Attachments: mobileAttachments(d.Attachments), Prompt: mobileText(d.Prompt, &result.Truncated), Provider: d.Provider, Model: d.Model, Effort: d.Effort, Fast: d.Fast}
	}
	turns := detail.Turns
	result.FinishedTurnCount = len(turns)
	if len(turns) > 0 && turns[len(turns)-1].Status == "running" {
		result.FinishedTurnCount--
	}
	if len(turns) > mobileInitialTurns {
		turns = turns[len(turns)-mobileInitialTurns:]
		result.Truncated = true
		result.HasMoreTurns = true
		result.NextCursor = turns[0].ID
	}
	for ti, t := range turns {
		mt, err := projectMobileTurn(t, ti == len(turns)-1 && detail.Status == "waiting_permission")
		if err != nil {
			return mobileDetails{}, err
		}
		result.Truncated = result.Truncated || mt.Truncated
		result.Turns = append(result.Turns, mt)
	}
	if n, err := mobileSize(result); err != nil || n > mobileResponseLimit {
		return mobileDetails{}, fmt.Errorf("mobile response metadata exceeds limit: %v", err)
	}
	return result, nil
}

func projectMobileTurn(t domain.Turn, includePendingPermission bool) (mobileTurn, error) {
	mt := mobileTurn{Attachments: mobileAttachments(t.Attachments), ID: t.ID, SentAt: t.SentAt, Status: t.Status, ErrorKind: t.ErrorKind, ErrorResetAt: t.ErrorResetAt, Events: []domain.Event{}}
	mt.Prompt = mobileText(t.Prompt, &mt.Truncated)
	mt.Error = mobileText(t.Error, &mt.Truncated)
	// Reserve all unresolved, non-auto-approved permissions before adding optional events.
	reservedPermissions := map[int]domain.Event{}
	if includePendingPermission {
		for i, e := range t.Events {
			if e["type"] != "permission" || e["decision"] != nil || e["autoApproved"] == true || e["autoApprovedReason"] == "model" {
				continue
			}
			permission := domain.Event{"type": "permission"}
			masked := e["masked"] == true || e["approvalSource"] == "secret"
			if masked {
				permission["masked"] = true
				if source, ok := e["approvalSource"].(string); ok && (source == "model" || source == "secret") {
					permission["approvalSource"] = source
				}
			}
			if !masked {
				copyApprovalScores(permission, e)
				if context := e["approvalContext"]; context != nil {
					// Live events use a typed context, while replayed events use JSON maps.
					// Project both through the same allowlist without forwarding local script details.
					var hints struct {
						Justification string   `json:"justification,omitempty"`
						Steps         []string `json:"steps,omitempty"`
					}
					if data, err := json.Marshal(context); err == nil && json.Unmarshal(data, &hints) == nil &&
						(hints.Justification != "" || len(hints.Steps) > 0) {
						permission["approvalContext"] = hints
					}
				}
			}
			if requestID, ok := e["requestId"].(string); ok && domain.ValidID(requestID) {
				permission["requestId"] = requestID
			}
			for _, key := range []string{"title", "appName", "bundleId", "serverName", "command", "approvalSummary", "approvalReason"} {
				if masked && key != "title" && key != "approvalReason" {
					continue
				}
				if value, ok := e[key].(string); ok {
					permission[key] = value
				}
			}
			options, _ := e["options"].([]any)
			cleanOptions := make([]any, 0, len(options))
			for _, raw := range options {
				option, _ := raw.(map[string]any)
				if masked && option["kind"] != "reject_once" {
					continue
				}
				clean := map[string]any{}
				for _, key := range []string{"optionId", "name", "kind"} {
					if value, ok := option[key].(string); ok {
						clean[key] = value
					}
				}
				cleanOptions = append(cleanOptions, clean)
			}
			permission["options"] = cleanOptions
			reservedPermissions[i] = permission
			mt.Events = append(mt.Events, permission)
		}
	}
	// Reserve the truncation flag and pending permissions before budgeting the
	// optional events. Count their encoded size once, including separators.
	truncated := mt.Truncated
	mt.Truncated = true
	size, err := mobileSize(mt)
	if err == nil && size > mobileTurnLimit && len(mt.Events) > 0 {
		// Additional explanations must never displace the pending commands or choices.
		for _, permission := range mt.Events {
			delete(permission, "approvalContext")
		}
		truncated = true
		size, err = mobileSize(mt)
	}
	if err != nil || size > mobileTurnLimit {
		return mobileTurn{}, fmt.Errorf("mobile turn metadata or pending permission exceeds limit: %v", err)
	}
	mt.Truncated = truncated
	count := len(mt.Events)
	mt.Events = mt.Events[:0]
	for i, event := range t.Events {
		if permission, ok := reservedPermissions[i]; ok {
			mt.Events = append(mt.Events, permission)
			continue
		}
		changed := false
		item := mobileEvent(event, &changed)
		if item == nil {
			mt.Truncated = mt.Truncated || changed
			continue
		}
		n, err := mobileSize(item)
		if err != nil {
			return mobileTurn{}, err
		}
		if count != 0 {
			n++
		}
		if size+n > mobileTurnLimit {
			mt.Truncated = true
			continue
		}
		size += n
		count++
		mt.Events = append(mt.Events, item)
		mt.Truncated = mt.Truncated || changed
	}
	return mt, nil
}

// makeMobileTurnPage returns older turns strictly before beforeTurnID in chronological order.
func makeMobileTurnPage(detail threadDetails, beforeTurnID string, limit int) (mobileTurnPage, error) {
	idx := -1
	for i, t := range detail.Turns {
		if t.ID == beforeTurnID {
			idx = i
			break
		}
	}
	if idx < 0 {
		return mobileTurnPage{}, domain.Invalid("Turn not found")
	}
	if idx == 0 {
		return mobileTurnPage{ThreadID: detail.ID, Turns: []mobileTurn{}, HasMoreTurns: false}, nil
	}
	if limit <= 0 {
		limit = mobileTurnPageDefault
	}
	if limit > mobileTurnPageMax {
		limit = mobileTurnPageMax
	}
	start := idx - limit
	if start < 0 {
		start = 0
	}
	// Project from newest-in-page backwards so response limit never creates a gap.
	reversed := make([]mobileTurn, 0, idx-start)
	page := mobileTurnPage{ThreadID: detail.ID, Turns: []mobileTurn{}}
	baseSize, err := mobileSize(page)
	if err != nil {
		return mobileTurnPage{}, err
	}
	// Reserve overhead for hasMoreTurns/nextCursor fields.
	size := baseSize + 128
	for i := idx - 1; i >= start; i-- {
		mt, err := projectMobileTurn(detail.Turns[i], false)
		if err != nil {
			return mobileTurnPage{}, err
		}
		n, err := mobileSize(mt)
		if err != nil {
			return mobileTurnPage{}, err
		}
		if len(reversed) > 0 {
			n++
		}
		if len(reversed) > 0 && size+n > mobileResponseLimit {
			break
		}
		size += n
		reversed = append(reversed, mt)
	}
	turns := make([]mobileTurn, len(reversed))
	for i := range reversed {
		turns[i] = reversed[len(reversed)-1-i]
	}
	actualStart := idx - len(turns)
	hasMore := actualStart > 0
	nextCursor := ""
	if hasMore && len(turns) > 0 {
		nextCursor = turns[0].ID
	}
	page = mobileTurnPage{
		ThreadID:     detail.ID,
		Turns:        turns,
		HasMoreTurns: hasMore,
		NextCursor:   nextCursor,
	}
	if n, err := mobileSize(page); err != nil || n > mobileResponseLimit {
		return mobileTurnPage{}, fmt.Errorf("mobile turn page exceeds limit: %v", err)
	}
	return page, nil
}
