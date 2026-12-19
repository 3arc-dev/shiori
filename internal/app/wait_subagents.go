package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"
	"unicode/utf8"

	"github.com/3arc-dev/shiori/internal/domain"
	"github.com/3arc-dev/shiori/internal/state"
)

const (
	MaxSubsessionWaitIDs      = 4
	DefaultSubsessionWaitSecs = 20
	MaxSubsessionWaitSecs     = 30
	maxSubagentAnswerBytes    = 64 * 1024
)

type SubsessionResult struct {
	ThreadID  string `json:"sessionId"`
	TurnID    string `json:"turnId,omitempty"`
	Status    string `json:"status"`
	Answer    string `json:"answer,omitempty"`
	Error     string `json:"error,omitempty"`
	Truncated bool   `json:"truncated,omitempty"`
}

func handleWaitSubagentsMCP(ctx context.Context, arguments map[string]json.RawMessage, store *state.Store, threadID, instance string) (any, *acpError) {
	for key := range arguments {
		if key != "ids" && key != "timeout_seconds" {
			return nil, &acpError{Code: -32602, Message: "wait_subsessions received an unknown argument: " + key}
		}
	}
	var ids []string
	if json.Unmarshal(arguments["ids"], &ids) != nil || len(ids) < 1 || len(ids) > MaxSubsessionWaitIDs {
		return nil, &acpError{Code: -32602, Message: "ids must contain 1 to 4 full session IDs"}
	}
	seen := make(map[string]bool, len(ids))
	for _, id := range ids {
		if !domain.ValidID(id) || seen[id] {
			return nil, &acpError{Code: -32602, Message: "ids must contain distinct valid full session IDs"}
		}
		seen[id] = true
	}
	timeout := DefaultSubsessionWaitSecs
	if raw, ok := arguments["timeout_seconds"]; ok {
		var value *int
		if json.Unmarshal(raw, &value) != nil || value == nil || *value < 0 || *value > MaxSubsessionWaitSecs {
			return nil, &acpError{Code: -32602, Message: "timeout_seconds must be an integer between 0 and 30"}
		}
		timeout = *value
	}
	results, err := WaitSubsessions(ctx, store, ids, time.Duration(timeout)*time.Second, func(tx *state.Tx) error {
		if err := tx.ValidateActiveRunInstance(threadID, instance); err != nil {
			return fmt.Errorf("could not verify active source run: %w", err)
		}
		return nil
	})
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return draftMCPContent("Wait cancelled.", true), nil
	}
	if err != nil {
		return draftMCPContent(err.Error(), true), nil
	}
	return subagentResultsContent(results), nil
}

// WaitSubsessions reads first-turn results. MCP validates its source run in every snapshot.
func WaitSubsessions(ctx context.Context, store *state.Store, ids []string, timeout time.Duration, validateSource func(*state.Tx) error) ([]SubsessionResult, error) {
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	for {
		results, ready, err := readSubagentResults(store, ids, validateSource)
		if err != nil || ready || timeout == 0 {
			return results, err
		}
		timer := time.NewTimer(200 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil, ctx.Err()
		case <-deadline.C:
			timer.Stop()
			// Read once more at the deadline, without holding the lock while waiting.
			results, _, err = readSubagentResults(store, ids, validateSource)
			return results, err
		case <-timer.C:
		}
	}
}

func readSubagentResults(store *state.Store, ids []string, validateSource func(*state.Tx) error) ([]SubsessionResult, bool, error) {
	results := make([]SubsessionResult, 0, len(ids))
	ready := false
	err := store.Read(func(tx *state.Tx) error {
		if validateSource != nil {
			if err := validateSource(tx); err != nil {
				return err
			}
		}
		for _, id := range ids {
			record, err := tx.Subagent(id)
			if err != nil {
				return err
			}
			if record == nil {
				return fmt.Errorf("subsession not found: %s", id)
			}
			result := SubsessionResult{ThreadID: id, Status: "starting"}
			if record.Status == "failed" {
				result.Status, result.Error = "error", record.Failure
			} else {
				child, err := tx.Get(id, nil)
				if err != nil && !(record.Status == "reserved" && errors.Is(err, domain.ErrNotFound)) {
					return err
				}
				if err == nil && len(child.Turns) > 0 {
					turn := child.Turns[0]
					if turn.ID != record.FirstTurnID {
						return fmt.Errorf("subsession %s first turn does not match reservation", id)
					}
					result.TurnID, result.Status = turn.ID, turn.Status
					if turn.Status == "running" && child.Status == "waiting_permission" && len(child.Turns) == 1 {
						result.Status = "waiting_permission"
					}
					if turn.Status == "completed" {
						result.Answer = domain.TurnText(turn)
					}
					if turn.Status == "error" || turn.Status == "stopped" || turn.Status == "needs_permission" {
						_, result.Error, _ = domain.ResolveTurnError(turn)
					}
				}
			}
			if result.Status != "starting" && result.Status != "running" {
				ready = true
			}
			results = append(results, result)
		}
		return nil
	})
	return results, ready, err
}

func subagentResultsContent(results []SubsessionResult) any {
	remaining := maxSubagentAnswerBytes
	for i := range results {
		answer := results[i].Answer
		if len(answer) > remaining {
			end := remaining
			for end > 0 && !utf8.RuneStart(answer[end]) {
				end--
			}
			results[i].Answer, results[i].Truncated = answer[:end], true
		}
		remaining -= len(results[i].Answer)
	}
	encoded, _ := json.Marshal(map[string]any{"subsessions": results})
	return draftMCPContent(string(encoded), false)
}
