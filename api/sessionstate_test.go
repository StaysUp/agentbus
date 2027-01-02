package api

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/run"
)

// A session's state is its latest turn's, read when the session is read, on
// the list and on the single session alike: a session stores none. A stop
// shows as canceled at once.
func TestSessionShowsItsLatestTurnsState(t *testing.T) {
	t.Parallel()
	e := newJobsEnv(t)
	sess := e.newSession(t, "/tmp", false)
	resp, raw := do(t, e.req(t, "POST", "/api/v0/turns", strings.NewReader(`{"session":"`+sess+`","agent":"claude","prompt":"hi"}`)))
	var st Started
	if resp.StatusCode != http.StatusAccepted || json.Unmarshal([]byte(raw), &st) != nil {
		t.Fatalf("POST /turns: %d %s", resp.StatusCode, raw)
	}
	state := func() (list, one string) {
		t.Helper()
		var snap Snapshot
		if code := getJSON(t, e, "/api/v0/sessions", &snap); code != 200 || len(snap.Sessions) != 1 {
			t.Fatalf("list: %d %+v", code, snap.Sessions)
		}
		var o OneSession
		if code := getJSON(t, e, "/api/v0/sessions/"+sess, &o); code != 200 {
			t.Fatalf("get: %d", code)
		}
		return snap.Sessions[0].State, o.Session.State
	}
	if l, o := state(); l != "submitted" || o != "submitted" {
		t.Fatalf("a queued turn's session reads %q and %q, want submitted", l, o)
	}
	if resp, raw := do(t, e.req(t, "POST", "/api/v0/turns/"+st.Turn+"/stop", nil)); resp.StatusCode != http.StatusAccepted {
		t.Fatalf("stop: %d %s", resp.StatusCode, raw)
	}
	if l, o := state(); l != "canceled" || o != "canceled" {
		t.Fatalf("a stopped turn's session reads %q and %q, want canceled", l, o)
	}
}

// A setup failure leaves no turn.started to name the session or its folder.
func TestSessionAfterFirstTurnFailsToStart(t *testing.T) {
	t.Parallel()
	e := turnsEnv(t, func(string, string, run.Access) (run.Launch, error) { return run.Launch{}, run.ErrNotFound })
	ref, machine := e.folderRef(t, t.TempDir())
	id := e.makeSession(t, e.makeWorkspace(t, ref, machine, false))
	code, st, raw := postTurnBody(t, e, `{"session":"`+id+`","agent":"claude","prompt":"Fix the\n  cart bug"}`)
	if code != http.StatusAccepted {
		t.Fatalf("post turn: %d %s", code, raw)
	}
	if got := endedTurn(t, e, st.Turn); got.State != "failed" || !got.Started.IsZero() {
		t.Fatalf("want a failure before start, got %+v", got)
	}
	var list Snapshot
	var one OneSession
	if getJSON(t, e, "/api/v0/sessions", &list) != 200 || len(list.Sessions) != 1 ||
		getJSON(t, e, "/api/v0/sessions/"+id, &one) != 200 {
		t.Fatal("could not read the session")
	}
	for _, s := range []Session{list.Sessions[0], one.Session} {
		if s.Title != "Fix the cart bug" || s.FolderRef != ref || s.Turns != 0 || s.State != "failed" {
			t.Errorf("title %q, folder_ref %q, turns %d, state %q", s.Title, s.FolderRef, s.Turns, s.State)
		}
	}
	// A key can read sessions without being able to read turns or list folders.
	for _, tc := range []struct {
		forbid        string
		title, folder bool
	}{
		{"getTurn", false, true},
		{"listFolders", true, false},
	} {
		reader := keyWith(t, e, token, "no "+tc.forbid, `"policy":{"forbid":[{"action":"`+tc.forbid+`"}]}`)
		code, raw := with(t, e, reader.Key, "GET", "/api/v0/sessions", "")
		if code != 200 || !strings.Contains(raw, id) || strings.Contains(raw, "cart") != tc.title || strings.Contains(raw, ref) != tc.folder {
			t.Errorf("without %s: %d %s", tc.forbid, code, raw)
		}
	}
	// The prompt is visible only with getTurn. A rename must not copy it into the record.
	code, raw = renameReq(t, e, id, `{"title":"My cart"}`)
	if code != 200 || strings.Contains(raw, `"old_title"`) || sessionRow(t, e, id).Title != "My cart" {
		t.Fatalf("rename: %d %s", code, raw)
	}
	events := getAs(t, e, token, "/api/v0/sessions/"+id+"/events")
	if !strings.Contains(events, `"session.renamed"`) || strings.Contains(events, `"old_title"`) {
		t.Errorf("rename event: %s", events)
	}
}

func sessionViews(t *testing.T, e *env, id string) (Session, Session) {
	t.Helper()
	var list Snapshot
	var one OneSession
	if getJSON(t, e, "/api/v0/sessions", &list) != 200 || getJSON(t, e, "/api/v0/sessions/"+id, &one) != 200 {
		t.Fatal("could not read the session")
	}
	for _, s := range list.Sessions {
		if s.ID == id {
			return s, one.Session
		}
	}
	t.Fatalf("session %s missing from the list", id)
	return Session{}, Session{}
}

func wantSession(t *testing.T, e *env, id, title, folderRef, state string) {
	t.Helper()
	list, one := sessionViews(t, e, id)
	for _, s := range []Session{list, one} {
		if s.Title != title || s.FolderRef != folderRef || s.State != state {
			t.Errorf("title %q, folder_ref %q, state %q; want %q, %q, %q", s.Title, s.FolderRef, s.State, title, folderRef, state)
		}
	}
}

// A retry keeps the first message and folder: while it waits, after it fails,
// and after a later turn starts.
func TestSessionRetryKeepsTheFirstMessageAndFolder(t *testing.T) {
	t.Parallel()
	e := turnsEnv(t, func(string, string, run.Access) (run.Launch, error) { return run.Launch{}, run.ErrNotFound })
	ref, machine := e.folderRef(t, t.TempDir())
	id := e.makeSession(t, e.makeWorkspace(t, ref, machine, false))
	code, first, raw := postTurnBody(t, e, `{"session":"`+id+`","agent":"claude","prompt":"Fix the cart bug"}`)
	if code != http.StatusAccepted {
		t.Fatalf("first turn: %d %s", code, raw)
	}
	if got := endedTurn(t, e, first.Turn); got.State != "failed" || !got.Started.IsZero() {
		t.Fatalf("want a failure before start, got %+v", got)
	}
	wantSession(t, e, id, "Fix the cart bug", ref, "failed")

	code, retry, raw := postTurnBody(t, e, `{"session":"`+id+`","agent":"claude","prompt":"Please try again"}`)
	if code != http.StatusAccepted {
		t.Fatalf("retry: %d %s", code, raw)
	}
	if got := endedTurn(t, e, retry.Turn); got.State != "failed" || !got.Started.IsZero() {
		t.Fatalf("want the retry to fail before start, got %+v", got)
	}
	wantSession(t, e, id, "Fix the cart bug", ref, "failed")

	now := time.Now().UTC()
	if _, _, err := e.store.Append(event.Event{ID: "ts_retry", Kind: event.TurnStarted, Time: now, Session: id, Turn: retry.Turn, Text: "Please try again", Harness: "claude", Folder: t.TempDir(), FolderRef: ref, Machine: machine}); err != nil {
		t.Fatal(err)
	}
	list, one := sessionViews(t, e, id)
	for _, s := range []Session{list, one} {
		if s.Title != "Fix the cart bug" || s.Turns == 0 {
			t.Errorf("after a later start: title %q, turns %d", s.Title, s.Turns)
		}
	}
	code, raw = renameReq(t, e, id, `{"title":"My cart"}`)
	list, one = sessionViews(t, e, id)
	if code != 200 || list.Title != "My cart" || one.Title != "My cart" {
		t.Fatalf("rename after retry: %d %s", code, raw)
	}
}

// A first turn that is waiting, then stopped before it starts, still shows
// the message and folder. A retry keeps the first message.
func TestSessionStoppedBeforeStartKeepsItsMessageAndFolder(t *testing.T) {
	t.Parallel()
	e := newJobsEnv(t)
	ref, machine := e.folderRef(t, t.TempDir())
	id := e.makeSession(t, e.makeWorkspace(t, ref, machine, false))
	code, first, raw := postTurnBody(t, e, `{"session":"`+id+`","agent":"claude","prompt":"Fix the cart bug"}`)
	if code != http.StatusAccepted {
		t.Fatalf("first turn: %d %s", code, raw)
	}
	wantSession(t, e, id, "Fix the cart bug", ref, "submitted")
	if resp, raw := do(t, e.req(t, "POST", "/api/v0/turns/"+first.Turn+"/stop", nil)); resp.StatusCode != http.StatusAccepted {
		t.Fatalf("stop: %d %s", resp.StatusCode, raw)
	}
	wantSession(t, e, id, "Fix the cart bug", ref, "canceled")

	code, _, raw = postTurnBody(t, e, `{"session":"`+id+`","agent":"claude","prompt":"Please try again"}`)
	if code != http.StatusAccepted {
		t.Fatalf("retry: %d %s", code, raw)
	}
	wantSession(t, e, id, "Fix the cart bug", ref, "submitted")
}

// A stale folder report still names the folder. The machine last said it
// was there; a missed probe does not hide the reference.
func TestSessionKeepsFolderWhenReportIsStale(t *testing.T) {
	t.Parallel()
	e := newJobsEnv(t)
	ref, machine := e.folderRef(t, t.TempDir())
	id := e.makeSession(t, e.makeWorkspace(t, ref, machine, false))
	code, _, raw := postTurnBody(t, e, `{"session":"`+id+`","agent":"claude","prompt":"Fix the cart bug"}`)
	if code != http.StatusAccepted {
		t.Fatalf("post turn: %d %s", code, raw)
	}
	wantSession(t, e, id, "Fix the cart bug", ref, "submitted")
	onJobs(t, e, `UPDATE runners SET reported = ? WHERE id = ?`, time.Now().Add(-time.Hour).UnixNano(), e.reporter)
	wantSession(t, e, id, "Fix the cart bug", ref, "submitted")
}

// After the first turn starts, the title is the text the record kept.
// The queued prompt must not replace a credential the record hid.
func TestSessionKeepsTheRecordedTitleAfterTheTurnStarts(t *testing.T) {
	t.Parallel()
	e := newJobsEnv(t)
	ref, machine := e.folderRef(t, t.TempDir())
	r := e.signIn(t, &queue.Capabilities{Wall: &queue.WallReport{Engine: "srt", Levels: []string{queue.WallCopy}, InPlace: true}, Machine: machine})
	id := e.makeSession(t, e.makeWorkspace(t, ref, machine, false))
	code, first, raw := postTurnBody(t, e, `{"session":"`+id+`","agent":"claude","prompt":"use key SECRETVALUE"}`)
	if code != http.StatusAccepted {
		t.Fatalf("first turn: %d %s", code, raw)
	}
	j, a, ok, err := e.q.Take(r.ID, time.Minute, queue.LaneInteractive)
	if err != nil || !ok || j.Turn != first.Turn {
		t.Fatalf("take: ok=%v turn=%s err=%v", ok, j.Turn, err)
	}
	if _, _, err := e.q.Start(r.ID, a.ID, a.Number, time.Minute); err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.q.AddEvents(r.ID, a.ID, a.Number, 1, []queue.AttemptEvent{{
		Seq: 1, Time: time.Now().UTC(), Kind: "turn.created",
		Data: json.RawMessage(`{"session":"` + j.Session + `","turn":"` + j.Turn + `"}`),
	}}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.store.Append(event.Event{ID: "ts_hidden", Kind: event.TurnStarted, Time: time.Now().UTC(), Session: id, Turn: first.Turn, Text: "use key [hidden]", Harness: "claude", FolderRef: ref, Machine: machine}); err != nil {
		t.Fatal(err)
	}
	list, one := sessionViews(t, e, id)
	for _, s := range []Session{list, one} {
		if s.Title != "use key [hidden]" || strings.Contains(s.Title, "SECRETVALUE") {
			t.Errorf("title %q, want the recorded text", s.Title)
		}
	}
}

// A session first seen from a terminal already has a title. A later
// continuation that is still waiting must not replace it.
func TestTerminalSessionKeepsItsTitleWhenAContinuationWaits(t *testing.T) {
	t.Parallel()
	e := newJobsEnv(t)
	folder := t.TempDir()
	ref, machine := e.folderRef(t, folder)
	now, no := time.Now().UTC(), false
	for _, ev := range []event.Event{
		{ID: "wc_term", Kind: event.WorkspaceCreated, Time: now, Workspace: "term", Folder: folder, FolderRef: ref, Machine: machine, Sandbox: &no},
		{ID: "ts_term", Kind: event.TurnStarted, Time: now, Session: "term", Turn: "t_term", Text: "From the terminal", Harness: "claude", Folder: folder, FolderRef: ref, Machine: machine},
	} {
		if _, _, err := e.store.Append(ev); err != nil {
			t.Fatal(err)
		}
	}
	code, _, raw := postTurnBody(t, e, `{"session":"term","agent":"claude","prompt":"Please continue"}`)
	if code != http.StatusAccepted {
		t.Fatalf("continuation: %d %s", code, raw)
	}
	wantSession(t, e, "term", "From the terminal", "", "submitted")
}

// A folder its machine reports missing is left out. The title stays.
func TestSessionHidesAMissingFolder(t *testing.T) {
	t.Parallel()
	e := newJobsEnv(t)
	ref, machine := e.folderRef(t, t.TempDir())
	id := e.makeSession(t, e.makeWorkspace(t, ref, machine, false))
	code, _, raw := postTurnBody(t, e, `{"session":"`+id+`","agent":"claude","prompt":"Fix the cart bug"}`)
	if code != http.StatusAccepted {
		t.Fatalf("post turn: %d %s", code, raw)
	}
	wantSession(t, e, id, "Fix the cart bug", ref, "submitted")
	reportMissing(t, e)
	wantSession(t, e, id, "Fix the cart bug", "", "submitted")
}

// After a missing folder leaves the report, the reference stays hidden.
// An absent report is not a sign the folder is there.
func TestSessionHidesAFolderTheReportDropped(t *testing.T) {
	t.Parallel()
	e := newJobsEnv(t)
	ref, machine := e.folderRef(t, t.TempDir())
	id := e.makeSession(t, e.makeWorkspace(t, ref, machine, false))
	code, _, raw := postTurnBody(t, e, `{"session":"`+id+`","agent":"claude","prompt":"Fix the cart bug"}`)
	if code != http.StatusAccepted {
		t.Fatalf("post turn: %d %s", code, raw)
	}
	wantSession(t, e, id, "Fix the cart bug", ref, "submitted")
	c := &queue.Capabilities{Machine: machine}
	if r, err := e.q.GetRunner(queue.DefaultTeam, e.reporter); err == nil {
		e.gen = max(e.gen, r.Generation)
	}
	e.gen++
	if _, err := e.q.RunnerBeat(e.reporter, queue.Beat{Generation: e.gen, Report: c, Probed: true}); err != nil {
		t.Fatal(err)
	}
	wantSession(t, e, id, "Fix the cart bug", "", "submitted")
}

// A key that cannot list a machine's folders does not get that folder on
// the session. GET /api/v0/folders already leaves it out.
func TestSessionHidesAFolderTheKeyCannotList(t *testing.T) {
	t.Parallel()
	e := newJobsEnv(t)
	ref, machine := e.folderRef(t, t.TempDir())
	id := e.makeSession(t, e.makeWorkspace(t, ref, machine, false))
	code, _, raw := postTurnBody(t, e, `{"session":"`+id+`","agent":"claude","prompt":"Fix the cart bug"}`)
	if code != http.StatusAccepted {
		t.Fatalf("post turn: %d %s", code, raw)
	}
	owner := keyWith(t, e, token, "folder owner", "")
	giveMachine(t, e, machine, owner.ID)
	reader := keyWith(t, e, token, "no folders of owner", `"policy":{"forbid":[{"action":"listFolders","on":"Tree::`+owner.ID+`"}]}`)
	code, folders := with(t, e, reader.Key, "GET", "/api/v0/folders", "")
	if code != 200 || strings.Contains(folders, ref) {
		t.Fatalf("folders: %d %s", code, folders)
	}
	code, sessions := with(t, e, reader.Key, "GET", "/api/v0/sessions", "")
	if code != 200 || !strings.Contains(sessions, id) || strings.Contains(sessions, ref) {
		t.Errorf("sessions: %d %s", code, sessions)
	}
	code, one := with(t, e, reader.Key, "GET", "/api/v0/sessions/"+id, "")
	if code != 200 || strings.Contains(one, ref) {
		t.Errorf("session: %d %s", code, one)
	}
}

// A pinned page keeps the title the snapshot had. If the first turn starts
// after the pin, the raw prompt must not fill that empty title.
func TestPinnedSessionLeavesTitleEmptyAfterTheFirstTurnStarts(t *testing.T) {
	t.Parallel()
	e := newJobsEnv(t)
	ref, machine := e.folderRef(t, t.TempDir())
	r := e.signIn(t, &queue.Capabilities{Wall: &queue.WallReport{Engine: "srt", Levels: []string{queue.WallCopy}, InPlace: true}, Machine: machine})
	id := e.makeSession(t, e.makeWorkspace(t, ref, machine, false))
	code, first, raw := postTurnBody(t, e, `{"session":"`+id+`","agent":"claude","prompt":"use key SECRETVALUE"}`)
	if code != http.StatusAccepted {
		t.Fatalf("first turn: %d %s", code, raw)
	}
	var pin Snapshot
	if getJSON(t, e, "/api/v0/sessions", &pin) != 200 {
		t.Fatal("pin")
	}
	j, a, ok, err := e.q.Take(r.ID, time.Minute, queue.LaneInteractive)
	if err != nil || !ok || j.Turn != first.Turn {
		t.Fatalf("take: ok=%v turn=%s err=%v", ok, j.Turn, err)
	}
	if _, _, err := e.q.Start(r.ID, a.ID, a.Number, time.Minute); err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.q.AddEvents(r.ID, a.ID, a.Number, 1, []queue.AttemptEvent{{
		Seq: 1, Time: time.Now().UTC(), Kind: "turn.created",
		Data: json.RawMessage(`{"session":"` + j.Session + `","turn":"` + j.Turn + `"}`),
	}}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.store.Append(event.Event{ID: "ts_hidden", Kind: event.TurnStarted, Time: time.Now().UTC(), Session: id, Turn: first.Turn, Text: "use key [hidden]", Harness: "claude", FolderRef: ref, Machine: machine}); err != nil {
		t.Fatal(err)
	}
	var pinned Snapshot
	path := "/api/v0/sessions?store=" + pin.Store + "&after=" + strconv.FormatInt(pin.Seq, 10)
	if getJSON(t, e, path, &pinned) != 200 || len(pinned.Sessions) != 1 {
		t.Fatalf("pinned: %+v", pinned.Sessions)
	}
	if pinned.Sessions[0].Title != "" || strings.Contains(pinned.Sessions[0].Title, "SECRETVALUE") {
		t.Errorf("pinned title %q, want empty", pinned.Sessions[0].Title)
	}
	list, one := sessionViews(t, e, id)
	for _, s := range []Session{list, one} {
		if s.Title != "use key [hidden]" || strings.Contains(s.Title, "SECRETVALUE") {
			t.Errorf("title %q, want the recorded text", s.Title)
		}
	}
}

func reportMissing(t *testing.T, e *env) {
	t.Helper()
	c := &queue.Capabilities{Machine: e.fr.Machine()}
	for _, f := range e.fr.List(queue.MaxFolders) {
		c.Folders = append(c.Folders, queue.FolderInfo{Ref: f.Ref, Name: f.Name, Missing: true})
	}
	if r, err := e.q.GetRunner(queue.DefaultTeam, e.reporter); err == nil {
		e.gen = max(e.gen, r.Generation)
	}
	e.gen++
	if _, err := e.q.RunnerBeat(e.reporter, queue.Beat{Generation: e.gen, Report: c, Probed: true}); err != nil {
		t.Fatal(err)
	}
}
