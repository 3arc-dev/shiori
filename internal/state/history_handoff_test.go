package state

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/3arc-dev/shiori/internal/domain"
)

func sharedFixture(t *testing.T, from, to *Store) (batch, domain.HandoffLink) {
	t.Helper()
	id, err := domain.NewID()
	if err != nil {
		t.Fatal(err)
	}
	link := domain.HandoffLink{HandoffID: "aaaaaaaa-1234-4abc-88ab-0123456789ab",
		Parent: domain.ThreadRef{MachineID: from.machine, ThreadID: finishedFixture(t, from)},
		Child:  domain.ThreadRef{MachineID: to.machine, ThreadID: id}}
	at := domain.Timestamp(time.Now())
	return batch{version, to.machine, 1, id, at, []change{
		{Kind: "create", Thread: &metadata{Title: "Handoff", Provider: "codex", CreatedAt: at}},
		{Kind: "handoff", Handoff: handoffChange(link)},
	}}, link
}

func pullHistoryFixture(t *testing.T, source, dest *Store, owner string) {
	t.Helper()
	ctx := t.Context()
	m, err := source.HistoryManifest(ctx, owner, 0, 0, 0)
	if err != nil || m.HighWater == 0 || m.Problem() != nil {
		t.Fatal(m, err)
	}
	missing, err := dest.CompareHistory(ctx, source.machine, m)
	if err != nil {
		t.Fatal(err)
	}
	for _, info := range missing {
		if _, err := dest.ReceiveBatch(ctx, m, info, func(put func(uint64, []byte) error) error {
			return source.StreamBatch(ctx, owner, info.Sequence, put)
		}); err != nil {
			t.Fatal(err)
		}
	}
}

func TestSharedHandoffThroughHub(t *testing.T) {
	from, to, hub, reader := newTestStore(t), newTestStore(t), newTestStore(t), newTestStore(t)
	b, link := sharedFixture(t, from, to)
	update(t, to, func(tx *Tx) error { return tx.append(b.ThreadID, b.At, b.Changes...) })
	pullHistoryFixture(t, to, hub, to.machine)
	pullHistoryFixture(t, hub, reader, to.machine)
	requireMissing(t, reader, link.Parent.ThreadID)
	checkChild := func(child domain.Thread) {
		if child.Ref == nil || *child.Ref != link.Child || !child.ReadOnly || child.ParentHandoff == nil || *child.ParentHandoff != link ||
			child.Draft != nil || len(child.Turns) != 0 || child.HandoffFrom != "" {
			t.Fatalf("incorrect child: %+v", child)
		}
		child.ParentHandoff.HandoffID = "must not mutate the cached link"
	}
	assertThread(t, reader, b.ThreadID, checkChild)
	assertThread(t, reader, b.ThreadID, checkChild)
	pullHistoryFixture(t, from, hub, from.machine)
	pullHistoryFixture(t, hub, reader, from.machine)
	reader, err := Open(reader.root)
	if err != nil {
		t.Fatal(err)
	}
	assertThread(t, reader, link.Parent.ThreadID, func(parent domain.Thread) {
		if !slices.Equal(parent.ChildHandoffs, []domain.HandoffLink{link}) {
			t.Fatalf("missing reverse link: %+v", parent)
		}
	})
	if err := reader.Read(func(tx *Tx) error {
		sessions, err := tx.List(nil)
		if len(sessions) != 2 {
			t.Fatal(sessions, err)
		}
		for _, session := range sessions {
			if session.ID == b.ThreadID {
				checkChild(session)
			} else if session.Ref == nil || *session.Ref != link.Parent || !slices.Equal(session.ChildHandoffs, []domain.HandoffLink{link}) {
				t.Fatal(session)
			}
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	update(t, to, func(tx *Tx) error { return tx.append(b.ThreadID, b.At, change{Kind: "delete"}) })
	pullHistoryFixture(t, to, reader, to.machine)
	assertThread(t, reader, link.Parent.ThreadID, func(parent domain.Thread) {
		if len(parent.ChildHandoffs) > 0 {
			t.Fatal("deleted child remains visible")
		}
	})
	if err := to.Update(func(tx *Tx) error {
		another := link
		another.Child.ThreadID = "bbbbbbbb-1234-4abc-88ab-0123456789ab"
		return tx.append(another.Child.ThreadID, b.At, b.Changes[0], change{Kind: "handoff", Handoff: handoffChange(another)})
	}); err == nil {
		t.Fatal("reused handoff ID after deletion")
	}
}

func TestRejectInvalidHandoffBatchBeforeLink(t *testing.T) {
	from, to, reader := newTestStore(t), newTestStore(t), newTestStore(t)
	item, link := sharedFixture(t, from, to)
	data, err := json.Marshal(item)
	if err != nil {
		t.Fatal(err)
	}
	for name, replace := range map[string][2]string{
		"duplicate":    {`"kind":"handoff"`, `"kind":"handoff","kind":"handoff"`},
		"spelling":     {`"handoffId"`, `"handoffID"`},
		"extra":        {`"kind":"handoff"`, `"kind":"handoff","value":null`},
		"same owner":   {link.Parent.MachineID, to.machine},
		"same child":   {link.Parent.ThreadID, link.Child.ThreadID},
		"noncanonical": {link.HandoffID, strings.ToUpper(link.HandoffID)},
		"wrong child":  {`"child":{"machineId":"` + to.machine, `"child":{"machineId":"` + reader.machine},
		"wrong order":  {`"kind":"create"`, `"kind":"handoff"`},
	} {
		t.Run(name, func(t *testing.T) {
			bad := bytes.Replace(data, []byte(replace[0]), []byte(replace[1]), 1)
			if bytes.Equal(bad, data) {
				t.Fatal("test did not change batch")
			}
			if ok, err := reader.ReceiveBatch(t.Context(), Manifest{Owner: to.machine}, syncFixtureInfo(1, bad), func(put func(uint64, []byte) error) error {
				return put(0, bad)
			}); ok || err == nil {
				t.Fatal("accepted invalid link")
			}
			if _, err := os.Stat(filepath.Join(reader.historyDir(to.machine), fileName(1))); !os.IsNotExist(err) {
				t.Fatal("published invalid batch")
			}
		})
	}
}

func TestOldChangesCannotCarryNullHandoff(t *testing.T) {
	var c change
	if err := decodeJSON([]byte(`{"kind":"delete","handoff":null}`), &c, true); err == nil {
		t.Fatal("accepted null handoff")
	}
}

func TestSharedHandoffLegacyIDAndUnresolvedParent(t *testing.T) {
	from, to, reader := newTestStore(t), newTestStore(t), newTestStore(t)
	b, link := sharedFixture(t, from, to)
	link.Parent.ThreadID = "legacy-id"
	if validHandoffParent(domain.ThreadRef{MachineID: from.machine, ThreadID: strings.ToUpper(link.HandoffID)}, to.machine) {
		t.Fatal("noncanonical source UUID")
	}
	update(t, to, func(tx *Tx) error {
		return tx.append(b.ThreadID, b.At, b.Changes[0], change{Kind: "handoff", Handoff: handoffChange(link)})
	})
	copyCanonicalHistory(t, to, reader)
	update(t, reader, func(tx *Tx) error { return tx.append(link.Parent.ThreadID, b.At, b.Changes[0]) })
	assertThread(t, reader, link.Parent.ThreadID, func(parent domain.Thread) {
		if len(parent.ChildHandoffs) != 0 {
			t.Fatal("attributed link to wrong owner")
		}
	})
	update(t, from, func(tx *Tx) error { return tx.append(link.Parent.ThreadID, b.At, b.Changes[0]) })
	copyCanonicalHistory(t, to, from)
	assertThread(t, from, link.Parent.ThreadID, func(parent domain.Thread) {
		if len(parent.ChildHandoffs) != 1 {
			t.Fatal("legacy parent not resolved")
		}
	})
	update(t, from, func(tx *Tx) error { return tx.append(link.Parent.ThreadID, b.At, change{Kind: "delete"}) })
	assertThread(t, from, b.ThreadID, func(child domain.Thread) {
		if child.ParentHandoff == nil || *child.ParentHandoff != link {
			t.Fatal("lost unresolved parent")
		}
	})
}
