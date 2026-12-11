package cli

import (
	"bytes"
	"errors"
	"fmt"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"unicode"
)

const systemdUnitName = "shiori-daemon.service"

// systemdQuote quotes a single unit-file argument and prevents specifier expansion.
func systemdQuote(value string) string {
	return strconv.Quote(strings.ReplaceAll(value, "%", "%%"))
}

func daemonSystemdUnit(binary, home string, env map[string]string) ([]byte, error) {
	if !filepath.IsAbs(home) || strings.IndexFunc(home, unicode.IsControl) >= 0 || strings.HasSuffix(home, " ") || strings.HasSuffix(home, `\`) {
		return nil, errors.New("home directory cannot be represented in a systemd unit")
	}
	var b bytes.Buffer
	b.WriteString("[Unit]\nDescription=Shiori daemon\n\n[Service]\nType=simple\n")
	fmt.Fprintf(&b, "ExecStart=%s daemon\nWorkingDirectory=%s\nRestart=on-failure\nTimeoutStopSec=20\n", systemdQuote(strings.ReplaceAll(binary, "$", "$$")), strings.ReplaceAll(home, "%", "%%"))
	keys := make([]string, 0, len(env))
	for k := range env {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		fmt.Fprintf(&b, "Environment=%s\n", systemdQuote(k+"="+env[k]))
	}
	b.WriteString("\n[Install]\nWantedBy=default.target\n")
	return b.Bytes(), nil
}

func systemctlArgs(operation string) ([]string, error) {
	switch operation {
	case "start", "stop", "restart", "status", "enable", "disable":
		return []string{"--user", operation, systemdUnitName}, nil
	case "uninstall":
		return []string{"--user", "disable", "--now", systemdUnitName}, nil
	case "daemon-reload":
		return []string{"--user", operation}, nil
	default:
		return nil, errors.New("unsupported systemctl operation")
	}
}
