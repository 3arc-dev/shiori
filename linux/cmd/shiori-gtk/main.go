// Command shiori-gtk is the Linux desktop client for the local Shiori core.
package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/3arc-dev/shiori/internal/domain"
	"github.com/3arc-dev/shiori/internal/release"
	"github.com/3arc-dev/shiori/internal/socketclient"
	"github.com/3arc-dev/shiori/internal/update"
	"github.com/diamondburned/gotk4/pkg/gio/v2"
	"github.com/diamondburned/gotk4/pkg/glib/v2"
	"github.com/diamondburned/gotk4/pkg/gtk/v4"
)

const desktopID = "dev.3arc.shiori"

func main() {
	if len(os.Args) == 2 && os.Args[1] == "--version" {
		if release.Version == "" {
			fmt.Println("dev")
			return
		}
		fmt.Println(release.Version, release.Commit)
		return
	}
	// Validate the installer's pipe before GTK can reuse a missing descriptor.
	var ready *os.File
	if os.Getenv("SHIORI_INSTALL_NOTIFY") == "1" {
		os.Unsetenv("SHIORI_INSTALL_NOTIFY")
		var stat syscall.Stat_t
		if syscall.Fstat(3, &stat) == nil && stat.Mode&syscall.S_IFMT == syscall.S_IFIFO {
			syscall.CloseOnExec(3)
			ready = os.NewFile(3, "installer")
		}
	}
	glib.SetApplicationName("Shiori")
	// D-Bus forbids a component starting with a digit.
	app := gtk.NewApplication("dev._3arc.shiori", gio.ApplicationHandlesCommandLine)
	var ui *window
	app.ConnectCommandLine(func(command *gio.ApplicationCommandLine) (code int) {
		// A second launcher must not wait for Go to collect its command object.
		defer func() { command.SetExitStatus(code); command.Done() }()
		args := command.Arguments()
		if ui == nil {
			ui = newWindow(app)
			if id := os.Getenv("SHIORI_UPDATE_LAUNCH"); id != "" {
				os.Unsetenv("SHIORI_UPDATE_LAUNCH")
				glib.TimeoutAdd(100, func() bool {
					if !ui.ready || !ui.win.Mapped() {
						return true
					}
					var status struct{ Version string }
					ui.rpc("app.status", nil, &status, func(err error) {
						if err == nil && status.Version == release.Version {
							update.AcknowledgeWindow(id)
							ui.updateOutcome()
						}
					})
					return false
				})
			}
			if ready != nil {
				ui.win.ConnectMap(sync.OnceFunc(func() {
					fmt.Fprintln(ready, "ready")
					ready.Close()
				}))
			}
		}
		ui.win.Present()
		if len(args) > 1 {
			ref, err := linkRef(args[1])
			if err != nil || len(args) != 2 {
				ui.notice(tr("Expected one shiori://session/<id> link."))
				return 1
			}
			ui.pendingRef = ref
			ui.refresh()
		}
		return 0
	})
	status := app.Run(os.Args)
	if ui != nil {
		ui.cancel()
		if ui.core != nil {
			if err := ui.core.Close(); err != nil {
				fmt.Fprintln(os.Stderr, err)
			}
		}
	}
	os.Exit(status)
}

// All window and editor state lives on GTK's thread. No RPC blocks that thread.
type window struct {
	app                                                            *gtk.Application
	win                                                            *gtk.Window
	ctx                                                            context.Context
	cancel                                                         context.CancelFunc
	core                                                           *socketclient.Client
	connecting, loading, refreshAgain, ready, closing, runStarting bool
	pairingComputer                                                bool
	machineName                                                    string
	blankDestination                                               peerDraft
	location                                                       *peerLocation
	peerTargets                                                    []peerTarget
	peerActions                                                    map[string]string
	peerRevision                                                   uint64
	changingHandoffWrites                                          bool
	epoch                                                          uint64

	pendingRef                      string
	prefs                           preferences
	css                             *gtk.CSSProvider
	desktopDark, overrideAppearance bool
	themes                          []theme

	sessions                           []session
	projects                           []domain.Project
	models                             catalog
	quota                              map[string]quotaSnapshot
	quotaAt                            time.Time
	quotaLoading                       bool
	quotaPanel                         *gtk.Box
	issues                             string
	sel                                string
	detail                             *session
	edits                              map[string]*editor
	visits                             visits
	unread, pending                    map[string]bool
	seen                               map[string]session
	sidebar                            *gtk.Box
	search                             *gtk.SearchEntry
	sessionRows, levels                *gtk.Box
	sideScroll                         *gtk.ScrolledWindow
	back, forward, selectedRow         *gtk.Button
	header, alert, mainPane, preview   *gtk.Box
	previewEpoch                       uint64
	draftBanner                        *gtk.Box
	bannerID                           string
	alertText, connection              *gtk.Label
	retry                              *gtk.Button
	sidebarOrder                       []string
	showRefs, showTimes                bool
	shortcutTips                       map[*gtk.Button][2]string
	renaming, focusWhenReady           bool
	searchReturn                       string
	sideControls                       []sideControl
	showAll                            map[string]bool
	resultIDs                          []string
	prefixUntil, escapeUntil, topUntil time.Time
	results                            []*gtk.Button
	searchIndex                        int

	conversation
	composer
	permissionUI
	liveDesktop
}

func newWindow(app *gtk.Application) *window {
	ctx, cancel := context.WithCancel(context.Background())
	w := &window{app: app, ctx: ctx, cancel: cancel, prefs: loadPrefs(), edits: map[string]*editor{}, unread: map[string]bool{}, pending: map[string]bool{}}
	japanese = useJapanese(w.prefs.Language, glib.GetLanguageNames())
	var keyErr error
	bindings, keyErr = parseKeymap(w.prefs.keySource())
	if keyErr != nil {
		bindings, _ = parseKeymap(defaultBindings)
	}
	w.win = gtk.NewWindow()
	w.win.SetApplication(app)
	w.win.SetTitle("Shiori")
	w.win.SetIconName(desktopID)
	w.win.SetDefaultSize(1150, 790)
	w.win.AddCSSClass("shiori")
	w.buildSidebar()
	w.buildConversation()
	w.buildComposer()
	w.applyStyle()

	w.header = row(6)
	w.header.AddCSSClass("session-header")
	w.alertText = paragraph("")
	w.retry = button(tr("Reconnect"), w.connect)
	w.alert = row(8, w.alertText, w.retry, icon("window-close", tr("Dismiss"), func() { w.alert.SetVisible(false) }))
	w.alert.AddCSSClass("notice")
	w.alert.SetVisible(false)
	w.draftBanner = row(8)
	w.draftBanner.AddCSSClass("notice")
	w.draftBanner.SetVisible(false)
	w.mainPane = column(0, w.header, w.alert, w.draftBanner, w.chatPane, w.approvalDock, w.composePane)
	w.mainPane.SetHExpand(true)
	pane := gtk.NewPaned(gtk.OrientationHorizontal)
	pane.SetStartChild(w.sidebar)
	w.preview = column(8)
	w.preview.AddCSSClass("preview")
	w.preview.SetSizeRequest(240, -1)
	w.preview.SetVisible(false)
	split := gtk.NewPaned(gtk.OrientationHorizontal)
	split.SetStartChild(w.mainPane)
	split.SetEndChild(w.preview)
	split.SetShrinkStartChild(false)
	split.SetShrinkEndChild(false)
	split.SetResizeEndChild(false)
	pane.SetEndChild(split)
	pane.SetShrinkStartChild(false)
	pane.SetShrinkEndChild(false)
	pane.SetResizeStartChild(false)
	pane.NotifyProperty("position", func() {
		refs, times := pane.Position() >= 245, pane.Position() >= 355
		if refs != w.showRefs || times != w.showTimes {
			w.showRefs, w.showTimes = refs, times
			if w.ready {
				w.renderSidebar()
			}
		}
	})
	pane.SetPosition(280)
	w.win.SetChild(pane)
	w.shortcuts()
	w.updateShortcutLabels()
	openSession := gio.NewSimpleAction("open-session", glib.NewVariantType("s"))
	openSession.ConnectActivate(func(id *glib.Variant) {
		w.win.Present()
		w.pendingRef = id.String()
		w.refresh()
	})
	w.app.AddAction(openSession)
	// Another installation may own the application ID on this bus.
	quit := gio.NewSimpleAction("quit-for-update", glib.NewVariantType("i"))
	quit.ConnectActivate(func(pid *glib.Variant) {
		if int(pid.Int32()) != os.Getpid() {
			return
		}
		if release.Version != "" {
			if w.hasLocalRun() {
				return
			}
			for _, e := range w.edits {
				if e.busy || e.problem != "" {
					return
				}
			}
		}
		// A previous update may still be waiting for confirmation.
		for _, top := range gtk.WindowListToplevels() {
			if dialog, ok := top.(*gtk.Window); ok && dialog.Visible() && dialog.Modal() {
				dialog.Present()
				return
			}
		}
		w.win.Present()
		w.win.Close()
	})
	w.app.AddAction(quit)
	w.win.NotifyProperty("is-active", func() {
		if w.win.IsActive() {
			w.refreshSuggestion()
			w.refreshPeers()
		} else {
			w.prefixUntil, w.escapeUntil, w.topUntil = time.Time{}, time.Time{}, time.Time{}
		}
		w.readVisibleReply()
	})
	w.poll()
	w.win.ConnectCloseRequest(w.beforeClose)
	w.connect()
	if keyErr != nil {
		w.notice(tr("Using default shortcuts. ") + errorText(keyErr))
	}
	return w
}

func binaryPath() (string, error) {
	if exe, err := os.Executable(); err == nil {
		path := filepath.Join(filepath.Dir(exe), "shiori")
		if _, err := os.Stat(path); err == nil {
			return path, nil
		}
	}
	if release.Version != "" {
		return "", errors.New("Missing bundled Shiori core")
	}
	path, err := exec.LookPath("shiori")
	if err != nil {
		return "", fmt.Errorf(tr("Install shiori beside shiori-gtk or on PATH: %w"), err)
	}
	return filepath.Abs(path)
}

func (w *window) connect() {
	if w.connecting || w.core != nil {
		return
	}
	w.connecting = true
	w.connection.SetText(tr("Connecting…"))
	w.composePane.SetSensitive(false)
	w.alert.SetVisible(false)
	go func() {
		ctx, cancel := context.WithTimeout(w.ctx, 25*time.Second)
		defer cancel()
		path, err := binaryPath()
		var core *socketclient.Client
		if err == nil {
			core, err = socketclient.Open(ctx, path)
		}
		glib.IdleAdd(func() {
			w.connecting = false
			if err != nil {
				w.disconnected(err)
				return
			}
			w.core = core
			if err := writeApprovalLanguage(); err != nil {
				w.notice(tr("Could not update the approval language. ") + errorText(err))
			}
			w.dropLive()
			w.localStatus = liveLocal{}
			w.connection.SetText(tr("Local core"))
			if core.Daemon() {
				w.connection.SetText(tr("Local daemon"))
				w.refreshPeers()
			}
			w.refresh()
			w.watch(core)
			w.loadModels(false)
			w.loadQuota("")
		})
	}()
}

func (w *window) disconnected(err error) {
	old := w.core
	w.core = nil
	w.location = nil
	w.setPeerTargets(nil)
	if w.live != nil {
		w.live.unavailable()
	}
	w.dismissSuggestion()
	w.ready = false
	if old != nil {
		go old.Close()
	}
	w.connection.SetText(tr("Disconnected"))
	w.composePane.SetSensitive(false)
	w.notice(tr("Could not reach the Shiori core. ") + errorText(err))
}

func (w *window) notice(message string) {
	w.alertText.SetText(message)
	w.retry.SetVisible(w.core == nil && !w.connecting)
	w.alert.SetVisible(message != "")
}

func callCore(ctx context.Context, call func(context.Context, string, any, any) error, method string, args, result any) error {
	err := call(ctx, method, args, result)
	// Older daemons reject turnLimit. Retry only this read, whether the
	// caller needs the conversation or the latest pending approvals.
	p, _ := args.(params)
	var rpcErr *socketclient.RPCError
	if method == "threads.get" && p["turnLimit"] != nil && errors.As(err, &rpcErr) && rpcErr.Code == "invalid_params" {
		return call(ctx, method, params{"id": p["id"]}, result)
	}
	return err
}

func (w *window) rpc(method string, args, result any, done func(error)) {
	c := w.core
	if c == nil {
		done(errors.New(tr("Shiori is disconnected")))
		return
	}
	go func() {
		ctx := w.ctx
		timeout := 90 * time.Second
		switch method {
		case "threads.handoff":
			timeout = 0
		case "targets.pair":
			timeout = 6 * time.Minute
		case "app.status", "targets.check", "targets.prepareHandoff", "targets.listHandoffs", "targets.handoff", "remote.handoffWrites":
			timeout = 130 * time.Second
		case "sync.pull":
			timeout = 31 * time.Minute
		}
		if timeout > 0 {
			var stop context.CancelFunc
			ctx, stop = context.WithTimeout(w.ctx, timeout)
			defer stop()
		}
		err := callCore(ctx, c.Call, method, args, result)
		glib.IdleAdd(func() { done(err) })
	}()
}

// Keep quota and activity indicators fresh between notifications.
func (w *window) poll() {
	delay := uint(5000)
	if slices.ContainsFunc(w.sessions, func(s session) bool { return s.Running() && !s.ReadOnly }) {
		delay = 1000
	}
	glib.TimeoutAdd(delay, func() {
		if w.core != nil && !w.loading {
			w.refresh()
		}
		if w.core != nil && time.Since(w.quotaAt) > 5*time.Minute {
			w.loadQuota("")
		}
		w.poll()
	})
}

func (w *window) watch(c *socketclient.Client) {
	go func() {
		err := c.Watch(w.ctx, func(_ string, _ uint64) {
			glib.IdleAdd(func() {
				if w.core == c {
					w.requestRefresh()
				}
			})
		})
		glib.IdleAdd(func() {
			if w.ctx.Err() == nil && w.core == c && err != nil {
				w.disconnected(err)
			}
		})
	}()
}

func (w *window) requestRefresh() {
	if w.refreshAgain {
		return
	}
	w.refreshAgain = true
	glib.TimeoutAdd(100, func() {
		if w.refreshAgain {
			w.refresh()
		}
	})
}

func (w *window) manualRefresh() {
	if w.core == nil {
		w.connect()
		return
	}
	w.epoch++
	w.refreshPeers()
	w.refresh()
}

// Coalesce refreshes. A selection change or a committed edit invalidates
// snapshots already in flight, including an A -> B -> A navigation.
func (w *window) refresh() {
	if w.core == nil {
		return
	}
	if w.loading {
		w.refreshAgain = true
		return
	}
	w.loading = true
	w.refreshAgain = false
	c, id, epoch := w.core, w.sel, w.epoch
	previous := w.detail
	start := -1
	if previous != nil {
		start = previous.earlierCount()
	} else if pos, ok := w.positions[id]; ok {
		start = pos.start
	}
	var expected *domain.ThreadRef
	if i := slices.IndexFunc(w.sessions, func(s session) bool { return s.ID == id }); i >= 0 {
		expected = w.sessions[i].Ref
	}
	go func() {
		var list []session
		var projects []domain.Project
		var detail *session
		ctx, cancel := context.WithTimeout(w.ctx, 60*time.Second)
		defer cancel()
		err := c.Call(ctx, "threads.list", nil, &list)
		_, pins, pinErr := sessionPins()
		if err == nil {
			err = c.Call(ctx, "projects.list", nil, &projects)
		}
		if err == nil && id != "" {
			for _, summary := range list {
				if !matchesSession(summary, id, expected) {
					continue
				}
				// Permissions and queued contents can change without changing the summary.
				detail = &session{}
				readStart := start
				if previous != nil && len(previous.Turns) >= recentTurnLimit {
					readStart = -1
				}
				err = callCore(ctx, c.Call, "threads.get", summary.detailArgs(readStart), detail)
				if err == nil && previous != nil && detail.earlierCount() > start &&
					matchesSession(*detail, id, expected) && !detail.restoreHistory(*previous) {
					detail = &session{}
					err = callCore(ctx, c.Call, "threads.get", summary.detailArgs(start), detail)
				}
				if err == nil && !matchesSession(*detail, id, expected) {
					// A deleted legacy ID may now resolve as a prefix of an unrelated ID.
					detail = nil
				}
				break
			}
		}
		glib.IdleAdd(func() {
			w.loading = false
			if w.core != c || epoch != w.epoch {
				w.refresh()
				return
			}
			if err != nil {
				w.notice(errorText(err))
			} else {
				if pinErr != nil {
					w.notice(tr("Could not read pinned sessions. ") + errorText(pinErr))
				} else if !slices.Equal(w.prefs.Pinned, pins) {
					w.prefs.Pinned = pins
					w.renderSidebar()
					w.renderHeader()
				}
				w.loaded(list, projects, detail)
			}
			if w.refreshAgain && !w.loading {
				w.refresh()
			}
		})
	}()
}

func matchesSession(s session, id string, expected *domain.ThreadRef) bool {
	return s.ID == id && (expected == nil || s.Ref != nil && *s.Ref == *expected && expected.ThreadID == id)
}

func (w *window) loaded(list []session, projects []domain.Project, detail *session) {
	reveal := detail != nil && w.seen[detail.ID].ID == ""
	changed := !reflect.DeepEqual(w.sessions, list) || !reflect.DeepEqual(w.projects, projects)
	if changed && w.ready && slices.ContainsFunc(list, func(s session) bool {
		old := w.seen[s.ID]
		return s.ReadOnly && (old.UpdatedAt != s.UpdatedAt || old.OwnerDisplayName != s.OwnerDisplayName || old.OwnerPrefix != s.OwnerPrefix)
	}) {
		w.refreshPeers()
	}
	w.sessions = list
	w.projects = projects
	w.runStarting = false
	w.trackChanges(list)
	first := !w.ready
	w.ready = true
	w.composePane.SetSensitive(true)
	if w.pendingRef != "" {
		id, err := resolve(list, w.pendingRef)
		w.pendingRef = ""
		if err != nil {
			w.notice(errorText(err))
		} else if id != w.sel {
			w.open(id)
			return
		}
	}
	if first && w.sel == "" && w.edits[""] == nil {
		for _, s := range list {
			if !s.archived() {
				w.open(s.ID)
				return
			}
		}
	}
	if w.sel != "" && detail == nil {
		e := w.edits[w.sel]
		if e == nil || !e.busy && !e.dirty() && e.problem == "" && e.sending == nil {
			w.open("")
			return
		}
		w.stopTimer(e)
	}
	same := reflect.DeepEqual(w.detail, detail)
	w.detail = detail
	if detail != nil {
		if !detail.canChooseMachine() && !detail.archived() {
			w.setDestination(detail.ID, peerDraft{})
		}
		e := w.edits[w.sel]
		if e == nil {
			e = editSession(*detail)
			w.edits[w.sel] = e
		} else {
			before := e.value
			e.observe(*detail)
			if !sameAgent(before, e.value) {
				w.hideOptions()
			}
		}
		if e.dirty() && !e.running && e.problem == "" && !e.busy {
			w.scheduleSave(e)
		}
	} else if w.sel == "" && w.edits[""] == nil {
		w.edits[""] = w.blank("")
	}
	if reveal {
		w.showSelection()
	} else if changed || first {
		w.renderSidebar()
	}
	if changed || first || !same || (detail == nil || !detail.ReadOnly) && w.active != w.edits[w.sel] {
		w.renderHeader()
	}
	// A related session can arrive or disappear without changing the selected detail.
	shared := detail != nil && (detail.ParentHandoff != nil || len(detail.ChildHandoffs) > 0)
	if !same || first || w.first < 0 || changed && shared {
		w.renderConversation()
	}
	w.showEditor()
	w.syncApprovals()
	if !same && w.live != nil && detail != nil && w.live.ref == (liveRef{detail.OwnerMachineID, detail.ID}) && w.live.session.Online {
		w.live.render("")
	}
	w.showLive()
}

func (w *window) open(id string) {
	if id != "" {
		w.visits.record(id)
	}
	w.choose(id)
}

func (w *window) choose(id string) {
	if !w.ready && w.core == nil {
		return
	}
	if e := w.edits[w.sel]; e != nil && w.sel != id {
		w.flush(e, false)
	}
	w.rememberPosition()
	w.epoch++
	w.hidePreview()
	w.escapeUntil, w.topUntil = time.Time{}, time.Time{}
	w.focusWhenReady = false
	w.dropLive()
	w.location = nil
	w.dismissSuggestion()
	delete(w.requestedTurns, w.sel)
	w.sel = id
	w.detail = nil
	if id == w.bannerID {
		w.showDraftBanner(session{})
	}
	w.search.SetText("")
	w.showSelection()
	w.resetChat()
	w.drawApprovals()
	w.renderHeader()
	w.composePane.SetSensitive(false)
	w.refresh()
}

func (w *window) hasLocalRun() bool {
	if w.runStarting || len(w.handingOff) > 0 {
		return true
	}
	for _, e := range w.edits {
		if e.awaiting || e.sending != nil {
			return true
		}
	}
	for key := range w.pending {
		switch method, _, _ := strings.Cut(key, "/"); method {
		case "threads.send", "threads.sendQueued", "threads.steerQueued", "threads.resumeInterrupted", "threads.retryComputerUse":
			return true
		}
	}
	return slices.ContainsFunc(w.sessions, func(s session) bool { return s.Running() && !s.ReadOnly })
}

func (w *window) beforeClose() bool {
	if w.closing {
		return true
	}
	w.closing = true
	w.win.SetSensitive(false)
	for _, e := range w.edits {
		if w.core != nil {
			w.flush(e, false)
		}
	}
	glib.TimeoutAdd(60, func() bool {
		for _, e := range w.edits {
			if e.busy || e.sending != nil {
				return true
			}
		}
		w.win.SetSensitive(true)
		if w.composePane.Visible() {
			w.prompt.GrabFocus()
		}
		w.closing = false
		stopsRuns := w.core != nil && !w.core.Daemon() && w.hasLocalRun()
		for _, e := range w.edits {
			if e.problem != "" || e.dirty() && (e.id != "" || domain.HasPrompt(e.value.Prompt, e.value.Attachments)) {
				message := tr("Some drafts could not be saved. Closing will discard your unsaved edits.")
				if stopsRuns {
					message += tr(" This will also stop runs started by the standalone core.")
				}
				confirm(w.win, tr("Discard unsaved changes?"), message, tr("Discard and close"), w.win.Destroy)
				return false
			}
		}
		if stopsRuns {
			confirm(w.win, tr("Quit Shiori?"), tr("Closing a standalone window stops runs started by its core."), tr("Quit"), w.win.Destroy)
			return false
		}
		w.win.Destroy()
		return false
	})
	return true
}
