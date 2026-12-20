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

// The device ID is supplied by the gateway or a persisted local queue entry.
// All checks run under the same lock as the operation they authorize.
func (tx *Tx) remoteProject(thread domain.Thread, deviceID string, required domain.RemoteScope) (string, error) {
	if thread.ReadOnly || (thread.OwnerMachineID != "" && thread.OwnerMachineID != tx.store.machine) {
		return "", domain.ErrReadOnly
	}
	if err := tx.checkDevice(deviceID, required); err != nil {
		return "", err
	}
	projects, err := tx.Projects()
	if err != nil {
		return "", err
	}
	var matching []string
	cwd, err := filepath.EvalSymlinks(thread.Cwd)
	if err != nil {
		return "", fmt.Errorf("%w: Could not verify the working directory", ErrRemoteForbidden)
	}
	additional := make([]string, 0, len(thread.AdditionalDirs))
	for _, dir := range thread.AdditionalDirs {
		resolved, err := filepath.EvalSymlinks(dir)
		if err != nil {
			return "", fmt.Errorf("%w: Could not verify an additional directory", ErrRemoteForbidden)
		}
		additional = append(additional, resolved)
	}
	for _, project := range projects {
		path, err := filepath.EvalSymlinks(project.Cwd)
		if err != nil || path != cwd {
			continue
		}
		allowed := make(map[string]bool)
		if project.AdditionalDirs != nil {
			for _, dir := range *project.AdditionalDirs {
				path, err := filepath.EvalSymlinks(dir)
				if err == nil {
					allowed[path] = true
				}
			}
		}
		matches := true
		for _, dir := range additional {
			if !allowed[dir] {
				matches = false
				break
			}
		}
		if matches {
			matching = append(matching, project.ID)
		}
	}
	if len(matching) != 1 {
		return "", fmt.Errorf("%w: A unique registered project must match the working and additional directories", ErrRemoteForbidden)
	}
	grants, err := remoteProjectFlags(tx.store.root, "remoteAllowExecution")
	if err != nil || !grants[matching[0]] {
		return "", fmt.Errorf("%w: Allow remote operations for this project first", ErrRemoteForbidden)
	}
	return matching[0], nil
}

func (tx *Tx) ValidateRemoteAccess(thread domain.Thread, deviceID string, required domain.RemoteScope) error {
	_, err := tx.remoteProject(thread, deviceID, required)
	return err
}

func (tx *Tx) ValidateRemoteExecution(thread domain.Thread, deviceID string) error {
	id, err := tx.remoteProject(thread, deviceID, domain.RemoteExecute)
	if err != nil {
		return err
	}
	if domain.ProviderDisabled(thread.Provider) {
		return fmt.Errorf("%w: This provider is unavailable", ErrRemoteForbidden)
	}
	mode := domain.EffectivePermissionMode(thread.Provider, thread.PermissionMode)
	if ExplicitRemoteMode(thread.Provider, mode) {
		return nil
	}
	if mode == "inherit" {
		inherit, err := RemoteProjectInherit(tx.store.root)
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
