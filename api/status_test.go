package api

import (
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/ids"
	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/run"
	"github.com/staysup/agentbus/settings"
	"github.com/staysup/agentbus/store"
)

// statusEnv is seedReach's record on control's API (one with a queue), with
// a turn running in a Copy session (s_asker, copy) and one in a Direct
// session (s_d, direct). Their jobs are in the queue, which names their
// turns; copy's runner (r) has taken and started it. With started, each
// turn's turn.started is in the record too; without, it is still on its
// runner, waiting for the next push.
type statusFixture struct {
	*env
	q            *queue.Queue
	r            queue.Runner
	att          queue.Attempt
	copy, direct string
	grants       map[string]run.Grant
}

func statusEnvWith(t *testing.T, started bool) *statusFixture {
	t.Helper()
	db, err := settings.OpenDB(filepath.Join(t.TempDir(), settings.DBFile), nil)
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(filepath.Join(t.TempDir(), "events.db"))
	if err != nil {
		t.Fatal(err)
	}
	q, err := queue.Open(filepath.Join(t.TempDir(), "jobs.db"), nil)
	if err != nil {
		t.Fatal(err)
	}
	f := &statusFixture{q: q, grants: map[string]run.Grant{}}
	srv := httptest.NewUnstartedServer(nil)
	_, port, _ := net.SplitHostPort(srv.Listener.Addr().String())
	a, err := New(Config{Store: st, Token: token, Port: port, BaseURL: "http://127.0.0.1:" + port, Settings: db, Queue: q,
		RunnerTokens: func(tok string) (run.Grant, bool) { g, ok := f.grants[tok]; return g, ok }})
	if err != nil {
		t.Fatal(err)
	}
	srv.Config.Handler = a
	srv.Start()
	t.Cleanup(func() { srv.Close(); st.Close(); db.Close(); q.Close() })
	f.env = &env{srv: srv, api: a, store: st, port: port}
	seedReach(t, st)

	r, err := q.RegisterRunner(queue.DefaultTeam, "r", []string{"agent:claude"}, queue.HashToken(queue.NewID("tok_")),
		&queue.Capabilities{Wall: &queue.WallReport{Engine: "srt", Levels: []string{queue.WallCopy}}})
	if err != nil {
		t.Fatal(err)
	}
	n := 1
	if f.r, err = q.SetTurnsAtOnce(queue.DefaultTeam, r.ID, &n); err != nil {
		t.Fatal(err)
	}
	cp := f.turnJob(t, "s_asker")
	_, f.att, _ = f.takeStart(t)
	direct := f.turnJob(t, "s_d") // queued: the runner is busy
	f.copy, f.direct = cp.Turn, direct.Turn
	f.grants["abr_copy"] = run.Grant{Session: "s_asker", Turn: f.copy, Root: "s_asker"}
	f.grants["abr_direct"] = run.Grant{Session: "s_d", Turn: f.direct, Root: "s_d"}
	if started {
		f.turnStarted(t, "s_asker", f.copy)
		f.turnStarted(t, "s_d", f.direct)
	}
	return f
}

func statusEnv(t *testing.T) *statusFixture { return statusEnvWith(t, true) }

// turnJob makes a turn job of session in the queue.
func (f *statusFixture) turnJob(t *testing.T, session string) queue.Job {
	t.Helper()
	j, _, err := f.q.Create(queue.DefaultTeam, queue.KindTurn, "", queue.Spec{Harness: "claude", Session: ids.SessionID(session),
		Repo: "/r", Base: "main", Prompt: "hi"}, queue.Links{})
	if err != nil {
		t.Fatal(err)
	}
	return j
}

// takeStart has the runner take and start its next job.
func (f *statusFixture) takeStart(t *testing.T) (queue.Job, queue.Attempt, bool) {
	t.Helper()
	j, a, ok, _, err := f.q.Take(f.r.ID, time.Minute, queue.LaneInteractive)
	if err != nil || !ok {
		t.Fatalf("take: %v %v", ok, err)
	}
	if _, _, err := f.q.Start(f.r.ID, a.ID, 1, time.Minute); err != nil {
		t.Fatal(err)
	}
	return j, a, ok
}

func (f *statusFixture) turnStarted(t *testing.T, session, turn string) {
	t.Helper()
	if _, _, err := f.store.Append(event.Event{ID: "ts_" + turn, Kind: event.TurnStarted, Time: time.Now().UTC(),
		Session: session, Turn: turn}); err != nil {
		t.Fatal(err)
	}
}

// statusCall is POST /api/v0/sessions/{session}/status as tok, with If-Match
// when match is not "".
func statusCall(t *testing.T, e *env, tok, session, status, match string) (*http.Response, StatusSet, string) {
	t.Helper()
	r, _ := http.NewRequest("POST", e.srv.URL+"/api/v0/sessions/"+session+"/status", strings.NewReader(`{"status":"`+status+`"}`))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Authorization", "Bearer "+tok)
	if match != "" {
		r.Header.Set("If-Match", match)
	}
	resp, out := do(t, r)
	var got StatusSet
	if resp.StatusCode == http.StatusOK {
		if err := json.Unmarshal([]byte(out), &got); err != nil {
			t.Fatalf("%s: %v", out, err)
		}
	}
	return resp, got, out
}

// setStatus sets a status as tok: a turn token sends no If-Match, as call_api
// sends none; the main token sends *.
func setStatus(t *testing.T, e *env, tok, session, status string) (int, StatusSet, string) {
	t.Helper()
	match := ""
	if tok == token {
		match = "*"
	}
	resp, got, out := statusCall(t, e, tok, session, status, match)
	return resp.StatusCode, got, out
}

// An agent's turn sets its own session's status, once per status and turn.
func TestStatusAgentSetsOwn(t *testing.T) {
	f := statusEnv(t)
	e := f.env
	code, got, out := setStatus(t, e, "abr_copy", "s_asker", "answered")
	if code != http.StatusOK || !got.Changed || got.Seq == 0 || got.Status != event.StatusAnswered || got.Turn != f.copy || got.ID != "s_asker" {
		t.Fatalf("answer: %d %s", code, out)
	}
	code, again, out := setStatus(t, e, "abr_copy", "s_asker", "answered")
	if code != http.StatusOK || again.Changed || again.Seq != got.Seq {
		t.Fatalf("repeat: %d %s, want changed false at seq %d", code, out, got.Seq)
	}
	if s := sessionRow(t, e, "s_asker").Status; s != event.StatusAnswered {
		t.Fatalf("listed status %q", s)
	}
	// The record says the agent set it: the latest status recorded.
	recs, err := e.store.After(0, store.Filter{Session: "s_asker", Only: true, Kinds: []string{string(event.SessionStatusChanged)}}, 100)
	if err != nil || len(recs) == 0 {
		t.Fatalf("record: %v %d", err, len(recs))
	}
	var ev event.Event
	if err := json.Unmarshal(recs[len(recs)-1].Data, &ev); err != nil {
		t.Fatal(err)
	}
	if ev.By == nil || ev.By.Kind != event.ByAgent || ev.By.Session != "s_asker" || ev.By.Turn != f.copy {
		t.Fatalf("by %+v", ev.By)
	}
	// A later turn of the session queued does not make the old turn's word
	// stale: the old turn is still the one that runs.
	f.turnJob(t, "s_asker")
	if code, _, out := setStatus(t, e, "abr_copy", "s_asker", "input-required"); code != http.StatusOK {
		t.Fatalf("with a later turn queued: %d %s, want 200", code, out)
	}
	// Once the queue says a later turn of the session started, the old
	// turn's word is stale, though the record has no turn.started of it yet.
	if _, err := f.q.End(f.r.ID, f.att.ID, 1, queue.Finish{Status: queue.Finished, Session: "s_asker",
		Workspace: &queue.Workspace{Kind: queue.WorkspaceWorktree, Folder: "/w/s_asker", Repo: "/r", Base: "main"}}); err != nil {
		t.Fatal(err)
	}
	// The runner may take s_d's queued turn first; it ends, then s_asker's.
	for {
		next, att, _ := f.takeStart(t)
		if next.Session == "s_asker" {
			break
		}
		if _, err := f.q.End(f.r.ID, att.ID, 1, queue.Finish{Status: queue.Finished}); err != nil {
			t.Fatal(err)
		}
	}
	if code, _, out := setStatus(t, e, "abr_copy", "s_asker", "failed"); code != http.StatusConflict {
		t.Fatalf("stale: %d %s, want 409", code, out)
	}
	// A turn token whose turn has no job in the queue is refused too.
	f.grants["abr_nojob"] = run.Grant{Session: "s_asker", Turn: "t_nojob", Root: "s_asker"}
	if code, _, out := setStatus(t, e, "abr_nojob", "s_asker", "answered"); code != http.StatusConflict {
		t.Fatalf("no job: %d %s, want 409", code, out)
	}
}

// Review t_1eefeda96af22a71, item 3: an agent's status reaches control before
// its turn's turn.started does (the runner pushes its record in batches). It
// is judged by the queue's job of its turn, so it is stored, tied to that
// turn, and the turn.started that arrives later leaves it.
func TestStatusAgentBeforeItsTurnStartedReachesTheRecord(t *testing.T) {
	f := statusEnvWith(t, false)
	// The record's latest turn of the session is an older one.
	f.turnStarted(t, "s_asker", "t_older")
	code, got, out := setStatus(t, f.env, "abr_copy", "s_asker", "answered")
	if code != http.StatusOK || !got.Changed || got.Turn != f.copy {
		t.Fatalf("status before turn.started: %d %s, want 200 tied to %s", code, out, f.copy)
	}
	f.turnStarted(t, "s_asker", f.copy)
	st, turn, _, err := f.store.SessionStatus("s_asker")
	if err != nil || st != event.StatusAnswered || turn != f.copy {
		t.Fatalf("after turn.started: %q %q %v, want answered tied to %s", st, turn, err, f.copy)
	}
}

// Review t_1eefeda96af22a71, item 5 (DESIGN_PRINCIPLES #23): the status read
// carries an ETag; a write names it in If-Match. The main token's write
// without it is 428, and one based on a status that has changed is 412 and
// stores nothing. A turn token may leave it out, and is held to it when it
// sends it.
func TestStatusWriteNamesTheVersionItRead(t *testing.T) {
	f := statusEnv(t)
	e := f.env
	get := func() (string, StatusNow) {
		t.Helper()
		resp, out := do(t, e.req(t, "GET", "/api/v0/sessions/s_asker/status", nil))
		var now StatusNow
		if resp.StatusCode != http.StatusOK || json.Unmarshal([]byte(out), &now) != nil {
			t.Fatalf("GET status: %d %s", resp.StatusCode, out)
		}
		if tag := resp.Header.Get("ETag"); tag != `"`+strconv.FormatInt(now.Seq, 10)+`"` || now.Seq == 0 {
			t.Fatalf("ETag %q for seq %d", tag, now.Seq)
		}
		return resp.Header.Get("ETag"), now
	}
	tag, now := get()
	if now.Status != event.StatusWorking || now.Turn != f.copy {
		t.Fatalf("status now %+v", now)
	}
	for _, match := range []string{"", `"x"`, "12", `"-1"`, `"01"`} {
		if resp, _, out := statusCall(t, e, token, "s_asker", "answered", match); resp.StatusCode != http.StatusPreconditionRequired {
			t.Fatalf("If-Match %q: %d %s, want 428", match, resp.StatusCode, out)
		}
	}
	resp, set, out := statusCall(t, e, token, "s_asker", "answered", tag)
	if resp.StatusCode != http.StatusOK || !set.Changed || resp.Header.Get("ETag") != `"`+strconv.FormatInt(set.Seq, 10)+`"` {
		t.Fatalf("write with the ETag: %d %s (ETag %q)", resp.StatusCode, out, resp.Header.Get("ETag"))
	}
	// The same ETag again is stale now: 412, nothing stored.
	before := f.store.Last()
	if resp, _, out := statusCall(t, e, token, "s_asker", "rejected", tag); resp.StatusCode != http.StatusPreconditionFailed {
		t.Fatalf("stale If-Match: %d %s, want 412", resp.StatusCode, out)
	}
	if f.store.Last() != before {
		t.Fatal("a refused write stored an event")
	}
	if tag2, now := get(); now.Status != event.StatusAnswered || tag2 == tag {
		t.Fatalf("after: %+v %s", now, tag2)
	}
	// A turn token held to the If-Match it sends.
	if resp, _, out := statusCall(t, e, "abr_copy", "s_asker", "failed", tag); resp.StatusCode != http.StatusPreconditionFailed {
		t.Fatalf("turn token, stale If-Match: %d %s, want 412", resp.StatusCode, out)
	}
	tag2, _ := get()
	if resp, _, out := statusCall(t, e, "abr_copy", "s_asker", "failed", tag2); resp.StatusCode != http.StatusOK {
		t.Fatalf("turn token, current If-Match: %d %s", resp.StatusCode, out)
	}
	// An unknown session.
	if resp, _ := do(t, e.req(t, "GET", "/api/v0/sessions/s_nowhere/status", nil)); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("GET an unknown session: %d", resp.StatusCode)
	}
}

// Review t_1eefeda96af22a71, item 7: a runner's API has no queue, and its
// store writes no status: only control's does.
func TestStatusNotOnARunnersStore(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "events.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	a, err := New(Config{Store: st, Token: token, Port: "1", BaseURL: "http://127.0.0.1:1", AnyHost: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.Append(event.Event{ID: "sc_s1", Kind: event.SessionCreated, Session: "s1", Workspace: "ws_1", Time: time.Now().UTC()}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.Append(event.Event{ID: "ts_t1", Kind: event.TurnStarted, Session: "s1", Turn: "t1", Time: time.Now().UTC()}); err != nil {
		t.Fatal(err)
	}
	if status, _, seq, err := st.SessionStatus("s1"); err != nil || seq != 0 || status != "" {
		t.Fatalf("a runner's store wrote status %q at %d (%v)", status, seq, err)
	}
	// Nor does a caller of the runner's own API (Codex review
	// t_2bd9562200c6a6bd, P2): the route records nothing there.
	srv := httptest.NewServer(a)
	t.Cleanup(srv.Close)
	r, _ := http.NewRequest("POST", srv.URL+"/api/v0/sessions/s1/status", strings.NewReader(`{"status":"answered"}`))
	r.Header.Set("Authorization", "Bearer "+token)
	r.Header.Set("If-Match", "*")
	r.Header.Set("Content-Type", "application/json")
	if resp, out := do(t, r); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("a runner's API set a status: %d %s, want 404", resp.StatusCode, out)
	}
	if status, _, seq, err := st.SessionStatus("s1"); err != nil || seq != 0 || status != "" {
		t.Fatalf("a runner's API wrote status %q at %d (%v)", status, seq, err)
	}
}

// An agent sets only its own session's status, even where its authority
// reaches further: a Direct turn reaches its whole machine.
func TestStatusAgentOnlyOwnSession(t *testing.T) {
	e := statusEnv(t).env
	for _, c := range []struct{ tok, session string }{
		{"abr_direct", "s_e"},     // in a Direct turn's reach
		{"abr_direct", "s_asker"}, // in its reach too
		{"abr_copy", "s_mine"},    // a session it opened
		{"abr_copy", "s_other"},   // outside its reach
	} {
		code, _, out := setStatus(t, e, c.tok, c.session, "answered")
		if code != http.StatusForbidden || !strings.Contains(out, "a turn token") {
			t.Errorf("%s on %s: %d %s, want 403", c.tok, c.session, code, out)
		}
	}
	if code, _, out := setStatus(t, e, "abr_direct", "s_d", "input-required"); code != http.StatusOK {
		t.Fatalf("direct own: %d %s", code, out)
	}
}

// waiting-for-approval and stopped are AgentBus's own; a status must be one
// of the seven.
func TestStatusRefusesFrameworkAndUnknown(t *testing.T) {
	e := statusEnv(t).env
	for _, tok := range []string{"abr_copy", token} {
		for _, st := range []string{"waiting-for-approval", "stopped", "done", ""} {
			if code, _, out := setStatus(t, e, tok, "s_asker", st); code != http.StatusBadRequest {
				t.Errorf("%s %q: %d %s, want 400", tok, st, code, out)
			}
		}
	}
	r, _ := http.NewRequest("POST", e.srv.URL+"/api/v0/sessions/s_asker/status", strings.NewReader(`{"status":"answered","x":1}`))
	r.Header.Set("Authorization", "Bearer "+token)
	r.Header.Set("If-Match", "*")
	if resp, out := do(t, r); resp.StatusCode != http.StatusBadRequest {
		code := resp.StatusCode
		t.Fatalf("unknown field: %d %s", code, out)
	}
}

// The main token sets any session's status; the session must be in the
// record.
func TestStatusMainToken(t *testing.T) {
	e := statusEnv(t).env
	// s_e has no turn: tied to none.
	code, got, out := setStatus(t, e, token, "s_e", "rejected")
	if code != http.StatusOK || !got.Changed || got.Turn != "" {
		t.Fatalf("main: %d %s", code, out)
	}
	if code, _, out := setStatus(t, e, token, "s_asker", "working"); code != http.StatusOK {
		t.Fatalf("main on an agent's session: %d %s", code, out)
	}
	if code, _, out := setStatus(t, e, token, "s_nowhere", "answered"); code != http.StatusNotFound {
		t.Fatalf("unknown session: %d %s, want 404", code, out)
	}
}

// Control's queue sets the automatic statuses and records them: a session
// with no request has none, and a turn a runner took reads working, in the
// queue at once and in the record once drained.
func TestStatusAutomaticOnControl(t *testing.T) {
	f := statusEnv(t)
	e := f.env
	if s := sessionRow(t, e, "s_e").Status; s != "" {
		t.Fatalf("a session with no request has status %q, want none", s)
	}
	if now, err := f.q.SessionStatus(queue.DefaultTeam, "s_asker"); err != nil || now.Status != "working" || now.Turn != f.copy {
		t.Fatalf("the queue's status %+v, %v; want working of %s", now, err, f.copy)
	}
	if err := f.q.DrainStatuses(); err != nil {
		t.Fatal(err)
	}
	st, turn, _, err := e.store.SessionStatus("s_asker")
	if err != nil || st != event.StatusWorking || turn != f.copy {
		t.Fatalf("status %q turn %q err %v", st, turn, err)
	}
}
