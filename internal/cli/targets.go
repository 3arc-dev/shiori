package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/3arc-dev/shiori/internal/domain"
	"github.com/3arc-dev/shiori/internal/remote"
	"github.com/3arc-dev/shiori/internal/socketapi"
	"github.com/3arc-dev/shiori/internal/state"
	"github.com/3arc-dev/shiori/internal/wire"
)

type targetRef struct{ Name, DeviceID string }
type targetInfo struct {
	MachinePrefix string     `json:"machinePrefix,omitempty"`
	MachineName   string     `json:"machineName,omitempty"`
	Name          string     `json:"name"`
	MachineID     string     `json:"machineId"`
	DeviceID      string     `json:"deviceId"`
	Scope         wire.Scope `json:"scope"`
}

func describeTarget(t remote.Target) targetInfo {
	return targetInfo{t.MachinePrefix, t.MachineName, t.Name, t.MachineID, t.DeviceID, t.Scope}
}

type pairTargetRequest struct{ Name, URI, DeviceName string }

func pairTarget(ctx context.Context, store *state.Store, p pairTargetRequest) (targetInfo, error) {
	root := store.Root()
	if p.Name != "" {
		if _, err := remote.LoadTarget(root, p.Name); err == nil {
			return targetInfo{}, domain.Invalid("Target already exists. Remove it first")
		} else if !errors.Is(err, remote.ErrUnknownTarget) {
			return targetInfo{}, err
		}
	}
	offer, code, err := remote.ParseOffer(p.URI)
	if err != nil {
		return targetInfo{}, domain.Invalid("Invalid pairing URI")
	}
	client := remote.NewClient(offer)
	defer client.Close()
	t, err := client.Pair(ctx, code, p.DeviceName)
	if err != nil {
		var rpcErr *socketapi.Error
		if errors.As(err, &rpcErr) {
			switch rpcErr.Code {
			case "denied", "unauthorized", "invalid_params", "capacity":
				return targetInfo{}, rpcErr
			}
		}
		return targetInfo{}, fmt.Errorf("Pairing could not be confirmed. Check the receiving computer and revoke any new registration before pairing again: %v", err)
	}
	t.Name = p.Name
	if strings.EqualFold(t.MachineID, store.MachineID()) {
		// A code scanned on its issuing installation has a freshly recorded
		// local grant. A different issuer with our ID is a competing writer.
		issuedHere, checkErr := remote.IssuedHere(store, t)
		if checkErr != nil {
			return targetInfo{}, fmt.Errorf("Cannot verify the local device registry. Revoke device %s on the receiver and check for a duplicate machine ID before resuming work: %w", t.DeviceID, checkErr)
		}
		if issuedHere {
			return targetInfo{}, domain.Invalid(fmt.Sprintf("This computer cannot pair with itself. Revoke device %s here.", t.DeviceID))
		}
		return targetInfo{}, domain.Invalid(fmt.Sprintf("Duplicate machine ID. Revoke device %s on the other computer and run shiori doctor. %v", t.DeviceID, store.StopDuplicateWriter()))
	}
	if !state.CanonicalOwner(t.MachineID) {
		return targetInfo{}, domain.Invalid(fmt.Sprintf("Check for a duplicate machine ID. No target was saved. Revoke device %s on the receiving computer.", t.DeviceID))
	}
	if t.Name == "" {
		t.Name = "peer-" + t.MachineID
		existing, err := remote.ListTargets(root)
		if err != nil {
			return targetInfo{}, err
		}
		for _, other := range existing {
			if other.MachineID == t.MachineID {
				return targetInfo{}, domain.Invalid(fmt.Sprintf("Already connected to this machine. Revoke the new registration %s on the other machine.", t.DeviceID))
			}
		}
	}
	if t.MachinePrefix == "" {
		t.MachinePrefix = domain.DefaultMachinePrefix(t.MachineName)
	}
	config, err := readRemoteConfig(root)
	if err != nil {
		return targetInfo{}, err
	}
	next, err := initialMachineIdentity(store, config, p.DeviceName)
	if err != nil {
		return targetInfo{}, fmt.Errorf("Cannot set this machine's prefix. Revoke device %s on the receiving computer: %w", t.DeviceID, err)
	}
	prefixes, err := store.MachinePrefixes()
	if err != nil {
		return targetInfo{}, err
	}
	prefixes[store.MachineID()] = strings.ToLower(next.MachinePrefix)
	for owner, prefix := range prefixes {
		if owner != t.MachineID && t.MachinePrefix != "" && t.MachinePrefix == prefix {
			return targetInfo{}, domain.Invalid(fmt.Sprintf("Machine prefix already in use. Change one prefix and revoke device %s on the receiving computer before pairing again.", t.DeviceID))
		}
	}
	if next != config {
		if err := saveRemoteConfig(store, config, next); err != nil {
			return targetInfo{}, fmt.Errorf("Cannot save this machine's prefix. Revoke device %s on the receiving computer: %w", t.DeviceID, err)
		}
	}
	if err := remote.SaveTarget(root, t); err != nil {
		return targetInfo{}, fmt.Errorf("Could not save target. Revoke device %s on the receiving computer: %w", t.DeviceID, err)
	}
	return describeTarget(t), nil
}

func targetDisplayName(store *state.Store, t remote.Target) string {
	if status, err := store.ReadSyncStatus(t.DeviceID, t.Name, t.MachineID); err == nil && remote.ValidDeviceName(status.MachineName) {
		return status.MachineName
	}
	if remote.ValidDeviceName(t.MachineName) {
		return t.MachineName
	}
	return t.Name
}

func selectedTarget(store *state.Store, ref targetRef) (remote.Target, error) {
	t, err := remote.LoadTarget(store.Root(), ref.Name)
	if err != nil {
		return remote.Target{}, err
	}
	if ref.DeviceID != t.DeviceID {
		return remote.Target{}, domain.ErrConflict
	}
	return t, nil
}

type targetProject struct {
	Branch string `json:"branch,omitempty"`
	ID     string `json:"id"`
	Name   string `json:"name"`
	Cwd    string `json:"cwd"`
}
type targetOverviewSession struct {
	targetSession
	Cwd string `json:"cwd,omitempty"`
}
type targetSession struct {
	ID       string `json:"id"`
	Title    string `json:"title"`
	Provider string `json:"provider"`
	Status   string `json:"status"`
}
type targetOverview struct {
	MachineID string                  `json:"machineId"`
	Scope     wire.Scope              `json:"scope"`
	Projects  []targetProject         `json:"projects"`
	Sessions  []targetOverviewSession `json:"sessions"`
}

func checkTarget(ctx context.Context, t remote.Target) (any, error) {
	client := remote.NewClient(t)
	defer client.Close()
	var status statusReport
	if err := client.RPC(ctx, "app.status", nil, &status); err != nil {
		return nil, err
	}
	scope := wire.Scope(status.DeviceScope)
	if status.MachineID != t.MachineID || !scope.Covers(wire.ReadOnly) {
		return nil, domain.Invalid("Check the target identity and pair again")
	}
	out := targetOverview{MachineID: t.MachineID, Scope: scope}
	if err := client.RPC(ctx, "projects.list", nil, &out.Projects); err != nil {
		return nil, err
	}
	var sessions []struct {
		targetOverviewSession
		OwnerMachineID string
		ReadOnly       bool
		ArchivedAt     *string
	}
	if err := client.RPC(ctx, "threads.list", nil, &sessions); err != nil {
		return nil, err
	}
	for _, s := range sessions {
		if !s.ReadOnly && s.ArchivedAt == nil && s.OwnerMachineID == t.MachineID {
			out.Sessions = append(out.Sessions, s.targetOverviewSession)
		}
	}
	return out, nil
}

type targetRun struct {
	targetRef
	ProjectID, Provider, PermissionMode, Prompt string
	Draft                                       *socketDraft
}
type targetSent struct {
	ID      string `json:"id"`
	Sent    bool   `json:"sent"`
	Problem string `json:"problem,omitempty"`
}

func runOnTarget(ctx context.Context, t remote.Target, p targetRun) (any, error) {
	if p.Draft == nil {
		p.Draft = &socketDraft{Provider: p.Provider, Prompt: p.Prompt}
	}
	if p.Provider != "" && p.Provider != p.Draft.Provider {
		return nil, domain.Invalid("Conflicting providers")
	}
	p.Provider = p.Draft.Provider
	if !domain.ValidID(p.ProjectID) || (strings.TrimSpace(p.Draft.Prompt) == "" && len(p.Draft.Attachments) == 0) || !domain.ValidProvider(p.Provider) ||
		!(p.PermissionMode == "inherit" || state.ExplicitRemoteMode(p.Provider, p.PermissionMode)) {
		return nil, domain.Invalid("Choose a project, provider and remote permission mode, and enter a prompt")
	}
	client := remote.NewClient(t)
	defer client.Close()
	draft := map[string]any{"projectId": p.ProjectID, "permissionMode": p.PermissionMode, "draft": p.Draft}
	var created mutationResult
	if err := client.RPC(ctx, "threads.createDraft", draft, &created); err != nil {
		return nil, fmt.Errorf("Draft creation failed or the reply was lost. Check the target's sessions before trying again. %v", err)
	}
	if !domain.ValidID(created.ID) || created.DraftGeneration == 0 {
		return nil, errors.New("Invalid draft reply. Check the target's sessions before trying again")
	}
	return sendTargetDraft(ctx, client, created.ID, created.DraftGeneration), nil
}

// Once a draft exists, return its ID even on a missing acknowledgement.
// Returning an RPC error here would discard the only recovery handle.
func sendTargetDraft(ctx context.Context, client *remote.Client, id string, generation uint64) targetSent {
	var sent mutationResult
	err := client.RPC(ctx, "threads.send", map[string]any{"id": id, "draftGeneration": generation}, &sent)
	if err != nil || sent.ID != id {
		result := targetSent{ID: id, Problem: "Send failed or the reply was lost. Inspect this session on the target before trying again."}
		if err != nil {
			result.Problem += " " + err.Error()
		}
		return result
	}
	return targetSent{ID: id, Sent: true}
}

type targetOption struct {
	Kind     string `json:"kind,omitempty"`
	OptionID string `json:"optionId"`
	Name     string `json:"name"`
}
type targetApproval struct {
	Masked                  bool           `json:"masked,omitempty"`
	ApprovalSource          string         `json:"approvalSource,omitempty"`
	ApprovalDanger          *int           `json:"approvalDanger,omitempty"`
	ApprovalDangerThreshold *int           `json:"approvalDangerThreshold,omitempty"`
	ApprovalSummary         string         `json:"approvalSummary,omitempty"`
	ApprovalReason          string         `json:"approvalReason,omitempty"`
	RequestID               string         `json:"requestId"`
	Title                   string         `json:"title"`
	Command                 string         `json:"command,omitempty"`
	Options                 []targetOption `json:"options"`
}
type targetDetails struct {
	targetSession
	TurnID    string           `json:"turnId,omitempty"`
	CanAnswer bool             `json:"canAnswer"`
	Output    string           `json:"output,omitempty"`
	Truncated bool             `json:"truncated"`
	Approvals []targetApproval `json:"approvals"`
}

func (t mobileTurn) output() string {
	var output strings.Builder
	for _, e := range t.Events {
		if e["type"] == "text" {
			text, _ := e["text"].(string)
			output.WriteString(text)
		}
	}
	return output.String()
}

type ownerSession struct {
	Model, Effort, LatestTurnID                                      string
	Fast, HasMoreTurns, SupportsContinuationSettings, SupportsRewind bool
	Draft                                                            *mobileDraft
	targetSession
	OwnerMachineID, CurrentTurnID, PermissionMode, RewindTurnID, ExecutionBlock string
	DeviceScope                                                                 wire.Scope
	ReadOnly, CanAnswerPermission, CanStop                                      bool
	ArchivedAt                                                                  *string
	CrashRecovery                                                               *domain.CrashRecovery
	QueuedMessages                                                              []struct{}
	DraftGeneration                                                             uint64
	Turns                                                                       []mobileTurn
}

func readOwnerSession(ctx context.Context, client *remote.Client, t remote.Target, id string) (ownerSession, error) {
	var detail ownerSession
	if err := client.RPC(ctx, "threads.getMobile", map[string]string{"id": id}, &detail); err != nil {
		return ownerSession{}, err
	}
	if detail.ID != id || detail.OwnerMachineID != t.MachineID || detail.ReadOnly {
		return ownerSession{}, domain.ErrConflict
	}
	return detail, nil
}

func showTargetSession(ctx context.Context, t remote.Target, id string) (any, error) {
	if !domain.ValidID(id) {
		return nil, domain.Invalid("Invalid session ID")
	}
	client := remote.NewClient(t)
	defer client.Close()
	detail, err := readOwnerSession(ctx, client, t, id)
	if err != nil {
		return nil, err
	}
	return detail.latest(), nil
}

func (detail ownerSession) latest() targetDetails {
	result := targetDetails{targetSession: detail.targetSession}
	if len(detail.Turns) == 0 {
		return result
	}
	turn := detail.Turns[len(detail.Turns)-1]
	result.TurnID = turn.ID
	result.Truncated = turn.Truncated
	result.CanAnswer = detail.CanAnswerPermission && detail.ArchivedAt == nil && detail.Status == "waiting_permission" && domain.ValidID(turn.ID) && (detail.CurrentTurnID == "" || detail.CurrentTurnID == turn.ID)
	for _, event := range turn.Events {
		if event["type"] != "permission" || event["autoApproved"] == true || event["decision"] != nil || detail.Status != "waiting_permission" {
			continue
		}
		var item struct {
			targetApproval
			AppName, BundleID, ServerName string
		}
		raw, err := json.Marshal(event)
		if err != nil || json.Unmarshal(raw, &item) != nil || !domain.ValidID(item.RequestID) {
			continue
		}
		approval := item.targetApproval
		score, limit := approval.ApprovalDanger, approval.ApprovalDangerThreshold
		if score == nil || limit == nil || *score < 0 || *score > 100 || *limit < 0 || *limit > 100 {
			approval.ApprovalDanger, approval.ApprovalDangerThreshold = nil, nil
		}
		for _, v := range []string{item.AppName, item.BundleID, item.ServerName} {
			if v != "" {
				approval.Title += " · " + v
			}
		}
		result.Approvals = append(result.Approvals, approval)
	}
	result.Output = turn.output()
	return result
}

func registerTargetMethods(s *state.Store, syncer *remote.SyncManager, methods socketapi.Methods) {
	registerHandoffMethods(s, methods)
	registerLiveMethods(s, methods)
	methods["targets.list"] = handle(func(_ context.Context, _ struct{}) (any, error) {
		targets, err := remote.ListTargets(s.Root())
		if err != nil {
			return nil, err
		}
		prefixes, err := s.MachinePrefixes()
		if err != nil {
			return nil, err
		}
		result := make([]targetInfo, 0, len(targets))
		for _, t := range targets {
			t.MachinePrefix = prefixes[t.MachineID]
			t.MachineName = targetDisplayName(s, t)
			result = append(result, describeTarget(t))
		}
		return result, nil
	})
	methods["targets.pair"] = handle(func(ctx context.Context, p pairTargetRequest) (any, error) {
		target, err := pairTarget(ctx, s, p)
		if err == nil && p.Name == "" {
			if _, err = syncer.Set(target.Name, target.DeviceID, true); err != nil {
				return nil, fmt.Errorf("Connected, but automatic history sync failed: %w", err)
			}
		}
		return target, err
	})
	methods["targets.remove"] = handle(func(_ context.Context, p targetRef) (any, error) {
		return struct{}{}, syncer.Remove(p.Name, p.DeviceID)
	})
	methods["targets.check"] = handle(func(ctx context.Context, p targetRef) (any, error) {
		t, err := selectedTarget(s, p)
		if err != nil {
			return nil, err
		}
		return checkTarget(ctx, t)
	})
	methods["targets.run"] = handle(func(ctx context.Context, p targetRun) (any, error) {
		t, err := selectedTarget(s, p.targetRef)
		if err != nil {
			return nil, err
		}
		return runOnTarget(ctx, t, p)
	})
	methods["targets.session"] = handle(func(ctx context.Context, p struct {
		targetRef
		ID string
	}) (any, error) {
		t, err := selectedTarget(s, p.targetRef)
		if err != nil {
			return nil, err
		}
		return showTargetSession(ctx, t, p.ID)
	})
	methods["targets.answer"] = handle(func(ctx context.Context, p struct {
		targetRef
		ID, TurnID, RequestID, OptionID string
	}) (any, error) {
		t, err := selectedTarget(s, p.targetRef)
		if err != nil {
			return nil, err
		}
		cl := remote.NewClient(t)
		defer cl.Close()
		err = cl.RPC(ctx, "threads.answerPermission", map[string]string{"id": p.ID, "turnId": p.TurnID, "requestId": p.RequestID, "optionId": p.OptionID}, nil)
		if err != nil {
			return nil, fmt.Errorf("Approval response failed or reply lost. Inspect session %s on the target before trying again. %w", p.ID, err)
		}
		return struct{}{}, nil
	})
}
