package state

import (
	"errors"
	"fmt"
	"path/filepath"
	"time"

	"github.com/3arc-dev/shiori/internal/domain"
)

// ErrRemoteForbidden means the current thread is not eligible for remote execution.
var ErrRemoteForbidden = errors.New("Sending prompts remotely is not allowed")

// Bind aliases to the physical directories used by the authorization check.
// Preview must never re-resolve a user-controlled symlink after this point.
func (tx *Tx) matchProjects(thread domain.Thread, localPreview bool) ([]string, map[string]string, error) {
	projects, err := tx.RemoteProjects()
	if err != nil {
		return nil, nil, err
	}
	cwd, err := filepath.EvalSymlinks(thread.Cwd)
	if err != nil {
		return nil, nil, fmt.Errorf("%w: Could not verify the working directory", ErrRemoteForbidden)
	}
	additional := make(map[string]string)
	for _, dir := range thread.AdditionalDirs {
		resolved, err := filepath.EvalSymlinks(dir)
		if err != nil {
			if localPreview {
				continue
			}
			return nil, nil, fmt.Errorf("%w: Could not verify an additional directory", ErrRemoteForbidden)
		}
		additional[dir] = resolved
	}
	var matching []string
	roots := make(map[string]string)
	for _, project := range projects {
		path, err := filepath.EvalSymlinks(project.Cwd)
		if err != nil || path != cwd {
			continue
		}
		allowed := make(map[string][]string)
		if project.AdditionalDirs != nil {
			for _, dir := range *project.AdditionalDirs {
				if real, err := filepath.EvalSymlinks(dir); err == nil {
					allowed[real] = append(allowed[real], dir)
				}
			}
		}
		matches := true
		for _, real := range additional {
			if len(allowed[real]) == 0 {
				matches = false
				break
			}
		}
		if !matches && !localPreview {
			continue
		}
		matching = append(matching, project.ID)
		roots[project.Cwd], roots[thread.Cwd], roots[cwd] = cwd, cwd, cwd
		for active, real := range additional {
			for _, alias := range allowed[real] {
				roots[alias], roots[active], roots[real] = real, real, real
			}
		}
	}
	return matching, roots, nil
}

// The device ID is supplied by the gateway or a persisted local queue entry.
// All checks run under the same lock as the operation they authorize.
func (tx *Tx) remoteAccess(thread domain.Thread, deviceID string, required domain.RemoteScope) (string, map[string]string, error) {
	if thread.ReadOnly || (thread.OwnerMachineID != "" && thread.OwnerMachineID != tx.store.machine) {
		return "", nil, domain.ErrReadOnly
	}
	if err := tx.checkDevice(deviceID, required); err != nil {
		return "", nil, err
	}
	matching, roots, err := tx.matchProjects(thread, false)
	if err != nil {
		return "", nil, err
	}
	if len(matching) != 1 {
		return "", nil, fmt.Errorf("%w: A unique registered project must match the working and additional directories", ErrRemoteForbidden)
	}
	grants, err := remoteProjectFlags(tx.store.root, "remoteAllowExecution")
	if err != nil || !grants[matching[0]] {
		return "", nil, fmt.Errorf("%w: Allow remote operations for this project first", ErrRemoteForbidden)
	}
	return matching[0], roots, nil
}

func (tx *Tx) PreviewRoots(thread domain.Thread, deviceID string) (map[string]string, error) {
	if thread.ReadOnly {
		return nil, domain.ErrReadOnly
	}
	if deviceID == "" {
		_, roots, err := tx.matchProjects(thread, true)
		return roots, err
	}
	_, roots, err := tx.remoteAccess(thread, deviceID, domain.RemoteExecute)
	return roots, err
}

func (tx *Tx) ValidateRemoteAccess(thread domain.Thread, deviceID string, required domain.RemoteScope) error {
	_, _, err := tx.remoteAccess(thread, deviceID, required)
	return err
}

func (tx *Tx) ValidateRemoteExecution(thread domain.Thread, deviceID string) error {
	id, _, err := tx.remoteAccess(thread, deviceID, domain.RemoteExecute)
	if err != nil {
		return err
	}
	return validateRemoteMode(thread, id, tx.store.root)
}

// RemoteExecutionBlock explains why an owner cannot accept a prompt. It is
// advisory only. Mutations recheck the device and project in their transaction.
func (tx *Tx) RemoteExecutionBlock(thread domain.Thread, deviceID string) string {
	id, _, err := tx.remoteAccess(thread, deviceID, domain.RemoteExecute)
	if err != nil {
		return "project"
	}
	if domain.ProviderDisabled(thread.Provider) {
		return "provider"
	}
	if validateRemoteMode(thread, id, tx.store.root) != nil {
		return "mode"
	}
	return ""
}

func validateRemoteMode(thread domain.Thread, id, root string) error {
	if domain.ProviderDisabled(thread.Provider) {
		return fmt.Errorf("%w: This provider is unavailable", ErrRemoteForbidden)
	}
	mode := domain.EffectivePermissionMode(thread.Provider, thread.PermissionMode)
	if ExplicitRemoteMode(thread.Provider, mode) {
		return nil
	}
	if mode == "inherit" {
		inherit, err := RemoteProjectInherit(root)
		if err == nil && inherit[id] {
			return nil
		}
		return fmt.Errorf("%w: Allow this project to inherit permissions in remote settings", ErrRemoteForbidden)
	}
	return fmt.Errorf("%w: This permission mode does not allow sending prompts remotely", ErrRemoteForbidden)
}

func (tx *Tx) ValidateQueuedRemote(thread domain.Thread, msg domain.QueuedMessage, method string) error {
	err := tx.ValidateRemoteExecution(thread, msg.RemoteDeviceID)
	if err != nil {
		auditErr := tx.store.RemoteAudit().Append(RemoteAuditRecord{At: time.Now().UTC(), DeviceID: msg.RemoteDeviceID, ThreadID: thread.ID, Method: method, ResultCode: "forbidden"})
		if auditErr != nil {
			return fmt.Errorf("Unable to record remote denial: %w", auditErr)
		}
	}
	return err
}

// ExplicitRemoteMode is shared by desktop controls and the execution check.
// Provider defaults can include local-only modes such as claude_dont_ask.
func ExplicitRemoteMode(provider, mode string) bool {
	if !domain.ValidModeForProvider(provider, mode) {
		return false
	}
	switch mode {
	case "sandbox_workspace_write", "sandbox_read_only", "agy_plan", "agy_accept_edits", "agy_auto", "claude_plan", "claude_accept_edits", "claude_auto", "cursor_ask", "cursor_plan", "cursor_sandbox", "tools_read_only":
		return true

	}
	return false
}
