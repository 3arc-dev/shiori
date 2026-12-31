package main

import (
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"

	"github.com/3arc-dev/shiori/internal/domain"
	"github.com/3arc-dev/shiori/internal/socketclient"
	"github.com/diamondburned/gotk4/pkg/gtk/v4"
)

type permissionID struct{ session, turn, request string }

type requestCard struct {
	remote                    *liveApproval
	control                   liveControl
	id                        permissionID
	event                     domain.Event
	title                     string
	popup, canAnswer, sending bool
}

type waitingSession struct {
	summary  session
	requests []requestCard
}

type permissionUI struct {
	approvalDock, approvalPopup *gtk.Box
	approvalList                *gtk.ScrolledWindow
	waiting                     map[string]*waitingSession
	dismissed, answering        map[permissionID]bool
	shown                       []requestCard
}

func (w *window) buildApprovals(overlay *gtk.Overlay) {
	w.waiting = map[string]*waitingSession{}
	w.dismissed, w.answering = map[permissionID]bool{}, map[permissionID]bool{}
	w.approvalDock = column(4)
	margin(&w.approvalDock.Widget, 2, 22)
	w.approvalDock.SetVisible(false)
	w.approvalPopup = column(6)
	w.approvalPopup.AddCSSClass("approval-popup")
	w.approvalPopup.SetVAlign(gtk.AlignStart)
	w.approvalPopup.SetHAlign(gtk.AlignEnd)
	w.approvalPopup.SetSizeRequest(380, -1)
	margin(&w.approvalPopup.Widget, 8, 12)
	w.approvalPopup.SetVisible(false)
	overlay.AddOverlay(w.approvalPopup)
}

func (s session) waitingForApproval() bool {
	return s.Status == "waiting_permission" && s.writable()
}

func (s session) pendingRequests() []requestCard {
	t := s.last()
	if !s.waitingForApproval() || t.ID == "" || s.CurrentTurnID != "" && s.CurrentTurnID != t.ID {
		return nil
	}
	var cards []requestCard
	for _, e := range t.Events {
		id := str(e, "requestId")
		if e["type"] != "permission" || id == "" || e["decision"] != nil || e["autoApproved"] == true || strings.EqualFold(strings.TrimSpace(str(e, "autoApprovedReason")), "model") {
			continue
		}
		cards = append(cards, requestCard{id: permissionID{s.ID, t.ID, id}, event: e, title: s.ref() + "  " + s.name(), canAnswer: s.CanAnswerPermission == nil || *s.CanAnswerPermission})
	}
	return cards
}

func permissionOptions(e domain.Event, quick bool) []domain.Event {
	var options []domain.Event
	raw, _ := e["options"].([]any)
	for _, v := range raw {
		option, _ := v.(map[string]any)
		if str(option, "optionId") == "" {
			continue
		}
		if quick {
			kind := str(option, "kind")
			if kind != "allow_once" && kind != "reject_once" || slices.ContainsFunc(options, func(other domain.Event) bool { return other["kind"] == kind }) {
				continue
			}
		}
		options = append(options, option)
	}
	return options
}

func permissionLabel(choice domain.Event) string {
	name := str(choice, "name")
	switch choice["kind"] {
	case "allow_once":
		if name == "" || name == "Allow" || name == "Allow once" || name == "Approve" {
			return tr("Allow once")
		}
	case "reject_once":
		if name == "" || name == "Reject" || name == "Deny" || name == "Deny once" {
			return tr("Deny once")
		}
	case "allow_always", "reject_always":
		scope := tr("Always allow")
		if choice["kind"] == "reject_always" {
			scope = tr("Always deny")
		}
		if name == "" || approvalMessage(name) == scope {
			return scope
		}
		return scope + "  ·  " + approvalMessage(name)
	}
	// A provider can use allow_once for an entire turn, or give the
	// operation a more specific scope than the kind alone conveys.
	return approvalMessage(str(choice, "name", "optionId"))
}

func dangerScore(danger, threshold *int) string {
	if danger == nil || threshold == nil || *danger < 0 || *danger > 100 || *threshold < 0 || *threshold > 100 {
		return ""
	}
	return fmt.Sprintf(tr("Danger %d/100  ·  Threshold %d"), *danger, *threshold)
}

func approvalScore(e domain.Event) (string, bool) {
	if e["approvalSource"] == "secret" || e["masked"] == true && e["approvalSource"] != "model" {
		return "", false
	}
	// JSON event numbers arrive as float64. Never round a fractional score.
	number := func(key string) *int {
		v, ok := e[key].(float64)
		if !ok || v != float64(int(v)) {
			return nil
		}
		n := int(v)
		return &n
	}
	return pendingDanger(number("approvalDanger"), number("approvalDangerThreshold"))
}

func pendingDanger(danger, threshold *int) (string, bool) {
	score := dangerScore(danger, threshold)
	return score, score != "" && *danger >= 90
}

func (w *window) syncApprovals() {
	for id, item := range w.waiting {
		if id == w.sel || !reflect.DeepEqual(item.summary, w.seen[id]) {
			delete(w.waiting, id)
		}
	}
	for id, busy := range w.answering {
		s := w.seen[id.session]
		if !busy && (!s.waitingForApproval() || s.CurrentTurnID != "" && s.CurrentTurnID != id.turn) {
			delete(w.answering, id)
		}
	}
	for id := range w.dismissed {
		s := w.seen[id.session]
		if !s.waitingForApproval() || s.CurrentTurnID != "" && s.CurrentTurnID != id.turn {
			delete(w.dismissed, id)
		}
	}
	for _, s := range w.sessions {
		if s.ID == w.sel || !s.waitingForApproval() || w.waiting[s.ID] != nil {
			continue
		}
		// A sidebar summary does not include the choices or operation. Fetch
		// only the active turn, and discard a response for an old selection.
		item := &waitingSession{summary: s}
		w.waiting[s.ID] = item
		var detail session
		w.rpc("threads.get", params{"id": s.ID, "turnLimit": 1}, &detail, func(err error) {
			if w.waiting[s.ID] != item || s.ID == w.sel {
				return
			}
			if err != nil || !matchesSession(detail, s.ID, s.Ref) {
				delete(w.waiting, s.ID)
				return
			}
			item.requests = detail.pendingRequests()
			w.drawApprovals()
		})
	}
	w.drawApprovals()
}

func (w *window) requestCards() []requestCard {
	var cards []requestCard
	for _, s := range w.sessions {
		if !s.waitingForApproval() {
			continue
		}
		var requests []requestCard
		if s.ID == w.sel {
			if w.detail != nil && matchesSession(*w.detail, s.ID, s.Ref) {
				requests = w.detail.pendingRequests()
			}
		} else if item := w.waiting[s.ID]; item != nil && reflect.DeepEqual(item.summary, s) {
			requests = item.requests
		}
		for _, card := range requests {
			if s.CurrentTurnID != "" && s.CurrentTurnID != card.id.turn {
				continue
			}
			card.popup = s.ID != w.sel
			if card.popup && w.dismissed[card.id] {
				continue
			}
			card.canAnswer = card.canAnswer && (s.CanAnswerPermission == nil || *s.CanAnswerPermission)
			// Keep an acknowledged response hidden until the next turn, even
			// if a notification overtakes the detail refresh.
			if busy, submitted := w.answering[card.id]; submitted && !busy {
				continue
			}
			card.sending = w.answering[card.id]
			cards = append(cards, card)
		}
	}
	if p := w.live; p != nil {
		s := p.session
		for _, a := range s.Approvals {
			cards = append(cards, requestCard{remote: &a, control: s.command("answer"), canAnswer: s.CanAnswer && s.Scope == "full" && s.RewindTurnID == "", sending: p.state.locked() || p.refreshing})
		}
	}
	return cards
}

func (w *window) drawApprovals() {
	cards := w.requestCards()
	if reflect.DeepEqual(w.shown, cards) {
		return
	}
	w.shown = cards
	clear(w.approvalDock)
	clear(w.approvalPopup)
	inline := column(6)
	count, high := 0, false
	for _, card := range cards {
		if card.popup {
			if w.approvalPopup.FirstChild() != nil {
				continue
			}
			header := row(6, line(card.title, "strong"), button(tr("Open"), func() { w.open(card.id.session) }, "flat"), icon("window-close", tr("Dismiss"), func() { w.dismissed[card.id] = true; w.drawApprovals() }))
			w.approvalPopup.Append(header)
			w.approvalPopup.Append(approvalScroll(w.approvalCard(card), 230))
		} else {
			count++
			if card.remote != nil {
				_, warn := card.remote.score()
				high = high || warn
				if count == 1 && !card.canAnswer && w.live.session.Scope != "full" {
					inline.Append(paragraph(tr("Only devices with Full access can answer an active request. Refresh the connection after changing access.")))
				}
				w.live.approval(inline, *card.remote, card.canAnswer && !card.sending)
				continue
			}
			_, warn := approvalScore(card.event)
			high = high || warn
			inline.Append(w.approvalCard(card))
		}
	}
	w.approvalPopup.SetVisible(w.approvalPopup.FirstChild() != nil)
	w.approvalDock.SetVisible(count > 0)
	w.approvalList = nil
	if count > 0 {
		title := fmt.Sprintf(tr("Pending approvals  ·  %d"), count)
		if high {
			title += "  ·  ⚠ " + tr("High danger")
		}
		w.approvalDock.Append(label(title, "warning", "strong"))
		w.approvalList = approvalScroll(inline, w.approvalHeight())
		w.approvalDock.Append(w.approvalList)
	}
}

func (w *window) approvalHeight() int {
	if w.compact {
		return 140
	}
	return 260
}

func approvalScroll(content gtk.Widgetter, height int) *gtk.ScrolledWindow {
	s := scroller(content)
	s.SetVExpand(false)
	s.SetMaxContentHeight(height)
	s.SetPropagateNaturalHeight(true)
	return s
}

func approvalHeading(event domain.Event) string {
	if command := str(event, "command"); command != "" {
		return command
	}
	title := str(event, "title")
	if slices.Contains(approvalOperations(event["approvalOperations"]), title) {
		return ""
	}
	return title
}

func permissionCard(score string, high bool) *gtk.Box {
	b := column(6)
	b.AddCSSClass("permission")
	if high {
		b.AddCSSClass("high-danger")
		b.Append(paragraph("⚠  "+score, "strong", "danger-title"))
	} else if score != "" {
		b.Append(paragraph(score, "strong"))
	}
	return b
}

func permissionButton(text string, choose func()) *gtk.Button {
	btn := button("", choose)
	l := label(text)
	l.SetWrap(true)
	btn.SetChild(l)
	return btn
}

func (w *window) approvalCard(card requestCard) *gtk.Box {
	event := card.event
	b := permissionCard(approvalScore(event))
	// Only display a masked operation through the same redaction path as history.
	body := event
	if event["masked"] != true && event["approvalSource"] != "secret" {
		if command := approvalHeading(event); command != "" {
			b.Append(paragraph(command, "monospace", "strong"))
			body = make(domain.Event)
			for key, value := range event {
				if key != "command" && (key != "title" || value != command) {
					body[key] = value
				}
			}
		}
	}
	details := approvalBody(body)
	if details != "" {
		body := paragraph(details)
		if event["masked"] != true && event["approvalSource"] != "secret" && event["approvalOperations"] != nil {
			body.AddCSSClass("monospace")
		}
		b.Append(body)
	}
	if !card.canAnswer {
		b.Append(paragraph(tr("Answer this request on the computer running the session."), "dim-label"))
		return b
	}
	for _, choice := range permissionOptions(event, card.popup) {
		id := str(choice, "optionId")
		btn := permissionButton(permissionLabel(choice), func() { w.answerRequest(card, id) })
		btn.SetSensitive(!card.sending)
		b.Append(btn)
	}
	if card.sending {
		b.Append(label(tr("Sending…"), "dim-label"))
	}
	if commands := exactCandidates(event); len(commands) > 0 && !card.popup {
		b.Append(button(tr("Review exact commands…"), func() { w.exactRules(commands) }, "flat"))
	}
	return b
}

func (w *window) canSubmitAnswer(shown requestCard, option string) bool {
	if _, submitted := w.answering[shown.id]; submitted {
		return false
	}
	for _, current := range w.requestCards() {
		if current.id != shown.id || current.popup != shown.popup || !current.canAnswer || !reflect.DeepEqual(current.event, shown.event) {
			continue
		}
		return slices.ContainsFunc(permissionOptions(current.event, current.popup), func(o domain.Event) bool { return o["optionId"] == option })
	}
	return false
}

func (w *window) answerRequest(card requestCard, option string) {
	if !w.canSubmitAnswer(card, option) {
		return
	}
	id := card.id
	ref := w.seen[id.session].Ref
	w.answering[id] = true
	w.drawApprovals()
	args := params{"id": id.session, "turnId": id.turn, "requestId": id.request, "optionId": option}
	w.rpc("threads.answerPermission", args, nil, func(err error) {
		finish := func(resolved bool) {
			if resolved {
				w.answering[id] = false
			} else {
				delete(w.answering, id)
			}
			delete(w.waiting, id.session)
			w.epoch++
			w.refresh()
		}
		var rpc *socketclient.RPCError
		if errors.As(err, &rpc) && rpc.Code == "conflict" {
			// A different client may already have answered. Never replay a choice.
			var fresh session
			w.rpc("threads.get", params{"id": id.session, "turnLimit": 1}, &fresh, func(readErr error) {
				resolved := readErr == nil && approvalGone(fresh, ref, id)
				if !resolved {
					w.notice(tr("The approval changed. Check the session before answering again."))
				}
				finish(resolved)
			})
			return
		}
		if err != nil {
			w.notice(errorText(err))
		}
		finish(err == nil)
	})
}

func approvalGone(fresh session, ref *domain.ThreadRef, id permissionID) bool {
	return matchesSession(fresh, id.session, ref) && !slices.ContainsFunc(fresh.pendingRequests(), func(c requestCard) bool { return c.id == id })
}
