package state

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/3arc-dev/shiori/internal/domain"
)

// ErrRemoteForbidden means the current thread is not eligible for remote execution.
var ErrRemoteForbidden = errors.New("リモート送信は許可されていません")

// ValidateRemoteExecution must run in the same transaction as StartUI.
func (tx *Tx) ValidateRemoteExecution(thread domain.Thread) error {
	if domain.ProviderDisabled(thread.Provider) {
		return fmt.Errorf("%w: このプロバイダは利用できません", ErrRemoteForbidden)
	}
	projects, err := tx.Projects()
	if err != nil {
		return err
	}
	var matching []string
	cwd, err := filepath.EvalSymlinks(thread.Cwd)
	if err != nil {
		return fmt.Errorf("%w: 作業ディレクトリを確認できません", ErrRemoteForbidden)
	}
	additional := make([]string, 0, len(thread.AdditionalDirs))
	for _, dir := range thread.AdditionalDirs {
		resolved, err := filepath.EvalSymlinks(dir)
		if err != nil {
			return fmt.Errorf("%w: 追加ディレクトリを確認できません", ErrRemoteForbidden)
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
	if len(matching) == 0 {
		return fmt.Errorf("%w: 登録済みプロジェクトと作業ディレクトリまたは追加ディレクトリが一致しません", ErrRemoteForbidden)
	}
	switch domain.EffectivePermissionMode(thread.Provider, thread.PermissionMode) {
	case "sandbox_workspace_write", "sandbox_read_only", "agy_plan", "agy_accept_edits", "agy_auto", "claude_plan", "claude_accept_edits", "claude_auto", "cursor_ask", "cursor_plan", "cursor_sandbox", "tools_read_only":
		return nil
	case "inherit":
		// Missing or malformed configuration is never treated as permission.
		var config struct {
			RemoteProjects map[string]struct {
				RemoteAllowInherit bool `json:"remoteAllowInherit"`
			} `json:"remoteProjects"`
		}
		data, err := os.ReadFile(filepath.Join(tx.store.root, "local", "config.json"))
		if err != nil || json.Unmarshal(data, &config) != nil {
			return fmt.Errorf("%w: Mac の iPhone 接続設定でこのプロジェクトの継承を許可してください", ErrRemoteForbidden)
		}
		for _, id := range matching {
			if config.RemoteProjects[id].RemoteAllowInherit {
				return nil
			}
		}
		return fmt.Errorf("%w: Mac の iPhone 接続設定でこのプロジェクトの継承を許可してください", ErrRemoteForbidden)
	}
	return fmt.Errorf("%w: この権限モードではリモート送信できません", ErrRemoteForbidden)
}
