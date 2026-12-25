package store

import (
	"slices"
	"testing"
	"time"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/ids"
)

func ptrBool(b bool) *bool { return &b }

// wsCreated appends a session's workspace.created, the session's own id as
// the workspace's, in a copy (sandbox) or direct.
func wsCreated(t *testing.T, s *Store, session, folder, ref string, sandbox bool) {
	t.Helper()
	mustAppend(t, s, event.Event{ID: "wc_" + session, Kind: event.WorkspaceCreated, Workspace: session,
		Folder: folder, FolderRef: ref, Sandbox: &sandbox, Mode: modeOf(sandbox, "")})
}

// wsStarted appends a turn.started with a real folder and reference, the way an
// existing (pre-workspace) session's events look.
func wsStarted(t *testing.T, s *Store, session, turn, folder, ref string, at time.Time) {
	t.Helper()
	mustAppend(t, s, event.Event{ID: turn, Kind: event.TurnStarted, Session: session, Turn: turn,
		Text: "hi", Harness: "claude", Folder: folder, FolderRef: ref, Time: at})
}

func sessionIn(t *testing.T, s *Store, id string) *Session {
	t.Helper()
	snap, err := s.Sessions(-1, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	for i := range snap.Sessions {
		if snap.Sessions[i].ID == id {
			return &snap.Sessions[i]
		}
	}
	return nil
}

// EnsureDirectWorkspace creates a session's direct workspace carrying the
// folder's machine, so a turn's place (folder AND machine) is the one
// workspace record's -- a multi-runner apply of a gateway or hook session's
// direct workspace routes to the runner that holds it, not an empty machine
// (his rule, 2026-11-21, finishing rule 3). It is idempotent on wc_<session>,
// so the first machine wins and a later turn changes nothing.
func TestEnsureDirectWorkspaceCarriesMachine(t *testing.T) {
	s := newStore(t)
	if err := s.EnsureDirectWorkspace("s_gw", "/src/app", "fld_1111111111111111", "con_2222222222222222"); err != nil {
		t.Fatal(err)
	}
	got, found, err := s.Workspace(ids.WorkspaceID("s_gw"))
	if err != nil {
		t.Fatal(err)
	}
	if !found {
		t.Fatal("no workspace after EnsureDirectWorkspace")
	}
	if got.Machine != "con_2222222222222222" {
		t.Fatalf("machine %q, want the folder's machine", got.Machine)
	}
	if got.Sandbox || got.Folder != "/src/app" || got.FolderRef != "fld_1111111111111111" {
		t.Fatalf("direct workspace folder %q ref %q sandbox %v, want /src/app fld_1111111111111111 false",
			got.Folder, got.FolderRef, got.Sandbox)
	}
	// Its record names its mode, direct.
	if made, found, err := s.EventByID("", "", "wc_s_gw"); err != nil || !found || made.Mode != ModeDirect {
		t.Fatalf("workspace.created mode %q (%v %v), want direct", made.Mode, found, err)
	}
	// A later turn of the same session keeps the first machine (idempotent): an
	// empty machine does not erase it.
	if err := s.EnsureDirectWorkspace("s_gw", "/src/app", "fld_1111111111111111", ""); err != nil {
		t.Fatal(err)
	}
	got, _, err = s.Workspace(ids.WorkspaceID("s_gw"))
	if err != nil {
		t.Fatal(err)
	}
	if got.Machine != "con_2222222222222222" {
		t.Fatalf("after re-run machine %q, want the first machine kept", got.Machine)
	}
	// An empty session is a no-op, not an error.
	if err := s.EnsureDirectWorkspace("", "/x", "", ""); err != nil {
		t.Fatalf("empty session: %v", err)
	}
}

// Store.Workspace reads head_turn from the workspace's turn.changed, applied_turn
// from its latest successful apply, and sets discarded_at when the latest action
// was a discard. An unknown id is not found.
func TestWorkspaceReaderState(t *testing.T) {
	s := newStore(t)
	base := time.Date(2026, 11, 21, 12, 0, 0, 0, time.UTC)
	wsStarted(t, s, "s1", "t1", "/src/app", "fld_aaaaaaaaaaaaaaaa", base)
	wsCreated(t, s, "s1", "/src/app", "fld_aaaaaaaaaaaaaaaa", true)

	if _, found, err := s.Workspace("ws_nope"); err != nil || found {
		t.Fatalf("unknown workspace: found=%v err=%v", found, err)
	}

	// A turn with a changeset makes it the head.
	mustAppend(t, s, event.Event{ID: "c1", Kind: event.TurnChanged, Session: "s1", Turn: "t1",
		Changes: &event.TurnChanges{Isolated: true, Count: 1}, Changeset: "cs_t1", Time: base.Add(time.Minute)})
	if w, _, _ := s.Workspace("s1"); w.HeadTurn != "t1" {
		t.Fatalf("head_turn %q, want t1", w.HeadTurn)
	}
	// A turn whose changeset could not be kept (turn.changed with none) is not
	// appliable, so it does not become the head: the head is the turn an apply
	// goes up to, and the queue reads this same fold (store.Applied). Before
	// 0.6.6 the store said head and the queue said not appliable.
	wsStarted(t, s, "s1", "t1b", "/src/app", "fld_aaaaaaaaaaaaaaaa", base.Add(time.Minute))
	mustAppend(t, s, event.Event{ID: "c1b", Kind: event.TurnChanged, Session: "s1", Turn: "t1b",
		Changes: &event.TurnChanges{Isolated: true, Count: 1}, Time: base.Add(time.Minute)})
	if w, _, _ := s.Workspace("s1"); w.HeadTurn != "t1" {
		t.Fatalf("head_turn %q after a turn with no changeset, want t1", w.HeadTurn)
	}
	if w, _, _ := s.Workspace("s1"); w.AppliedTurn != "" || w.DiscardedAt != nil {
		t.Fatalf("before apply: applied %q discarded %v", w.AppliedTurn, w.DiscardedAt)
	}

	// An apply up to t1.
	mustAppend(t, s, event.Event{ID: "a1", Kind: event.WorkspaceApplied, Session: "s1", Turn: "t1",
		Workspace: "s1", Applied: &event.Applied{Turns: []string{"t1"}, Result: "applied"}, Time: base.Add(2 * time.Minute)})
	if w, _, _ := s.Workspace("s1"); w.AppliedTurn != "t1" || w.DiscardedAt != nil {
		t.Fatalf("after apply: applied %q discarded %v", w.AppliedTurn, w.DiscardedAt)
	}

	// A later discard drops the newer changes and sets discarded_at.
	wsStarted(t, s, "s1", "t2", "/src/app", "fld_aaaaaaaaaaaaaaaa", base.Add(3*time.Minute))
	mustAppend(t, s, event.Event{ID: "c2", Kind: event.TurnChanged, Session: "s1", Turn: "t2",
		Changes: &event.TurnChanges{Isolated: true, Count: 1}, Changeset: "cs_t2", Time: base.Add(4 * time.Minute)})
	mustAppend(t, s, event.Event{ID: "d1", Kind: event.WorkspaceDiscarded, Session: "s1", Workspace: "s1",
		Discarded: &event.Discarded{ResetTo: "cs_applied", DroppedTurns: []string{"t2"}}, Time: base.Add(5 * time.Minute)})
	w, _, _ := s.Workspace("s1")
	if w.AppliedTurn != "t1" {
		t.Fatalf("after discard: applied_turn %q, want t1 (the last successful apply)", w.AppliedTurn)
	}
	if w.DiscardedAt == nil || !w.DiscardedAt.Equal(base.Add(5*time.Minute)) {
		t.Fatalf("after discard: discarded_at %v, want the discard time", w.DiscardedAt)
	}
}

// The snapshot folds each session's workspace and its sandbox mode. A migrated
// session's workspace is its own id; a session whose turn.started names a
// workspace (an explicitly created one, the shape of a turn from W2 on) reports
// that workspace's mode, and it is reported while the turn is only queued or
// running, before any changeset.
func TestSnapshotFoldsWorkspaceAndSandbox(t *testing.T) {
	s := newStore(t)
	base := time.Date(2026, 11, 21, 14, 0, 0, 0, time.UTC)
	wsStarted(t, s, "s_sb", "t_sb", "/src/app", "fld_1111111111111111", base)
	wsStarted(t, s, "s_dir", "t_dir", "/src/lib", "fld_2222222222222222", base.Add(time.Minute))
	wsCreated(t, s, "s_sb", "/src/app", "fld_1111111111111111", true)
	wsCreated(t, s, "s_dir", "/src/lib", "fld_2222222222222222", false)

	if x := sessionIn(t, s, "s_sb"); x == nil || x.Workspace != "s_sb" || !x.Sandbox {
		t.Fatalf("sandbox session: %+v", x)
	}
	if x := sessionIn(t, s, "s_dir"); x == nil || x.Workspace != "s_dir" || x.Sandbox {
		t.Fatalf("direct session: %+v", x)
	}

	// An explicitly created workspace (W2 shape): workspace.created first, then
	// a turn.started that names it. No turn.changed yet -- the turn is still
	// running -- and the session already reports the workspace's sandbox mode.
	ok, err := s.AppendOnce(event.Event{ID: "wc_ws_explicit", Kind: event.WorkspaceCreated, Workspace: "ws_explicit",
		Folder: "/src/new", FolderRef: "fld_4444444444444444", Sandbox: ptrBool(true), Time: base.Add(2 * time.Minute)})
	if err != nil || !ok {
		t.Fatalf("workspace.created: ok=%v err=%v", ok, err)
	}
	mustAppend(t, s, event.Event{ID: "t_new", Kind: event.TurnStarted, Session: "s_new", Turn: "t_new",
		Text: "hi", Harness: "claude", Folder: "/src/new", FolderRef: "fld_4444444444444444",
		Workspace: "ws_explicit", Time: base.Add(3 * time.Minute)})
	if x := sessionIn(t, s, "s_new"); x == nil || x.Workspace != "ws_explicit" || !x.Sandbox {
		t.Fatalf("explicit-workspace session while running: %+v", x)
	}
}

// WorkspaceOf resolves a session's workspace: the one its session.created or
// turn.started names, or the session's own id for a migrated session, and not
// found for an unknown session.
func TestWorkspaceOf(t *testing.T) {
	s := newStore(t)
	base := time.Date(2026, 11, 21, 20, 0, 0, 0, time.UTC)
	// A session created in an explicit workspace.
	if _, err := s.AppendOnce(event.Event{ID: "sc_s_a", Kind: event.SessionCreated, Session: "s_a",
		Workspace: "ws_a", Time: base}); err != nil {
		t.Fatal(err)
	}
	// A migrated session: a turn with no workspace field.
	wsStarted(t, s, "s_b", "t_b", "/src/app", "fld_8888888888888888", base.Add(time.Minute))

	for _, c := range []struct {
		session, want string
		found         bool
	}{
		{"s_a", "ws_a", true},    // from session.created
		{"s_b", "s_b", true},     // migrated: its own id
		{"s_unknown", "", false}, // not in the record
	} {
		got, found, err := s.WorkspaceOf(ids.SessionID(c.session))
		if err != nil {
			t.Fatal(err)
		}
		if found != c.found || string(got) != c.want {
			t.Errorf("WorkspaceOf(%q) = %q,%v, want %q,%v", c.session, got, found, c.want, c.found)
		}
	}
}

// Renaming a session that was created with a title records that title as the
// old one, not an empty string or the first message.
func TestRenameKeepsCreatedTitleAsOld(t *testing.T) {
	s := newStore(t)
	base := time.Date(2026, 11, 21, 19, 0, 0, 0, time.UTC)
	if _, err := s.AppendOnce(event.Event{ID: "sc_s_t", Kind: event.SessionCreated, Session: "s_t",
		Workspace: "ws_t", Title: "First name", Time: base}); err != nil {
		t.Fatal(err)
	}
	out, err := s.Rename(event.Event{ID: "r1", Session: "s_t", Title: "Second name", Time: base.Add(time.Minute)})
	if err != nil {
		t.Fatal(err)
	}
	if out.OldTitle != "First name" {
		t.Fatalf("old_title %q, want the session.created title", out.OldTitle)
	}
}

// The applied state counts a turn's files only from a whole list: a turn
// whose list was cut or partial counts as changing files, and a cut or
// partial flag reads back whole (true, false or absent), never as an error.
// So an asked workspace is put away (applied.State.NothingToApply) only when every
// unapplied turn changed no file.
func TestAppliedCountsFilesFromAWholeList(t *testing.T) {
	base := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		name  string
		ch    event.TurnChanges
		empty bool
	}{
		{"no files, whole", event.TurnChanges{Isolated: true, From: "c0", To: "c0", Count: 0}, true},
		{"no files, truncated false", event.TurnChanges{Isolated: true, From: "c0", To: "c0", Count: 0, Truncated: false}, true},
		{"a file", event.TurnChanges{Isolated: true, From: "c0", To: "c1", Count: 1}, false},
		{"no files, cut", event.TurnChanges{Isolated: true, From: "c0", To: "c0", Count: 0, Truncated: true}, false},
		{"no files, partial", event.TurnChanges{Isolated: true, From: "c0", To: "c0", Count: 0, Partial: true}, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			s := newStore(t)
			wsStarted(t, s, "s1", "t1", "/src/app", "fld_aaaaaaaaaaaaaaaa", base)
			wsCreated(t, s, "s1", "/src/app", "fld_aaaaaaaaaaaaaaaa", true)
			ch := c.ch
			mustAppend(t, s, event.Event{ID: "c1", Kind: event.TurnChanged, Session: "s1", Turn: "t1",
				Changes: &ch, Changeset: "cs_t1", Time: base.Add(time.Minute)})
			st, err := s.Applied("s1")
			if err != nil {
				t.Fatal(err)
			}
			if st.Settled() || st.NothingToApply() != c.empty {
				t.Fatalf("settled %v, empty %v, want not settled and empty %v", st.Settled(), st.NothingToApply(), c.empty)
			}
		})
	}
}

// A workspace's sessions, one workspace at a time and all at once, agree:
// those a session.created names it in, and a session from before workspaces
// as its own. A policy's rule on a session holds for the workspace that holds
// it (api, decideWorkspace).
func TestSessionsIn(t *testing.T) {
	s := newStore(t)
	base := time.Date(2026, 11, 21, 20, 0, 0, 0, time.UTC)
	for _, sc := range []struct{ session, ws string }{{"s_a", "ws_a"}, {"s_c", "ws_a"}, {"s_d", "ws_d"}} {
		if _, err := s.AppendOnce(event.Event{ID: "sc_" + sc.session, Kind: event.SessionCreated, Session: sc.session, Workspace: sc.ws, Time: base}); err != nil {
			t.Fatal(err)
		}
	}
	wsStarted(t, s, "s_b", "t_b", "/src/app", "fld_8888888888888888", base.Add(time.Minute))
	all, err := s.WorkspaceSessions()
	if err != nil {
		t.Fatal(err)
	}
	for ws, want := range map[ids.WorkspaceID][]string{"ws_a": {"s_a", "s_c"}, "ws_d": {"s_d"}, "s_b": {"s_b"}, "ws_none": nil} {
		got, err := s.SessionsIn(ws)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(got, want) {
			t.Errorf("SessionsIn(%s) = %v, want %v", ws, got, want)
		}
		each := slices.Clone(all[ws])
		slices.Sort(each)
		if !slices.Equal(each, want) {
			t.Errorf("WorkspaceSessions()[%s] = %v, want %v", ws, each, want)
		}
	}
}
