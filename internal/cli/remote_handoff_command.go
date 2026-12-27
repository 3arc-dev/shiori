package cli

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/3arc-dev/shiori/internal/domain"
	"github.com/3arc-dev/shiori/internal/remote"
	"github.com/3arc-dev/shiori/internal/socketapi"
	"github.com/3arc-dev/shiori/internal/state"
)

const remoteHandoffUsage = `Usage: shiori remote handoff NAME preview SOURCE_MACHINE_ID SOURCE_SESSION_ID PROJECT_ID PROVIDER PERMISSION_MODE TURNS [--snapshot]
shiori remote handoff NAME list
shiori remote handoff NAME check HANDOFF_ID
shiori remote handoff NAME accept HANDOFF_ID DIGEST
shiori remote handoff NAME send HANDOFF_ID DIGEST CHILD_ID GENERATION
Preview reads the next instruction from stdin and saves the full prompt locally.
Choose 1-3 turns. Inherit uses the target’s provider permissions, which may be unrestricted.
Use --snapshot only for another computer's history snapshot as of the last sync.
Check for secrets and omissions.
Checkouts are not synced. Concurrent edits can conflict even across branches.
Review the prompt and permissions before accept (draft only). Send starts the run.
If the result is uncertain, use check. Do not resend.
`

func (c *commandLine) remoteHandoffCommand(args []string) error {
	if len(args) == 1 && (args[0] == "--help" || args[0] == "-h") {
		_, err := io.WriteString(c.out, remoteHandoffUsage)
		return err
	}
	if len(args) < 2 {
		return errors.New(strings.TrimSpace(remoteHandoffUsage))
	}
	root, err := state.DefaultRoot()
	if err != nil {
		return err
	}
	target, err := remote.LoadTarget(root, args[0])
	if err != nil {
		return err
	}
	method, params, err := remoteHandoffRequest(target, args[1:], c.in)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(c.ctx, 2*time.Minute)
	defer cancel()
	client, err := socketapi.DialUI(ctx, root)
	if err != nil {
		return fmt.Errorf("Remote handoff requires the local daemon: %w", err)
	}
	defer client.Close()
	var result json.RawMessage
	if err := client.Call(ctx, method, params, &result); err != nil {
		if args[1] == "accept" || args[1] == "send" {
			return fmt.Errorf("%w. Run shiori remote handoff %s check %s. Do not resend", err, target.Name, args[2])
		}
		return err
	}
	return writeRemoteHandoffResult(c.out, result)
}

func remoteHandoffRequest(target remote.Target, args []string, in io.Reader) (string, map[string]any, error) {
	usage := errors.New(strings.TrimSpace(remoteHandoffUsage))
	if len(args) == 0 {
		return "", nil, usage
	}
	params := map[string]any{"name": target.Name, "deviceId": target.DeviceID}
	switch args[0] {
	case "list":
		if len(args) != 1 {
			return "", nil, usage
		}
		return "targets.listHandoffs", params, nil
	case "preview":
		if len(args) != 7 && !(len(args) == 8 && args[7] == "--snapshot") {
			return "", nil, usage
		}
		owner, source, project, provider, mode := args[1], args[2], args[3], args[4], args[5]
		if provider == "grok" {
			provider = "cursor"
		}
		if !state.CanonicalOwner(owner) || owner == target.MachineID || !domain.ValidID(source) || !domain.ValidID(project) {
			return "", nil, errors.New("Provide a source machine other than the target, a full session ID and a project ID")
		}
		if !domain.ValidProvider(provider) || !(mode == "inherit" || state.ExplicitRemoteMode(provider, mode)) {
			return "", nil, errors.New("Choose a valid provider and remote permission mode")
		}
		turns, err := strconv.Atoi(args[6])
		if err != nil || turns < 1 || turns > 3 {
			return "", nil, usage
		}
		b, err := io.ReadAll(io.LimitReader(in, socketapi.RequestLimit+1))
		if err != nil {
			return "", nil, err
		}
		if len(b) > socketapi.RequestLimit {
			return "", nil, errors.New("Next instruction exceeds the 1 MiB request limit")
		}
		if !utf8.Valid(b) || strings.TrimSpace(string(b)) == "" {
			return "", nil, errors.New("Provide a non-empty UTF-8 instruction on stdin")
		}
		params["sourceMachineId"], params["sourceId"], params["projectId"] = owner, source, project
		params["provider"], params["permissionMode"] = provider, mode
		params["turns"], params["snapshot"], params["nextInstruction"] = turns, len(args) == 8, string(b)
		return "targets.prepareHandoff", params, nil
	case "check", "accept", "send":
		if len(args) != map[string]int{"check": 2, "accept": 3, "send": 5}[args[0]] || !state.CanonicalOwner(args[1]) {
			return "", nil, usage
		}
		params["action"], params["handoffId"] = args[0], args[1]
		if args[0] != "check" {
			if len(args[2]) != 64 {
				return "", nil, usage
			}
			if _, err := hex.DecodeString(args[2]); err != nil {
				return "", nil, usage
			}
			params["digest"] = args[2]
		}
		if args[0] == "send" {
			generation, err := strconv.ParseUint(args[4], 10, 64)
			if err != nil || generation == 0 || !state.CanonicalOwner(args[3]) {
				return "", nil, usage
			}
			params["id"], params["draftGeneration"] = args[3], generation
		}
		return "targets.handoff", params, nil
	default:
		return "", nil, usage
	}
}

func writeRemoteHandoffResult(out io.Writer, result json.RawMessage) error {
	if _, err := fmt.Fprintln(out, string(result)); err != nil {
		return err
	}
	var response struct {
		Problem string `json:"problem"`
	}
	if err := json.Unmarshal(result, &response); err != nil {
		return err
	}
	if response.Problem != "" {
		return errors.New("Handoff reported a problem. See the JSON output and use check. Do not resend")
	}
	return nil
}
