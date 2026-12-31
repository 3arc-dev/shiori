package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/3arc-dev/shiori/internal/domain"
	"github.com/3arc-dev/shiori/internal/remote"
	"github.com/3arc-dev/shiori/internal/socketapi"
	"github.com/3arc-dev/shiori/internal/state"
	"github.com/3arc-dev/shiori/internal/update"
)

func (c *commandLine) remoteClientCommand(command string, args []string) error {
	root, err := state.DefaultRoot()
	if err != nil {
		return err
	}
	if command == "targets" {
		return c.remoteTargets(root, args)
	}
	values, flags := "target project provider model effort permission-mode", "json"
	switch command {
	case "continue":
		values, flags = "target model effort", "fast no-fast"
	case "rewind", "undo-rewind":
		values, flags = "target", ""
	}
	opts, err := parse(args, values, flags)
	if err != nil {
		return err
	}
	if opts.help {
		usage := map[string]string{
			"projects":    "shiori remote projects --target NAME [--json]",
			"run":         "shiori remote run --target NAME --project NAME|ID [--provider PROVIDER] [--model MODEL] [--effort EFFORT] [--permission-mode MODE] \"prompt\"",
			"show":        "shiori remote show --target NAME SESSION_ID",
			"continue":    "shiori remote continue --target NAME SESSION_ID [--model MODEL] [--effort EFFORT] [--fast | --no-fast] \"prompt\"",
			"rewind":      "shiori remote rewind --target NAME SESSION_ID TURN_ID",
			"undo-rewind": "shiori remote undo-rewind --target NAME SESSION_ID",
			"answer":      "shiori remote answer --target NAME SESSION_ID REQUEST_ID OPTION_ID",
		}
		_, err = fmt.Fprintf(c.out, "Usage: %s\n", usage[command])
		return err
	}
	if opts.get("target") == "" {
		return errors.New("--target is required")
	}
	target, err := remote.LoadTarget(root, opts.get("target"))
	if err != nil {
		return err
	}
	switch command {
	case "continue", "rewind", "undo-rewind":
		return c.remoteContinuation(root, target, command, opts)
	}
	client := remote.NewClient(target)
	defer client.Close()
	switch command {
	case "projects":
		if len(opts.args) != 0 {
			return errors.New("unexpected arguments")
		}
		var projects []domain.Project
		if err = client.RPC(c.ctx, "projects.list", struct{}{}, &projects); err != nil {
			return err
		}
		if opts.flag("json") {
			return json.NewEncoder(c.out).Encode(projects)
		}
		for _, p := range projects {
			fmt.Fprintf(c.out, "%s\t%s\t%s\n", p.ID, p.Name, p.Cwd)
		}
		return nil
	case "run":
		if opts.get("project") == "" || len(opts.args) != 1 {
			return errors.New("--project and one prompt are required")
		}
		prompt := opts.args[0]
		if prompt == "-" {
			b, e := io.ReadAll(io.LimitReader(c.in, 1<<20))
			if e != nil {
				return e
			}
			prompt = string(b)
		}
		if strings.TrimSpace(prompt) == "" {
			return errors.New("prompt is required")
		}
		var projects []domain.Project
		if err = client.RPC(c.ctx, "projects.list", struct{}{}, &projects); err != nil {
			return err
		}
		var matches []domain.Project
		for _, p := range projects {
			if p.ID == opts.get("project") || p.Name == opts.get("project") {
				matches = append(matches, p)
			}
		}
		if len(matches) != 1 {
			return errors.New("target project not found or ambiguous")
		}
		p := matches[0]
		provider := opts.get("provider")
		if provider == "" {
			provider = "codex"
		}
		draft := map[string]any{"provider": provider, "prompt": prompt}
		if opts.has("model") {
			draft["model"] = opts.get("model")
		}
		if opts.has("effort") {
			draft["effort"] = opts.get("effort")
		}
		params := map[string]any{"projectId": p.ID, "draft": draft}
		if opts.has("permission-mode") {
			params["permissionMode"] = opts.get("permission-mode")
		}
		var status struct {
			MachineID string `json:"machineId"`
		}
		if err = client.RPC(c.ctx, "app.status", struct{}{}, &status); err != nil {
			return err
		}
		if status.MachineID != target.MachineID {
			return errors.New("target machine ID changed; pair again")
		}
		if _, err = fmt.Fprintf(c.stderr, "Target: %s (%s); project: %s (%s)\n", target.Name, status.MachineID, p.Name, p.ID); err != nil {
			return fmt.Errorf("display target and project: %w", err)
		}
		var created mutationResult
		if err = client.RPC(c.ctx, "threads.createDraft", params, &created); err != nil {
			return fmt.Errorf("create draft: %w", err)
		}
		if created.ID == "" || created.DraftGeneration == 0 {
			return errors.New("invalid draft response")
		}
		if _, err = fmt.Fprintf(c.stderr, "Session: %s\n", created.ID); err != nil {
			return fmt.Errorf("display session %s on target %s before sending: %w", created.ID, status.MachineID, err)
		}
		var sent mutationResult
		if err = client.RPC(c.ctx, "threads.send", map[string]any{"id": created.ID, "draftGeneration": created.DraftGeneration}, &sent); err != nil {
			return fmt.Errorf("send failed or response lost: %w; inspect session %s on target %s before deciding whether to retry", err, created.ID, target.Name)
		}
		if err = json.NewEncoder(c.out).Encode(map[string]string{"machineId": status.MachineID, "sessionId": created.ID}); err != nil {
			return fmt.Errorf("send succeeded, but could not write result; inspect session %s on target machine %s: %w", created.ID, status.MachineID, err)
		}
		return nil
	case "show":
		if len(opts.args) != 1 {
			return errors.New("session ID is required")
		}
		var detail json.RawMessage
		if err = client.RPC(c.ctx, "threads.getMobile", map[string]string{"id": opts.args[0]}, &detail); err != nil {
			return err
		}
		_, err = fmt.Fprintln(c.out, string(detail))
		return err
	case "answer":
		if len(opts.args) != 3 {
			return errors.New("session ID, request ID and option ID are required")
		}
		var detail struct {
			ID    string `json:"id"`
			Turns []struct {
				ID string `json:"id"`
			} `json:"turns"`
		}
		if err = client.RPC(c.ctx, "threads.getMobile", map[string]string{"id": opts.args[0]}, &detail); err != nil {
			return err
		}
		if len(detail.Turns) == 0 {
			return errors.New("session has no active turn")
		}
		var result mutationResult
		err = client.RPC(c.ctx, "threads.answerPermission", map[string]string{"id": detail.ID, "turnId": detail.Turns[len(detail.Turns)-1].ID, "requestId": opts.args[1], "optionId": opts.args[2]}, &result)
		if err != nil {
			return fmt.Errorf("approval response failed or reply lost: %w; inspect session %s before deciding whether to retry", err, detail.ID)
		}
		return json.NewEncoder(c.out).Encode(result)
	}
	return errors.New("unknown remote command")
}
func (c *commandLine) remoteTargets(root string, args []string) error {
	if len(args) > 0 && (args[0] == "pair" || args[0] == "remove") {
		opts, err := parse(args[1:], "", "")
		if err != nil {
			return err
		}
		if opts.help {
			usage := "Usage: shiori remote targets remove NAME"
			if args[0] == "pair" {
				usage = "Usage: shiori remote targets pair [NAME] (read pairing URI from stdin, omit NAME to use the daemon and enable automatic sync)"
			}
			_, err = fmt.Fprintln(c.out, usage)
			return err
		}
	}
	if len(args) > 0 && args[0] == "pair" {
		if len(args) > 2 || len(args) == 2 && args[1] == "" {
			return errors.New("usage: remote targets pair [NAME] (read pairing URI from stdin)")
		}
		b, err := io.ReadAll(io.LimitReader(c.in, 2049))
		if err != nil {
			return err
		}
		config, err := readRemoteConfig(root)
		if err != nil {
			return err
		}
		name := config.MachineName
		if name == "" {
			name, err = os.Hostname()
		}
		if err != nil || !remote.ValidDeviceName(name) {
			return errors.New("Set a valid machine name with shiori remote sharing rename NAME")
		}
		fmt.Fprintln(c.stderr, "Waiting for approval on the receiving machine for", name)
		var target targetInfo
		if len(args) == 1 {
			client, err := socketapi.DialUI(c.ctx, root)
			if err != nil {
				return err
			}
			defer client.Close()
			if err := client.Call(c.ctx, "targets.pair", map[string]string{"name": "", "uri": string(b), "deviceName": name}, &target); err != nil {
				return err
			}
		} else {
			store, err := state.Open(root)
			if err != nil {
				return err
			}
			target, err = pairTarget(c.ctx, store, pairTargetRequest{Name: args[1], URI: string(b), DeviceName: name})
			if err != nil {
				return err
			}
		}
		_, err = fmt.Fprintf(c.out, "Paired target %s (device %s, scope %s)\n", target.Name, target.DeviceID, target.Scope)
		return err
	}
	if len(args) > 0 && args[0] == "remove" {
		if len(args) != 2 {
			return errors.New("usage: remote targets remove NAME")
		}
		if err := remote.RemoveTarget(root, args[1]); err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return fmt.Errorf("unknown target %q", args[1])
			}
			return err
		}
		_, err := fmt.Fprintf(c.out, "Removed target %s; revoke its device on the target if needed\n", args[1])
		return err
	}
	opts, err := parse(args, "", "json")
	if err != nil {
		return err
	}
	if opts.help {
		_, err = fmt.Fprintln(c.out, "Usage: shiori remote targets [--json] | pair [NAME] | remove NAME")
		return err
	}
	if len(opts.args) > 0 {
		return errors.New("unknown targets operation")
	}
	targets, err := remote.ListTargets(root)
	if err != nil {
		return err
	}
	if opts.flag("json") {
		return json.NewEncoder(c.out).Encode(targets)
	}
	for _, t := range targets {
		fmt.Fprintf(c.out, "%s\t%s\t%s\n", t.Name, t.URL, t.DeviceID)
	}
	return nil
}

func (c *commandLine) peerUpdate(args []string) error {
	opts, err := parse(args[1:], "target version", "when-idle open json")
	if err != nil {
		return err
	}
	if opts.help {
		_, err := io.WriteString(c.out, help)
		return err
	}
	if opts.get("target") == "" {
		return errors.New("--target is required")
	}
	root, err := state.DefaultRoot()
	if err != nil {
		return err
	}
	target, err := remote.LoadTarget(root, opts.get("target"))
	if err != nil {
		return err
	}
	client := remote.NewClient(target)
	defer client.Close()
	var result update.Response
	status := func() error { return client.RPC(c.ctx, "updates.status", struct{}{}, &result) }
	id, err := domain.NewID()
	if err != nil {
		return err
	}
	q := update.Request{RequestID: id}
	invalid := errors.New("unsupported remote update command")
	if args[0] == "settings" {
		if len(opts.args) < 2 || opts.args[1] != "update.channel" && opts.args[1] != "update.checks" {
			return invalid
		}
		if err = status(); err != nil {
			return err
		}
		if opts.args[0] == "get" && len(opts.args) == 2 {
			return c.json(result.Status)
		}
		if len(opts.args) != 3 || opts.args[0] != "set" {
			return invalid
		}
		q.Action = "preferences"
		q.Channel = result.Status.Channel
		q.Checks = result.Status.Checks
		if opts.args[1] == "update.channel" {
			q.Channel = opts.args[2]
		} else {
			q.Checks = opts.args[2]
		}
	} else {
		switch len(opts.args) {
		case 0:
			if opts.get("version") == "" {
				return errors.New("--version is required for remote proposals")
			}
			q.Action = "propose"
			q.Version = opts.get("version")
			q.Open = opts.flag("open")
			q.WhenIdle = opts.flag("when-idle")
		case 1:
			if opts.args[0] == "status" {
				if err = status(); err != nil {
					return err
				}
				return c.json(result.Status)
			}
			if opts.args[0] != "check" {
				return invalid
			}
			q.Action = "check"
		case 2:
			if opts.args[0] != "confirm" && opts.args[0] != "cancel" {
				return invalid
			}
			q.Action = opts.args[0]
			q.ID = opts.args[1]
		default:
			return invalid
		}
	}
	if err = client.RPC(c.ctx, "updates.manage", q, &result); err != nil {
		return err
	}
	if err = c.json(result.Status); err != nil {
		return err
	}
	if result.Status.Phase == "busy" {
		return errors.New("host is busy")
	}
	return nil
}

// Use the same preflight and generation checks as the desktop controls.
func (c *commandLine) remoteContinuation(root string, target remote.Target, command string, opts options) error {
	count := 2
	if command == "undo-rewind" {
		count = 1
	}
	if len(opts.args) != count || !domain.ValidID(opts.args[0]) {
		return fmt.Errorf("invalid arguments; see shiori remote %s --help", command)
	}
	if opts.flag("fast") && opts.flag("no-fast") {
		return errors.New("choose either --fast or --no-fast")
	}
	store, err := state.Open(root)
	if err != nil {
		return err
	}
	controller := liveController{store: store}
	ref := liveRef{MachineID: target.MachineID, ID: opts.args[0]}
	live, current := controller.read(c.ctx, liveRequest{liveRef: ref})
	if controller.client != nil {
		defer controller.client.Close()
	}
	if !live.Online || current != target {
		return fmt.Errorf("cannot verify session owner (%s)", live.Problem)
	}
	op := targetControl{liveRef: ref, targetRef: targetRef{target.Name, target.DeviceID}, TurnID: live.TurnID,
		DraftGeneration: &live.DraftGeneration, Provider: live.Provider, PermissionMode: live.PermissionMode}
	switch command {
	case "rewind":
		op.Action, op.TargetTurnID = "rewind", opts.args[1]
	case "undo-rewind":
		op.Action = "undoRewind"
	case "continue":
		op.Action, op.Prompt = "send", opts.args[1]
		if opts.has("model") {
			model := opts.get("model")
			op.Model = &model
		}
		if opts.has("effort") {
			effort := opts.get("effort")
			op.Effort = &effort
		}
		if opts.flag("fast") || opts.flag("no-fast") {
			fast := opts.flag("fast")
			op.Fast = &fast
		}
	}
	result := controller.control(c.ctx, op)
	if result.Outcome == "unknown" {
		return errors.New("outcome unknown; check the session on the owner before retrying")
	}
	if result.Outcome != "accepted" {
		return fmt.Errorf("operation rejected (%s)", result.Problem)
	}
	return json.NewEncoder(c.out).Encode(result)
}
