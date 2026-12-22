package provider

import (
	"bytes"
	"context"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

type Diagnostic struct {
	Provider     string `json:"provider"`
	Path         string `json:"path,omitempty"`
	ResolvedPath string `json:"resolvedPath,omitempty"`
	Version      string `json:"version,omitempty"`
	Available    bool   `json:"available"`
	Error        string `json:"error,omitempty"`
}

type DiagnosticReport struct {
	PathsError string       `json:"pathsError,omitempty"`
	Source     string       `json:"source"`
	Providers  []Diagnostic `json:"providers"`
}

// Diagnostics resolves and probes the executables used by provider launches.
func Diagnostics(ctx context.Context) DiagnosticReport {
	report := DiagnosticReport{Source: "local", Providers: make([]Diagnostic, 0, 5)}
	paths, err := readConfiguredPaths()
	if err != nil {
		report.PathsError = "provider-paths.json: " + err.Error()
	}
	for _, name := range []string{"codex", "cursor", "pi", "agy", "claude"} {
		entry := Diagnostic{Provider: name}
		bin := candidateBin(name, paths)
		if strings.ContainsRune(bin, '/') && !filepath.IsAbs(bin) {
			entry.Error = "relative executable path depends on the session working directory"
			report.Providers = append(report.Providers, entry)
			continue
		}
		path, err := exec.LookPath(bin)
		if err != nil {
			entry.Error = err.Error()
			report.Providers = append(report.Providers, entry)
			continue
		}
		path, err = filepath.Abs(path)
		if err != nil {
			entry.Error = err.Error()
			report.Providers = append(report.Providers, entry)
			continue
		}
		entry.Path = path
		if resolved, err := filepath.EvalSymlinks(path); err == nil {
			entry.ResolvedPath = resolved
		}
		if name == "agy" && IsAgyEditor(path) {
			entry.Error = ErrAgyEditor.Error()
			report.Providers = append(report.Providers, entry)
			continue
		}
		probeCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		cmd := exec.CommandContext(probeCtx, path, "--version")
		var output limitedOutput
		cmd.Stdout, cmd.Stderr = &output, &output
		err = cmd.Run()
		if probeCtx.Err() != nil {
			entry.Error = probeCtx.Err().Error()
		} else if err != nil {
			entry.Error = fmt.Sprintf("version command failed: %v", err)
		} else if entry.Version = strings.TrimSpace(output.String()); entry.Version == "" {
			entry.Error = "version command returned empty output"
		} else {
			entry.Available = true
		}
		cancel()
		report.Providers = append(report.Providers, entry)
	}
	return report
}

type limitedOutput struct{ bytes.Buffer }

func (w *limitedOutput) Write(p []byte) (int, error) {
	n := len(p)
	if remaining := 4096 - w.Len(); remaining > 0 {
		if len(p) > remaining {
			p = p[:remaining]
		}
		_, _ = w.Buffer.Write(p)
	}
	return n, nil
}
