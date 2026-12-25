package store

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/ids"
)

const (
	folderA = "fld_1111111111111111"
	folderB = "fld_2222222222222222"
	runnerA = "con_1111111111111111"
	runnerB = "con_2222222222222222"
)

func wsEvent(id string, refs ...string) event.Event {
	sb := false
	e := event.Event{ID: "wc_" + id, Kind: event.WorkspaceCreated, Time: time.Unix(1, 0), Workspace: id, Machine: runnerA, Sandbox: &sb}
	if len(refs) == 1 {
		e.FolderRef = refs[0]
		return e
	}
	for _, r := range refs {
		e.Folders = append(e.Folders, event.WorkspaceFolderEntry{Name: r, FolderRef: r})
	}
	return e
}

func scEvent(id, ws, asker string) event.Event {
	e := event.Event{ID: "sc_" + id, Kind: event.SessionCreated, Time: time.Unix(2, 0), Session: id, Workspace: ws}
	if asker != "" {
		e.Origin = &event.Origin{Kind: event.OriginAsked, Session: asker, Turn: "t_1"}
	}
	return e
}

func tkEvent(id, session, runner string) event.Event {
	return event.Event{ID: "evt_tk_" + id, Kind: event.TurnTaken, Time: time.Unix(3, 0), Turn: "t_" + id, JobSession: session, Runner: runner}
}

// One rule says where a session works, in the one read (PlaceOf) and on a
// list's row: its working folder and that folder's runner; with none, the
// runner of its first turn; before that, its asker's.
func TestPlaceIsOneRule(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "events.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for _, e := range []event.Event{
		wsEvent("ws_one", folderA), scEvent("one", "ws_one", ""), tkEvent("1", "one", runnerB),
		wsEvent("ws_two", folderA, folderB), scEvent("two", "ws_two", ""), tkEvent("2", "two", runnerA),
		scEvent("bare", "", ""), tkEvent("3", "bare", runnerB), tkEvent("4", "bare", runnerA),
		scEvent("child", "", "bare"), scEvent("grandchild", "", "child"),
		scEvent("beside", "", "one"), // asked from a session with a folder, and has none itself
		scEvent("fresh", "", ""),
		scEvent("early", "ws_late", ""), wsEvent("ws_late", folderB), // opened while its folder was checked
	} {
		if _, err := s.AppendOnce(e); err != nil {
			t.Fatal(err)
		}
	}
	want := map[string]SessionPlace{
		"one": {folderA, runnerA}, "two": {"", runnerA}, "bare": {"", runnerB}, "child": {"", runnerB}, "grandchild": {"", runnerB},
		"beside": {"", runnerA}, "fresh": {}, "early": {folderB, runnerA},
	}
	snap, err := s.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	rows := map[string]SessionPlace{}
	for _, x := range snap.Sessions {
		p := SessionPlace{Runner: x.Runner}
		if x.WorkingFolder != nil {
			p.FolderRef = x.WorkingFolder.Ref
		}
		rows[x.ID] = p
	}
	for id, w := range want {
		got, err := s.PlaceOf(ids.SessionID(id))
		if err != nil || got != w {
			t.Errorf("PlaceOf(%s) = %+v, %v, want %+v", id, got, err, w)
		}
		if rows[id] != w {
			t.Errorf("row %s = %+v, want %+v", id, rows[id], w)
		}
	}
	if len(rows) != len(want) {
		t.Errorf("%d sessions, want %d: a turn.taken makes none", len(rows), len(want))
	}
}

// session.folder is stored with the session's opening or not at all, once, and
// moves no session in the list.
func TestFolderIsWrittenWithTheSession(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "events.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	_, _, _ = s.Append(wsEvent("ws_one", folderA))
	e := scEvent("one", "ws_one", "")
	e.IdempotencyKey, e.RequestHash = "k", "h"
	for range 2 {
		if _, _, _, err := s.AppendForKey(e, "$.session"); err != nil {
			t.Fatal(err)
		}
	}
	evs, err := s.EventsOfKind(string(event.SessionFolder), 0, 10)
	if err != nil || len(evs) != 1 || evs[0].Session != "one" || evs[0].Seq != 3 || s.Last() != 3 {
		t.Fatalf("session.folder events %+v, last %d, %v", evs, s.Last(), err)
	}
	snap, _ := s.Snapshot()
	if len(snap.Sessions) != 1 || snap.Sessions[0].LastSeq != 2 {
		t.Errorf("the folder counted as activity: %+v", snap.Sessions)
	}
}
