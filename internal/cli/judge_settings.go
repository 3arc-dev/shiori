package cli

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/3arc-dev/shiori/internal/app"
	"github.com/3arc-dev/shiori/internal/domain"
	"github.com/3arc-dev/shiori/internal/judgekeys"
	"github.com/3arc-dev/shiori/internal/state"
)

type judgeCredential struct {
	Ref     string `json:"ref"`
	Preset  string `json:"preset"`
	BaseURL string `json:"baseURL"`
}
type judgeSettingsResult struct {
	Revision      string              `json:"revision"`
	Settings      state.JudgeSettings `json:"settings"`
	KeyConfigured bool                `json:"keyConfigured"`
}

// These indirections allow tests to use an in-memory synthetic credential store.
var judgePut = judgekeys.Put
var judgeDelete = judgekeys.Delete
var judgeUpdateConfig = (*state.Store).UpdateLocalConfig

func judgeObject(raw json.RawMessage) (map[string]json.RawMessage, error) {
	if len(raw) == 0 {
		return map[string]json.RawMessage{}, nil
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil || obj == nil {
		return nil, errors.New("invalid judge configuration")
	}
	return obj, nil
}

// validateJudgeJSON checks for duplicate keys before compatibility projection.
func validateJudgeJSON(raw []byte) error {
	d := json.NewDecoder(bytes.NewReader(raw))
	var scan func() error
	scan = func() error {
		tok, err := d.Token()
		if err != nil {
			return err
		}
		delim, ok := tok.(json.Delim)
		if !ok {
			return nil
		}
		switch delim {
		case '{':
			seen := map[string]bool{}
			for d.More() {
				t, err := d.Token()
				if err != nil {
					return err
				}
				k, ok := t.(string)
				if !ok || seen[k] {
					return errors.New("duplicate judge field")
				}
				seen[k] = true
				if err := scan(); err != nil {
					return err
				}
			}
		case '[':
			for d.More() {
				if err := scan(); err != nil {
					return err
				}
			}
		default:
			return errors.New("invalid judge JSON")
		}
		_, err = d.Token()
		return err
	}
	return scan()
}

var judgeFields = map[string]bool{
	"suggestNext": true, "suggestConsentProvider": true, "assistantProvider": true, "assistantModel": true, "assistantEffort": true,

	"enabled": true, "preset": true, "baseURL": true, "model": true, "timeoutSeconds": true,
	"provider": true, "effort": true, "prompt": true, "consentProvider": true,
	"dangerThreshold": true, "exclusions": true, "projects": true, "candidates": true, "evidence": true,
}
var judgeOverrideFields = map[string]bool{
	"patterns": true,
	"enabled":  true, "preset": true, "baseURL": true, "model": true, "timeoutSeconds": true,
	"dangerThreshold": true, "exclusions": true, "prompt": true,
}

// projectJudgeJSON strips unknown persisted fields for the current validator,
// retaining the original document for the locked merge.
func projectJudgeJSON(fields map[string]json.RawMessage) ([]byte, error) {
	copyFields := func(input map[string]json.RawMessage, names map[string]bool) map[string]json.RawMessage {
		out := map[string]json.RawMessage{}
		for k, v := range input {
			if names[k] {
				out[k] = v
			}
		}
		return out
	}
	out := copyFields(fields, judgeFields)
	if raw, ok := out["projects"]; ok {
		projects, err := judgeObject(raw)
		if err != nil {
			return nil, err
		}
		for id, value := range projects {
			f, err := judgeObject(value)
			if err != nil {
				return nil, err
			}
			projects[id], err = json.Marshal(copyFields(f, judgeOverrideFields))
			if err != nil {
				return nil, err
			}
		}
		out["projects"], err = json.Marshal(projects)
		if err != nil {
			return nil, err
		}
	}
	for key, names := range map[string]map[string]bool{
		"candidates": {"version": true, "id": true, "projectID": true, "cwd": true, "operation": true, "command": true, "evidenceID": true, "verifiedConditions": true},
		"evidence":   {"version": true, "id": true, "enabled": true, "provider": true, "providerVersion": true, "executablePath": true, "executableSHA256": true, "sandbox": true, "requestKind": true, "operation": true, "configFingerprint": true, "testResults": true},
	} {
		raw, ok := out[key]
		if !ok {
			continue
		}
		var records []json.RawMessage
		if err := json.Unmarshal(raw, &records); err != nil || records == nil {
			return nil, errors.New("invalid judge records")
		}
		for i, value := range records {
			f, err := judgeObject(value)
			if err != nil {
				return nil, err
			}
			records[i], err = json.Marshal(copyFields(f, names))
			if err != nil {
				return nil, err
			}
		}
		encoded, err := json.Marshal(records)
		if err != nil {
			return nil, err
		}
		out[key] = encoded
	}
	return json.Marshal(out)
}
func judgeSections(config map[string]json.RawMessage) (map[string]json.RawMessage, map[string]json.RawMessage, state.JudgeSettings, judgeCredential, error) {
	section, err := judgeObject(config["autoApprove"])
	if err != nil {
		return nil, nil, state.JudgeSettings{}, judgeCredential{}, err
	}
	fields, err := judgeObject(section["judge"])
	if err != nil {
		return nil, nil, state.JudgeSettings{}, judgeCredential{}, err
	}
	settings := state.DefaultJudgeSettings()
	if len(section["judge"]) != 0 {
		if err := validateJudgeJSON(section["judge"]); err != nil {
			return nil, nil, settings, judgeCredential{}, errors.New("invalid judge settings")
		}
		projected, err := projectJudgeJSON(fields)
		if err != nil {
			return nil, nil, settings, judgeCredential{}, err
		}
		if err := json.Unmarshal(projected, &settings); err != nil {
			return nil, nil, settings, judgeCredential{}, errors.New("invalid judge settings")
		}
	}
	if err := settings.Validate(); err != nil {
		return nil, nil, settings, judgeCredential{}, domain.Invalid(err.Error())
	}
	var credential judgeCredential
	if raw := section["judgeCredential"]; len(raw) != 0 {
		if err := json.Unmarshal(raw, &credential); err != nil {
			return nil, nil, settings, credential, errors.New("invalid judge credential binding")
		}
	}
	if len(fields) == 0 && credential.Ref == "" {
		settings.Preset = "session"
	}
	return section, fields, settings, credential, nil
}
func judgeRevision(settings state.JudgeSettings) string {
	data, _ := json.Marshal(settings) // Validated settings contain only JSON values.
	digest := sha256.Sum256(data)
	return hex.EncodeToString(digest[:])
}

func judgeResult(settings state.JudgeSettings, c judgeCredential) judgeSettingsResult {
	return judgeSettingsResult{
		Revision:      judgeRevision(settings),
		Settings:      settings,
		KeyConfigured: c.Ref != "" && c.Preset == settings.Preset && c.BaseURL == settings.BaseURL,
	}
}

func readJudgeSettings(store *state.Store) (judgeSettingsResult, error) {
	config := map[string]json.RawMessage{}
	data, err := os.ReadFile(filepath.Join(store.Root(), "local", "config.json"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return judgeSettingsResult{}, err
	}
	if len(data) > 0 {
		if err := json.Unmarshal(data, &config); err != nil || config == nil {
			return judgeSettingsResult{}, errors.New("invalid local configuration")
		}
	}
	_, _, settings, c, err := judgeSections(config)
	if err != nil {
		return judgeSettingsResult{}, err
	}
	return judgeResult(settings, c), nil
}

// mergeJudgeFields applies only present settings fields, retaining unknown fields
// from newer writers. A supplied projects map replaces its membership.
func mergeJudgeFields(old, patch map[string]json.RawMessage) (map[string]json.RawMessage, error) {
	for k, v := range patch {
		if !judgeFields[k] {
			return nil, domain.Invalid("Unknown judge settings field")
		}
		if string(v) == "null" {
			return nil, domain.Invalid("Null judge settings field")
		}
		if k == "projects" {
			incoming, err := judgeObject(v)
			if err != nil {
				return nil, domain.Invalid("Invalid project overrides")
			}
			previous, err := judgeObject(old[k])
			if err != nil {
				return nil, err
			}
			for id, raw := range incoming {
				next, err := judgeObject(raw)
				if err != nil {
					return nil, domain.Invalid("Invalid project override")
				}
				prior, err := judgeObject(previous[id])
				if err != nil {
					return nil, err
				}
				for field := range prior {
					if judgeOverrideFields[field] {
						delete(prior, field)
					}
				}
				for field, val := range next {
					if !judgeOverrideFields[field] || string(val) == "null" {
						return nil, domain.Invalid("Invalid project override field")
					}
					prior[field] = val
				}
				incoming[id], err = json.Marshal(prior)
				if err != nil {
					return nil, err
				}
			}
			v, err = json.Marshal(incoming)
			if err != nil {
				return nil, err
			}
		}
		old[k] = v
	}
	return old, nil
}

type approvalSettingsUpdate struct {
	Settings              *app.ApprovalSettings `json:"settings"`
	PreviousExactCommands []string              `json:"previousExactCommands"`
}

func (p approvalSettingsUpdate) replace(current *app.ApprovalSettings) error {
	if p.Settings == nil || p.Settings.MCP == nil || p.Settings.Commands == nil {
		return domain.Invalid("MCP and shell command rule lists are required")
	}
	next := *p.Settings
	if next.Patterns != nil {
		if next.PreviousPatterns == nil || !slices.Equal(current.UnifiedPatterns(), next.PreviousPatterns) {
			return domain.Invalid("Approval rules have changed. Reopen settings")
		}
		next.PreviousPatterns = nil
	} else if len(current.Patterns) > 0 {
		return domain.Invalid("Update Shiori to edit unified approval rules")
	}
	if next.ExactCommands == nil {
		next.ExactCommands = current.ExactCommands
	} else if p.PreviousExactCommands != nil && !slices.Equal(current.ExactCommands, p.PreviousExactCommands) {
		return domain.Invalid("Exact-match rules have changed. Reopen settings")
	}
	*current = next
	return nil
}

func (p approvalSettingsUpdate) merge(section map[string]json.RawMessage) error {
	var current app.ApprovalSettings
	for key, ptr := range map[string]any{"exactCommands": &current.ExactCommands, "mcp": &current.MCP, "commands": &current.Commands, "patterns": &current.Patterns} {
		if raw, ok := section[key]; ok {
			if err := json.Unmarshal(raw, ptr); err != nil {
				return err
			}
		}
	}
	if err := p.replace(&current); err != nil {
		return err
	}
	if err := current.Validate(); err != nil {
		return domain.Invalid(err.Error())
	}
	data, err := json.Marshal(current)
	if err != nil {
		return err
	}
	return json.Unmarshal(data, &section)
}

func updateJudgeSettings(store *state.Store, patch json.RawMessage, rules *approvalSettingsUpdate, expectedRevision *string) (judgeSettingsResult, error) {
	update := judgeUpdate{desktop: true}
	err := update.save(store, func(config preferences) error {
		return update.merge(config, patch, rules, expectedRevision)
	})
	return update.result, err
}

type judgeUpdate struct {
	result   judgeSettingsResult
	obsolete string
	desktop  bool // Desktop clients confirm before submitting.
	allowed  []string
}

func (u *judgeUpdate) save(store *state.Store, edit func(preferences) error) error {
	if err := store.UpdateLocalConfig(edit); err != nil {
		return err
	}
	if u.obsolete != "" && judgeDelete(filepath.Join(store.Root(), "local"), u.obsolete) != nil {
		return errors.New("Settings saved, but the previous judge credential could not be deleted")
	}
	return nil
}

func (u *judgeUpdate) merge(config preferences, patch json.RawMessage, rules *approvalSettingsUpdate, expectedRevision *string) error {
	var input state.JudgeSettings
	if len(patch) == 0 || json.Unmarshal(patch, &input) != nil {
		return domain.Invalid("Invalid judge settings")
	}
	fields, err := judgeObject(patch)
	if err != nil || len(patch) == 0 {
		return domain.Invalid("Settings are required")
	}
	section, existing, prev, credential, err := judgeSections(config)
	if err != nil {
		return err
	}
	if expectedRevision != nil && *expectedRevision != judgeRevision(prev) {
		return domain.ErrConflict
	}
	// A first patch with an explicit endpoint retains the legacy custom HTTP default.
	if len(existing) == 0 && prev.Preset == "session" && input.BaseURL == "" && fields["preset"] == nil {
		existing["preset"] = json.RawMessage(`"session"`)
	}
	if rules != nil {
		if err := rules.merge(section); err != nil {
			return err
		}
	}
	for _, project := range input.Projects {
		if err := (app.ApprovalSettings{Patterns: project.Patterns}).Validate(); err != nil {
			return domain.Invalid(err.Error())
		}
	}
	existing, err = mergeJudgeFields(existing, fields)
	if err != nil {
		return err
	}
	raw, err := projectJudgeJSON(existing)
	if err != nil {
		return err
	}
	next := state.DefaultJudgeSettings()
	if err = json.Unmarshal(raw, &next); err != nil {
		return domain.Invalid("Invalid judge settings")
	}
	// Selecting a preset while retaining the old URL requests that preset's
	// pinned endpoint. Explicit mismatched URLs remain invalid.
	if next.Preset != prev.Preset && next.Preset != "custom" && next.BaseURL == prev.BaseURL {
		next.BaseURL = ""
	}
	// Backup files cannot grant consent. Check the merged destinations under
	// the same lock as the save, including inherited project destinations.
	if !u.desktop {
		// An HTTP review backup has no assistant selection. Keep the local one.
		if prev.Preset == "session" && next.Preset != "session" && state.JudgeSessionProviderSupported(prev.Provider) {
			next.AssistantProvider, next.AssistantModel, next.AssistantEffort = prev.Assistant()
			delete(existing, "assistantModel")
			delete(existing, "assistantEffort")
		}
		if next.Preset == "session" && !next.Enabled && next.Provider == "" && next.Model == "" {
			next.Provider, next.Model, next.Effort = prev.Assistant()
			delete(existing, "provider")
			delete(existing, "effort")
		}
		if err := confirmReview(&next, u.allowed); err != nil {
			return err
		}
		delete(existing, "consentProvider")
	} else if err = next.Validate(); err != nil {
		return domain.Invalid(err.Error())
	}
	if next.Preset == "session" {
		if next.Provider != "" && !state.JudgeSessionProviderSupported(next.Provider) {
			return domain.Invalid("Selected provider does not support tool-free automatic approval")
		}
		sessionEnabled := next.Enabled
		for _, override := range next.Projects {
			if override.Enabled != nil && *override.Enabled {
				sessionEnabled = true
				break
			}
		}
		if sessionEnabled && domain.ProviderDisabled(next.Provider) {
			return domain.Invalid("Selected provider is disabled")
		}
	}
	provider, model, _ := next.Assistant()
	if next.SuggestNext && (!state.JudgeSessionProviderSupported(provider) || model == "" || next.SuggestConsentProvider != provider || domain.ProviderDisabled(provider)) {
		if u.desktop {
			return domain.Invalid("Prompt suggestions require a supported assistant model and separate consent for this provider")
		}
		// Importing approval settings never grants suggestion consent.
		next.SuggestNext = false
		delete(existing, "suggestNext")
	}
	// Preserve sparse inheritance while storing any explicit preset in its
	// effective normalized form (a changed project URL becomes custom).
	for id, override := range next.Projects {
		if override.Preset != nil {
			effective, err := next.Effective(id)
			if err != nil {
				return domain.Invalid("Invalid judge project override")
			}
			value := effective.Preset
			override.Preset = &value
			next.Projects[id] = override
		}
	}
	// Write normalized known fields while retaining fields unknown to this version.
	normalized, err := json.Marshal(next)
	if err != nil {
		return err
	}
	var known map[string]json.RawMessage
	if err = json.Unmarshal(normalized, &known); err != nil {
		return err
	}
	for k, v := range known {
		if k != "projects" && k != "candidates" && k != "evidence" {
			existing[k] = v
		}
	}
	if projectRaw, ok := existing["projects"]; ok {
		projects, err := judgeObject(projectRaw)
		if err != nil {
			return err
		}
		for id, override := range next.Projects {
			stored, err := judgeObject(projects[id])
			if err != nil {
				return err
			}
			for field := range judgeOverrideFields {
				delete(stored, field)
			}
			normalized, err := json.Marshal(override)
			if err != nil {
				return err
			}
			var fields map[string]json.RawMessage
			if err = json.Unmarshal(normalized, &fields); err != nil {
				return err
			}
			for k, v := range fields {
				stored[k] = v
			}
			projects[id], err = json.Marshal(stored)
			if err != nil {
				return err
			}
		}
		existing["projects"], err = json.Marshal(projects)
		if err != nil {
			return err
		}
	}
	section["judge"], err = json.Marshal(existing)
	if err != nil {
		return err
	}
	if prev.Preset != next.Preset || prev.BaseURL != next.BaseURL {
		u.obsolete = credential.Ref
		delete(section, "judgeCredential")
		credential = judgeCredential{}
	}
	config["autoApprove"], err = json.Marshal(section)
	if err != nil {
		return err
	}
	u.result = judgeResult(next, credential)
	return nil
}

func setJudgeKey(store *state.Store, key, baseURL, preset string) (judgeSettingsResult, error) {
	if strings.TrimSpace(key) == "" || len(key) > 4096 {
		return judgeSettingsResult{}, domain.Invalid("Invalid key")
	}
	var result judgeSettingsResult
	var oldRef string
	root := filepath.Join(store.Root(), "local")
	newRef, err := judgePut(root, key)
	if err != nil {
		return result, errors.New("Could not store judge credential")
	}
	accepted := false
	err = judgeUpdateConfig(store, func(config map[string]json.RawMessage) error {
		section, _, settings, old, err := judgeSections(config)
		if err != nil {
			return err
		}
		if settings.BaseURL != baseURL || settings.Preset != preset || baseURL == "" {
			return domain.Invalid("Credential destination does not match settings")
		}
		oldRef = old.Ref
		binding := judgeCredential{Ref: newRef, Preset: preset, BaseURL: baseURL}
		raw, err := json.Marshal(binding)
		if err != nil {
			return err
		}
		section["judgeCredential"] = raw
		config["autoApprove"], err = json.Marshal(section)
		if err != nil {
			return err
		}
		result = judgeResult(settings, binding)
		accepted = true
		return nil
	})
	if err != nil {
		if !accepted && judgeDelete(root, newRef) != nil {
			return result, errors.New("Could not save judge credential or delete the unused credential")
		}
		if accepted {
			return result, errors.New("Could not confirm saving judge credential; the new credential was retained")
		}
		return result, err
	}
	if oldRef != "" && judgeDelete(root, oldRef) != nil {
		return result, errors.New("New judge credential saved, but the previous credential could not be deleted")
	}
	return result, nil
}
func clearJudgeKey(store *state.Store) (judgeSettingsResult, error) {
	var result judgeSettingsResult
	var oldRef string
	err := store.UpdateLocalConfig(func(config map[string]json.RawMessage) error {
		section, _, settings, old, err := judgeSections(config)
		if err != nil {
			return err
		}
		oldRef = old.Ref
		delete(section, "judgeCredential")
		config["autoApprove"], err = json.Marshal(section)
		if err != nil {
			return err
		}
		result = judgeResult(settings, judgeCredential{})
		return nil
	})
	if err == nil && oldRef != "" {
		if judgeDelete(filepath.Join(store.Root(), "local"), oldRef) != nil {
			return result, errors.New("Judge credential cleared from settings, but could not be deleted")
		}
	}
	return result, err
}
