package state

import (
	"regexp"
	"strings"
	"time"

	"github.com/3arc-dev/shiori/internal/domain"
)

type DraftInput struct {
	fork           *forkPoint
	ID             string
	Draft          domain.Draft
	Fast           *bool
	SuggestNext    *bool
	Cwd            string
	AdditionalDirs []string
	PermissionMode string
	RepoKey        string
}

func (tx *Tx) SaveDraft(input DraftInput, now time.Time) (domain.Thread, uint64, error) {
	return tx.saveDraft(input, now, false)
}

func (tx *Tx) SaveUIDraft(input DraftInput, now time.Time) (domain.Thread, uint64, error) {
	return tx.saveDraft(input, now, true)
}

// SuggestNext returns the local session override, or nil to use the global setting.
func (tx *Tx) SuggestNext(id string) (*bool, error) {
	if !domain.ValidID(id) {
		return nil, domain.Invalid("Invalid session ID")
	}
	if tx.history[id].deleted {
		return nil, domain.ErrNotFound
	}
	local, err := tx.readLocal(id)
	if err != nil || local == nil {
		return nil, err
	}
	return local.SuggestNext, nil
}

// ThreadCanCreateDraft reports whether a local thread's permission mode allows
// creating new drafts from an MCP tool call. Safe inside read transactions.
func (tx *Tx) ThreadCanCreateDraft(id string) (bool, error) {
	if !domain.ValidID(id) {
		return false, domain.Invalid("Invalid session ID")
	}
	if h := tx.history[id]; h.deleted || (h.thread.ID != "" && h.thread.OwnerMachineID != tx.store.machine) {
		return false, nil
	}
	local, err := tx.readLocal(id)
	if err != nil || local == nil {
		return false, err
	}
	return domain.CanCreateRunDraft(local.PermissionMode), nil
}

// ValidateActiveRunInstance checks that (id, instance) belongs to an active
// local run. Safe inside read transactions.
func (tx *Tx) ValidateActiveRunInstance(id, instance string) error {
	if !domain.ValidID(id) || !domain.ValidID(instance) {
		return domain.Invalid("Invalid caller")
	}
	h := tx.history[id]
	if h.deleted {
		return domain.ErrNotFound
	}
	if h.thread.ID != "" && h.thread.OwnerMachineID != tx.store.machine {
		return domain.ErrReadOnly
	}
	local, err := tx.readLocal(id)
	if err != nil {
		return err
	}
	if local == nil {
		return domain.ErrNotFound
	}
	run, err := tx.run(id)
	if err != nil {
		return err
	}
	if run == nil || run.Reaped {
		return domain.ErrConflict
	}
	if run.instanceID() != instance {
		return domain.ErrConflict
	}
	if !h.thread.Running() || len(h.thread.Turns) == 0 || h.thread.Turns[len(h.thread.Turns)-1].ID != run.TurnID {
		return domain.ErrConflict
	}
	return nil
}

// SaveRunDraft creates a fresh draft using the settings of an active local run.
// An ACP process can serve consecutive turns of the same thread.
func (tx *Tx) SaveRunDraft(id, instance, prompt string, suggestNext *bool, now time.Time) (domain.Thread, error) {
	if !domain.ValidID(id) || !domain.ValidID(instance) || strings.TrimSpace(prompt) == "" {
		return domain.Thread{}, domain.Invalid("Invalid caller or prompt")
	}
	run, err := tx.run(id)
	if err != nil {
		return domain.Thread{}, err
	}
	if run == nil || run.Reaped {
		return domain.Thread{}, domain.ErrConflict
	}
	if run.instanceID() != instance {
		return domain.Thread{}, domain.ErrConflict
	}
	_, local, err := tx.ownedRun(id, run.ID)
	if err != nil {
		return domain.Thread{}, err
	}
	if !domain.CanCreateRunDraft(local.PermissionMode) {
		return domain.Thread{}, domain.ErrReadOnly
	}
	draft, _, err := tx.SaveUIDraft(DraftInput{
		Draft:       domain.Draft{Provider: local.Metadata.Provider, Prompt: prompt, Model: local.Model, Effort: local.Effort},
		SuggestNext: suggestNext,
		Fast:        local.Fast, Cwd: local.Cwd, AdditionalDirs: local.AdditionalDirs,
		PermissionMode: local.PermissionMode, RepoKey: tx.ThreadRepoKey(id),
	}, now)
	return draft, err
}

func (tx *Tx) saveDraft(input DraftInput, now time.Time, ui bool) (domain.Thread, uint64, error) {
	return tx.saveDraftWithNewID(input, now, ui, "")
}

func (tx *Tx) saveDraftWithNewID(input DraftInput, now time.Time, ui bool, newID string) (domain.Thread, uint64, error) {
	if err := tx.requireWrite(); err != nil {
		return domain.Thread{}, 0, err
	}
	// Block draft creation and editing for temporarily disabled providers.
	if domain.ProviderDisabled(input.Draft.Provider) {
		return domain.Thread{}, 0, domain.ProviderDisabledError(input.Draft.Provider)
	}
	id := input.ID
	draft := input.Draft
	at := domain.Timestamp(now)
	var local *localThread
	if id == "" {
		id = newID
		if id == "" {
			var err error
			id, err = domain.NewID()
			if err != nil {
				return domain.Thread{}, 0, err
			}
		}
		cwd, err := domain.WorkDir(input.Cwd)
		if err != nil {
			return domain.Thread{}, 0, err
		}
		if input.RepoKey == "" {
			projects, err := tx.Projects()
			if err != nil {
				return domain.Thread{}, 0, err
			}
			if ref := NewProjectMatcher(projects).Find(cwd); ref != nil {
				for _, project := range projects {
					if project.ID == ref.ID {
						input.RepoKey = project.RepoKey
						break
					}
				}
			}
		}
		dirs, err := domain.WorkDirs(input.AdditionalDirs, cwd)
		if err != nil {
			return domain.Thread{}, 0, err
		}
		mode := input.PermissionMode
		if mode == "" {
			mode = tx.defaultPermissionMode(draft.Provider)
		}
		if !domain.ValidModeForProvider(draft.Provider, mode) || !domain.ValidRepoKey(input.RepoKey) {
			return domain.Thread{}, 0, domain.Invalid("Invalid draft settings")
		}
		local = &localThread{
			Fork: input.fork, Metadata: metadata{Provider: draft.Provider, CreatedAt: at, RepoKey: input.RepoKey},
			Cwd: cwd, AdditionalDirs: dirs, PermissionMode: mode,
		}
	} else {
		h, existing, err := tx.owned(id)
		if err != nil {
			return domain.Thread{}, 0, err
		}
		if h.thread.Running() {
			return domain.Thread{}, 0, domain.ErrConflict
		}
		if err := tx.checkManualDraft(id, h); err != nil {
			return domain.Thread{}, 0, err
		}
		if draft.Provider == "" {
			draft.Provider = existing.Metadata.Provider
		}
		if !domain.ValidProvider(draft.Provider) {
			return domain.Thread{}, 0, domain.Invalid("Invalid provider, model, or effort")
		}
		if domain.ProviderDisabled(draft.Provider) {
			return domain.Thread{}, 0, domain.ProviderDisabledError(draft.Provider)
		}
		if input.Cwd != "" {
			cwd, err := domain.WorkDir(input.Cwd)
			if err != nil {
				return domain.Thread{}, 0, err
			}
			if cwd != existing.Cwd && (!ui || h.thread.ID != "" || existing.Fork != nil) {
				return domain.Thread{}, 0, domain.Invalid("Cannot change the working directory of an existing session")
			}
			if cwd != existing.Cwd {
				existing.Cwd = cwd
				existing.Metadata.RepoKey = ""
				existing.AdditionalDirs, err = domain.WorkDirs(existing.AdditionalDirs, cwd)
				if err != nil {
					return domain.Thread{}, 0, err
				}
			}
		}
		local = existing
		if local.Metadata.Provider != draft.Provider {
			prevProvider := local.Metadata.Provider
			local.Metadata.Provider = draft.Provider
			local.SessionID = nil
			local.AvailableCommands = nil
			local.Model = nil
			local.Effort = nil
			local.Fast = nil
			local.PermissionMode = domain.HandoffPermissionModeWithDefault(local.PermissionMode, prevProvider, draft.Provider, tx.defaultPermissionMode(draft.Provider))
		}
	}
	if !domain.ValidDraft(draft) {
		return domain.Thread{}, 0, domain.Invalid("Invalid provider, model, or effort")
	}
	if !domain.ValidAttachments(draft.Attachments) {
		return domain.Thread{}, 0, domain.Invalid("Invalid attachment format, size, or count")
	}
	if draft.Model != nil || ui {
		if draft.Model != nil && (local.Model == nil || *local.Model != *draft.Model) {
			local.Effort = nil
		}
		local.Model = draft.Model
	}
	if draft.Effort != nil || ui {
		local.Effort = draft.Effort
	}
	if input.Fast != nil && (*input.Fast || id == input.ID || ui) {
		local.Fast = input.Fast
	}
	if input.SuggestNext != nil {
		local.SuggestNext = input.SuggestNext
	}
	draft.Model, draft.Effort = local.Model, local.Effort
	draft.Fast = local.Fast != nil && *local.Fast
	var prevDraft *domain.Draft
	if input.ID != "" {
		prevDraft = local.Draft
	}
	if tx.history[id].thread.ID == "" {
		nextTitle := draftAutoTitle(&draft)
		if input.ID == "" || shouldUpdateDraftAutoTitle(local.Metadata.Title, prevDraft) {
			local.Metadata.Title = nextTitle
		}
	}
	local.Draft = &draft
	local.UpdatedAt = at
	local.Generation++
	if local.Generation == 0 {
		return domain.Thread{}, 0, domain.ErrConflict
	}
	if err := writeJSON(tx.localFile(id), local, newID != ""); err != nil {
		return domain.Thread{}, 0, err
	}
	t, err := tx.Get(id, nil)
	return t, local.Generation, err
}

func (tx *Tx) SetPermissionMode(id, mode string) error {
	h, local, err := tx.owned(id)
	if err != nil {
		return err
	}
	if h.thread.Running() {
		return domain.ErrConflict
	}
	if err := tx.checkManualDraft(id, h); err != nil {
		return err
	}
	if !domain.ValidModeForProvider(local.Metadata.Provider, mode) {
		return domain.Invalid("Invalid permission mode")
	}
	if h.handoff != nil && h.generation == 0 && local.Draft != nil && local.PermissionMode != mode {
		// Invalidate a remote send confirmed against the previous policy.
		local.Generation++
		if local.Generation == 0 {
			return domain.ErrConflict
		}
	}
	local.PermissionMode = mode
	return writeJSON(tx.localFile(id), local, false)
}

var titleWhitespaceReplacer = strings.NewReplacer("\r\n", " ", "\n", " ", "\r", " ", "\t", " ")

func normalizeThreadTitle(title string) string {
	return domain.ShortName(titleWhitespaceReplacer.Replace(title))
}

var leadingSkills = regexp.MustCompile(`^((/skill:|/|\$)[a-zA-Z0-9][a-zA-Z0-9_-]*[\s\p{Zs}]+)+`)

func draftAutoTitle(draft *domain.Draft) string {
	if draft == nil {
		return domain.UntitledDraftTitle
	}
	prompt := domain.PromptText(draft.Prompt, draft.Attachments)
	if prompt == "" && len(draft.Attachments) > 0 {
		return "Image"
	}
	return domain.Title(leadingSkills.ReplaceAllString(strings.TrimSpace(prompt), ""))
}

// isUntitledDraftTitle also recognizes the default title stored by earlier versions.
func isUntitledDraftTitle(title string) bool {
	return title == "" || title == domain.UntitledDraftTitle || title == "\u7121\u984c\u306e\u4e0b\u66f8\u304d"
}

func shouldUpdateDraftAutoTitle(current string, prevDraft *domain.Draft) bool {
	if isUntitledDraftTitle(current) || current == draftAutoTitle(prevDraft) {
		return true
	}
	// Older versions used a Japanese title for drafts with attachments and no text.
	return current == "\u753b\u50cf" && prevDraft != nil && len(prevDraft.Attachments) > 0 &&
		domain.PromptText(prevDraft.Prompt, prevDraft.Attachments) == ""
}

func (tx *Tx) SetTitle(id, title string, now time.Time) error {
	h, local, err := tx.owned(id)
	if err != nil {
		return err
	}
	title = normalizeThreadTitle(title)
	if title == "" {
		return domain.Invalid("Enter a session name")
	}
	at := domain.Timestamp(now)
	if h.thread.ID != "" {
		if h.thread.Title == title {
			return nil
		}
		return tx.append(id, at, change{Kind: "title", Value: &title})
	}
	if local.Metadata.Title == title {
		return nil
	}
	local.Metadata.Title = title
	local.UpdatedAt = at
	return writeJSON(tx.localFile(id), local, false)
}

func (tx *Tx) DraftGeneration(id string) (uint64, error) {
	local, err := tx.readLocal(id)
	if err != nil || local == nil || local.Draft == nil || local.Generation <= tx.history[id].generation {
		return 0, err
	}
	return local.Generation, nil
}

func (tx *Tx) ThreadRepoKey(id string) string {
	if h := tx.history[id]; h.thread.ID != "" {
		return h.repoKey
	}
	if local, err := tx.readLocal(id); err == nil && local != nil {
		return local.Metadata.RepoKey
	}
	return ""
}

func (tx *Tx) WithPending(t domain.Thread, turnID string, events []Event) (domain.Thread, error) {
	if !t.Running() || len(t.Turns) == 0 || t.Turns[len(t.Turns)-1].ID != turnID || len(events) == 0 {
		return t, nil
	}
	h := tx.history[t.ID]
	h.thread = t
	h.thread.Turns = append([]domain.Turn{}, t.Turns...)
	err := h.applyChange(batch{}, change{Kind: "events", Events: events})
	return h.thread, err
}
