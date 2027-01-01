package cli

import (
	"context"
	"encoding/json"
	"time"

	"github.com/3arc-dev/shiori/internal/app"
	"github.com/3arc-dev/shiori/internal/domain"
	"github.com/3arc-dev/shiori/internal/remote"
	"github.com/3arc-dev/shiori/internal/socketapi"
	"github.com/3arc-dev/shiori/internal/state"
)

// remoteMutationMethods restricts inputs before invoking the same transactions as the desktop.
func (c *commandLine) remoteMutationMethods(ui *app.UI, methods socketapi.Methods) socketapi.Methods {
	invalid := func() (any, *socketapi.Error) {
		return nil, &socketapi.Error{Code: "invalid_params", Message: "Invalid params fields"}
	}
	draft := func(existing bool) socketapi.Handler {
		next := c.draftMethod(ui, existing, true)
		return func(ctx context.Context, raw json.RawMessage) (any, *socketapi.Error) {
			var fields map[string]json.RawMessage
			var p draftParams
			if json.Unmarshal(raw, &fields) != nil || json.Unmarshal(raw, &p) != nil {
				return invalid()
			}
			for field := range fields {
				switch field {
				case "draft":
				case "id", "expectedDraftGeneration", "preserveAttachments":
					if !existing {
						return invalid()
					}
				case "projectId":
					if existing {
						return invalid()
					}
				case "permissionMode":
					if existing {
						return invalid()
					}
				default:
					return invalid()
				}
			}
			if existing {
				if p.ExpectedDraftGeneration == nil {
					return invalid()
				}
			} else if p.ProjectID == "" {
				return invalid()
			}
			return next(ctx, raw)
		}
	}
	rewind := func(undo bool) socketapi.Handler {
		return handle(func(ctx context.Context, p struct {
			ID, TurnID, LastTurnID, Provider, PermissionMode string
			ExpectedDraftGeneration                          *uint64
		}) (any, error) {
			if !domain.ValidID(p.ID) || !domain.ValidID(p.LastTurnID) || (!undo && !domain.ValidID(p.TurnID)) || p.ExpectedDraftGeneration == nil || !domain.ValidProvider(p.Provider) {
				return nil, domain.Invalid("Invalid rewind request")
			}
			result := mutationResult{ID: p.ID, TurnID: p.LastTurnID}
			err := c.store.Update(func(tx *state.Tx) error {
				t, err := tx.Get(p.ID, nil)
				if err != nil {
					return err
				}
				if err = tx.ValidateRemoteAccess(t, remote.CallerID(ctx), domain.RemoteFull); err != nil {
					return err
				}
				if t.Provider != p.Provider || t.PermissionMode != p.PermissionMode || tx.LatestTurnID(t.ID) != p.LastTurnID || t.CrashRecovery != nil || domain.StringValue(t.ArchivedAt) != nil {
					return domain.ErrConflict
				}
				if undo {
					result.DraftGeneration, err = tx.UndoRewind(p.ID, *p.ExpectedDraftGeneration, time.Now())
				} else {
					if err = tx.ValidateRemoteExecution(t, remote.CallerID(ctx)); err != nil {
						return err
					}
					result.DraftGeneration, err = tx.Rewind(p.ID, p.TurnID, p.LastTurnID, *p.ExpectedDraftGeneration, time.Now())
				}
				return err
			})
			if err == nil && ui != nil {
				ui.ForgetIdle(p.ID)
			}
			return result, err
		})
	}
	return socketapi.Methods{
		"threads.rewind":     rewind(false),
		"threads.undoRewind": rewind(true),
		"threads.inspectHandoffProject": handle(func(ctx context.Context, p struct{ ProjectID, Provider, PermissionMode string }) (any, error) {
			var out handoffEnvironment
			err := c.store.Read(func(tx *state.Tx) error {
				var err error
				out.HandoffLocation, err = tx.InspectHandoffProject(p.ProjectID, p.Provider, p.PermissionMode, remote.CallerID(ctx))
				return err
			})
			if err != nil {
				return nil, err
			}
			out.ProjectDigest = out.HandoffLocation.LocationDigest()
			out.Revision, out.Worktree = app.HandoffWorktree(ctx, out.Cwd)
			return out, nil
		}),
		"threads.acceptHandoff": handle(func(ctx context.Context, p state.HandoffPackage) (any, error) {
			var result state.HandoffAcceptance
			err := c.store.Update(func(tx *state.Tx) error {
				var err error
				result, err = tx.AcceptHandoff(p, remote.CallerID(ctx), time.Now())
				return err
			})
			return result, err
		}),
		"threads.getHandoffAcceptance": handle(func(ctx context.Context, p struct{ HandoffID string }) (any, error) {
			var result state.HandoffAcceptance
			err := c.store.Read(func(tx *state.Tx) error {
				var err error
				result, err = tx.GetHandoffAcceptance(p.HandoffID, remote.CallerID(ctx))
				return err
			})
			return result, err
		}),
		"threads.enqueue": handle(func(ctx context.Context, p struct {
			ID     string `json:"id"`
			TurnID string `json:"turnId"`
			Prompt string `json:"prompt"`
		}) (any, error) {
			if !domain.ValidID(p.ID) || !domain.ValidID(p.TurnID) {
				return nil, domain.Invalid("Turn ID is required")
			}
			msg, err := ui.EnqueueRemote(p.ID, p.TurnID, p.Prompt, remote.CallerID(ctx))
			return struct {
				ID        string `json:"id"`
				MessageID string `json:"messageId,omitempty"`
			}{p.ID, msg.ID}, err
		}),
		"threads.createDraft": draft(false),
		"threads.saveDraft":   draft(true),
		"threads.archive":     methods["threads.archive"],
		"threads.continue": handle(func(ctx context.Context, p struct {
			ID                      string
			ExpectedDraftGeneration *uint64
			state.Continuation
		}) (any, error) {
			if !domain.ValidID(p.ID) || !domain.ValidID(p.TurnID) || !domain.ValidProvider(p.Provider) || p.ExpectedDraftGeneration == nil || !domain.HasPrompt(p.Prompt, nil) {
				return nil, domain.Invalid("A session, last turn, provider, draft generation and prompt are required")
			}
			if p.RewindTurnID != "" && !remote.CallerScope(ctx).Covers(domain.RemoteFull) {
				return nil, state.ErrRemoteForbidden
			}
			turn, err := ui.ContinueRemote(p.ID, *p.ExpectedDraftGeneration, remote.CallerID(ctx), p.Continuation)
			return mutationResult{ID: p.ID, TurnID: turn}, err
		}),
		"threads.send": handle(func(ctx context.Context, p struct {
			ID              string  `json:"id"`
			DraftGeneration *uint64 `json:"draftGeneration"`
		}) (any, error) {
			if !domain.ValidID(p.ID) || p.DraftGeneration == nil || *p.DraftGeneration == 0 {
				return nil, domain.Invalid("Draft generation is required")
			}
			turn, err := ui.SendRemote(p.ID, *p.DraftGeneration, remote.CallerID(ctx))
			return mutationResult{ID: p.ID, TurnID: turn}, err
		}),
		"threads.stop": handle(func(ctx context.Context, p struct {
			ID     string `json:"id"`
			TurnID string `json:"turnId"`
		}) (any, error) {
			if !domain.ValidID(p.ID) || !domain.ValidID(p.TurnID) {
				return nil, domain.Invalid("Turn ID is required")
			}
			return mutationResult{ID: p.ID, TurnID: p.TurnID}, ui.StopRemoteTurn(p.ID, p.TurnID, remote.CallerID(ctx))
		}),
		"threads.answerPermission": func(ctx context.Context, raw json.RawMessage) (any, *socketapi.Error) {
			result, err := methods["threads.answerPermission"](ctx, raw)
			if err != nil {
				return result, err
			}
			var p threadParams
			_ = json.Unmarshal(raw, &p)
			return mutationResult{ID: p.ID, TurnID: p.TurnID}, nil
		},
	}
}
