package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"github.com/3arc-dev/shiori/internal/app"
	"github.com/3arc-dev/shiori/internal/domain"
	"github.com/3arc-dev/shiori/internal/state"
)

type permissionWait struct {
	SessionID string `json:"sessionId"`
	TurnID    string `json:"turnId"`
	Worker    string `json:"worker"`
	Socket    string `json:"socket"`
}

type statusReport struct {
	PermissionWaits   []permissionWait `json:"permissionWaits,omitempty"`
	DaemonInstanceID  string           `json:"daemonInstanceId,omitempty"`
	DeviceScope       string           `json:"deviceScope,omitempty"`
	Capabilities      []string         `json:"capabilities,omitempty"`
	StateRoot         string           `json:"stateRoot"`
	MachineID         string           `json:"machineId"`
	Version           string           `json:"version,omitempty"`
	Threads           int              `json:"sessions"`
	OwnThreads        int              `json:"ownSessions"`
	OtherThreads      int              `json:"otherSessions"`
	ArchivedThreads   int              `json:"archivedSessions"`
	ActiveThreads     int              `json:"activeSessions"`
	RunningRecords    int              `json:"runningRecords"`
	CompletionLogRows int              `json:"completionLogRows"`
	WebhookConfigured bool             `json:"webhookConfigured"`
	ServeLockHeld     bool             `json:"serveLockHeld"`
}

// status summarizes the resolved state root so that the CLI and the GUI can
// be compared when a thread is visible in one but not the other.
func (c *commandLine) status(args []string) error {
	opts, err := parse(args, "", "json")
	if err != nil {
		return err
	}
	if opts.help {
		_, err := io.WriteString(c.out, "Usage: shiori status [--json]\n")
		return err
	}
	if len(opts.args) != 0 {
		return errors.New("Unexpected arguments")
	}
	if err := c.openStore(); err != nil {
		return err
	}
	report, err := c.collectStatus(true)
	if err != nil {
		return err
	}
	for i := range report.PermissionWaits {
		wait := &report.PermissionWaits[i]
		wait.Socket = app.PermissionReachability(report.StateRoot, wait.SessionID)
	}
	if opts.flag("json") {
		return c.json(report)
	}
	return formatStatus(c.out, report)
}

// collectStatus gathers the store-level diagnostics shared by the CLI command
// and the app.status socket method.
func (c *commandLine) collectStatus(includeWaits bool) (statusReport, error) {
	report := statusReport{
		StateRoot: c.store.Root(),
		MachineID: c.store.MachineID(),
		Version:   Version(),
	}
	if err := c.read(func(tx *state.Tx) error {
		threads, err := tx.List(nil)
		if err != nil {
			return err
		}
		for _, t := range threads {
			report.Threads++
			if t.OwnerMachineID == report.MachineID {
				report.OwnThreads++
				if includeWaits && t.Status == "waiting_permission" && len(t.Turns) > 0 {
					turnID := t.Turns[len(t.Turns)-1].ID
					report.PermissionWaits = append(report.PermissionWaits, permissionWait{
						SessionID: t.ID, TurnID: turnID, Worker: tx.PermissionWorkerStatus(t.ID, turnID),
					})
				}
			} else {
				report.OtherThreads++
			}
			if t.ArchivedAt != nil && string(t.ArchivedAt) != "null" {
				report.ArchivedThreads++
			}
			if t.Running() {
				report.ActiveThreads++
			}
		}
		return nil
	}); err != nil {
		return report, err
	}
	runs, err := os.ReadDir(filepath.Join(c.store.Root(), "local", "runs"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return report, err
	}
	report.RunningRecords = len(runs)
	rows, err := countLines(c.store.CompletionFile())
	if err != nil {
		return report, err
	}
	report.CompletionLogRows = rows
	report.WebhookConfigured = webhookConfigured(c.store.Root())
	report.ServeLockHeld = serveLockHeld(c.store.Root())
	return report, nil
}

func formatStatus(out io.Writer, report statusReport) error {
	webhook := "not configured"
	if report.WebhookConfigured {
		webhook = "configured"
	}
	serve := "not held"
	if report.ServeLockHeld {
		serve = "held"
	}
	_, err := fmt.Fprintf(out,
		"State root: %s\nMachine ID: %s\nSessions: %d (local: %d, remote: %d, archived: %d)\nRunning sessions: %d\nRun records: %d\nCompletion log: %d lines\nwebhook: %s\nserve.lock: %s\n",
		report.StateRoot, report.MachineID, report.Threads, report.OwnThreads, report.OtherThreads,
		report.ArchivedThreads, report.ActiveThreads, report.RunningRecords, report.CompletionLogRows, webhook, serve)
	if err != nil {
		return err
	}
	for _, wait := range report.PermissionWaits {
		line := fmt.Sprintf("waiting_permission %s turn %s worker=%s socket=%s", wait.SessionID, wait.TurnID, wait.Worker, wait.Socket)
		if wait.Socket != "reachable" && (wait.Worker == "gone" || wait.Worker == "unknown") {
			line += fmt.Sprintf("  shiori stop-stale %s %s", wait.SessionID, wait.TurnID)
		}
		if _, err := fmt.Fprintln(out, line); err != nil {
			return err
		}
	}
	return nil
}

func (c *commandLine) stopStale(args []string) error {
	opts, err := parse(args, "", "confirm-worker-gone")
	if err != nil {
		return err
	}
	if opts.help || len(opts.args) != 2 {
		const usage = "Usage: shiori stop-stale ID TURN_ID [--confirm-worker-gone]"
		if opts.help {
			_, err := fmt.Fprintln(c.out, usage)
			return err
		}
		return errors.New(usage)
	}
	if !domain.ValidID(opts.args[1]) {
		return domain.Invalid("Specify a valid turn ID")
	}
	if err := c.openStore(); err != nil {
		return err
	}
	var id string
	if err := c.read(func(tx *state.Tx) error {
		var err error
		id, err = tx.ResolveThreadID(opts.args[0])
		return err
	}); err != nil {
		return err
	}
	if app.PermissionReachability(c.store.Root(), id) == "reachable" {
		return errors.New("The approval socket is still reachable")
	}
	return c.store.Update(func(tx *state.Tx) error {
		return tx.StopStalePermission(id, opts.args[1], opts.flag("confirm-worker-gone"), time.Now())
	})
}

func countLines(path string) (int, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	count := 0
	for _, line := range splitLines(data) {
		if len(line) != 0 {
			count++
		}
	}
	return count, nil
}

func splitLines(data []byte) [][]byte {
	var lines [][]byte
	start := 0
	for i, b := range data {
		if b == '\n' {
			lines = append(lines, data[start:i])
			start = i + 1
		}
	}
	if start < len(data) {
		lines = append(lines, data[start:])
	}
	return lines
}

// webhookConfigured reports whether local/config.json holds any webhook
// destination. It never exposes the URL or the keychain service name.
func webhookConfigured(root string) bool {
	data, err := os.ReadFile(filepath.Join(root, "local", "config.json"))
	if err != nil {
		return false
	}
	var config struct {
		Webhook struct {
			URL      string            `json:"url"`
			Projects map[string]string `json:"projects"`
		} `json:"webhook"`
	}
	if json.Unmarshal(data, &config) != nil {
		return false
	}
	return config.Webhook.URL != "" || len(config.Webhook.Projects) != 0
}

// serveLockHeld reports whether some shiori serve or UI core currently keeps
// the serve lock. The probe takes the lock only when nobody else holds it.
func serveLockHeld(root string) bool {
	path := filepath.Join(root, "local", "locks", "serve.lock")
	fd, err := syscall.Open(path, syscall.O_RDWR|syscall.O_CLOEXEC|syscall.O_NOFOLLOW, 0600)
	if err != nil {
		return false
	}
	defer syscall.Close(fd)
	if err := syscall.Flock(fd, syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return true
	}
	_ = syscall.Flock(fd, syscall.LOCK_UN)
	return false
}
