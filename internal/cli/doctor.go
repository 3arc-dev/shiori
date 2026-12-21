package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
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
	if report.PathsError != "" {
		fmt.Fprintln(c.out, report.PathsError)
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
	if _, err := os.Lstat(filepath.Join(root, "local/run/ui.sock")); err != nil {
		return report, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 35*time.Second)
	defer cancel()
	client, err := socketapi.DialUI(ctx, root)
	if err != nil {
		return report, err
	}
	defer client.Close()
	if err = client.Call(ctx, "providers.diagnostics", nil, &report); err != nil {
		return report, err
	}
	if report.Source != "daemon" {
		return report, errors.New("Unexpected daemon diagnostics source")
	}
	return report, nil
}
