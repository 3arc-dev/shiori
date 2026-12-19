package cli

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"github.com/3arc-dev/shiori/internal/provider"
	"github.com/3arc-dev/shiori/internal/socketapi"
	"github.com/3arc-dev/shiori/internal/state"
)

func (c *commandLine) doctor(args []string) error {
	opts, err := parse(args, "", "json")
	if err != nil {
		return err
	}
	if opts.help {
		_, err := io.WriteString(c.out, "Usage: shiori doctor [--json]\n")
		return err
	}
	if len(opts.args) != 0 {
		return errors.New("Unexpected arguments")
	}
	root, err := state.DefaultRoot()
	if err != nil {
		return err
	}
	report, err := daemonDiagnostics(root)
	if errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ECONNREFUSED) {
		report = provider.Diagnostics(c.ctx)
	} else if err != nil {
		return err
	}
	history, err := state.DiagnoseHistory(root)
	if err != nil {
		return err
	}
	if opts.flag("json") {
		return c.json(struct {
			provider.DiagnosticReport
			History state.HistoryReport `json:"history"`
		}{report, history})
	}
	if _, err = fmt.Fprintf(c.out, "Provider environment: %s\n", report.Source); err != nil {
		return err
	}
	for _, p := range report.Providers {
		name := p.Provider
		if name == "cursor" {
			name = "Grok Build (cursor)"
		}
		if _, err = fmt.Fprintf(c.out, "\n%s\n", name); err != nil {
			return err
		}
		if p.Path != "" {
			fmt.Fprintf(c.out, "  Path: %s\n", p.Path)
		}
		if p.ResolvedPath != "" && p.ResolvedPath != p.Path {
			fmt.Fprintf(c.out, "  Resolved: %s\n", p.ResolvedPath)
		}
		if p.Version != "" {
			fmt.Fprintf(c.out, "  Version: %s\n", p.Version)
		}
		if p.Error != "" {
			fmt.Fprintf(c.out, "  Unavailable: %s\n", p.Error)
		}
	}
	fmt.Fprintf(c.out, "\nHistory\n  Local machine: %s\n", history.LocalMachineID)
	for _, ns := range history.Namespaces {
		fmt.Fprintf(c.out, "  Machine %s: replayed through batch %d\n", ns.MachineID, ns.ReplayedSequence)
	}
	for _, finding := range history.Findings {
		location := fmt.Sprintf("  Machine %s batch %d", finding.MachineID, finding.Sequence)
		if finding.File != "" {
			location += " " + finding.File
		}
		fmt.Fprintf(c.out, "%s: %s. %s\n", location, finding.Reason, finding.Recovery)
	}
	for _, hint := range history.ProjectMappings {
		fmt.Fprintf(c.out, "  Machine %s session %s: %s project mapping for %s; select a local project explicitly.\n", hint.MachineID, hint.ThreadID, hint.Status, hint.RepoKey)
	}
	return nil
}

func daemonDiagnostics(root string) (provider.DiagnosticReport, error) {
	var report provider.DiagnosticReport
	socketPath := filepath.Join(root, "local", "run", "ui.sock")
	if _, err := os.Lstat(socketPath); err != nil {
		return report, err
	}
	conn, err := net.DialTimeout("unix", socketPath, 3*time.Second)
	if err != nil {
		return report, err
	}
	defer conn.Close()
	raw, err := conn.(*net.UnixConn).SyscallConn()
	if err != nil {
		return report, err
	}
	var peerErr error
	if err := raw.Control(func(fd uintptr) { peerErr = socketapi.VerifyPeerUID(int(fd), os.Getuid()) }); err != nil {
		return report, err
	}
	if peerErr != nil {
		return report, peerErr
	}
	_ = conn.SetDeadline(time.Now().Add(35 * time.Second))
	request, _ := json.Marshal(map[string]any{"v": socketapi.Version, "id": 1, "method": "providers.diagnostics"})
	if err := binary.Write(conn, binary.BigEndian, uint32(len(request))); err != nil {
		return report, err
	}
	if _, err := conn.Write(request); err != nil {
		return report, err
	}
	var length uint32
	if err := binary.Read(conn, binary.BigEndian, &length); err != nil {
		return report, err
	}
	if length == 0 || length > socketapi.ResponseLimit {
		return report, errors.New("Invalid daemon response length")
	}
	data := make([]byte, length)
	if _, err := io.ReadFull(conn, data); err != nil {
		return report, err
	}
	var reply struct {
		Result json.RawMessage  `json:"result"`
		Error  *socketapi.Error `json:"error"`
	}
	if err := json.Unmarshal(data, &reply); err != nil {
		return report, err
	}
	if reply.Error != nil {
		return report, reply.Error
	}
	if err := json.Unmarshal(reply.Result, &report); err != nil {
		return report, err
	}
	if report.Source != "daemon" {
		return report, errors.New("Unexpected daemon diagnostics source")
	}
	return report, nil
}
