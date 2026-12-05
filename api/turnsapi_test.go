package api

import (
	"encoding/json"
	"net/http"
	"strings"

	"testing"
	"time"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/run"
	"github.com/staysup/agentbus/store"
)

const turnsTok = "abq_TURNS-TOKEN-MUST-NEVER-APPEAR-0123"

func appendAll(t *testing.T, st *store.Store, evs ...event.Event) {
	t.Helper()
	for _, e := range evs {
		if _, _, err := st.Append(e); err != nil {
			t.Fatal(err)
		}
	}
}

// turnsEnv is an API with a whole stack and a turns token, whose engine's
// Wire answers wire.
func turnsEnv(t *testing.T, wire run.Wire) *env {
	t.Helper()
	return stackEnv(t, stack{wire: wire, turnsToken: true})
}

func asTok(t *testing.T, e *env, tok, method, path, body string) (int, string) {
	t.Helper()
	var r *http.Request
	if body != "" {
		r = e.req(t, method, path, strings.NewReader(body))
	} else {
		r = e.req(t, method, path, nil)
	}
	r.Header.Set("Authorization", "Bearer "+tok)
	resp, out := do(t, r)
	if strings.Contains(out, tok) {
		t.Fatalf("%s %s: the token is in the reply", method, path)
	}
	return resp.StatusCode, out
}

// A turns token may open a session in an existing workspace (then run its
// turns), the same as an ask, but it may not create a workspace: choosing a
// folder and the Sandbox switch stays with the main token (his ruling,
// 2026-11-22).
func TestTurnsTokenCreatesSessionNotWorkspace(t *testing.T) {
	e := turnsEnv(t, nil)
	ref, machine := e.folderRef(t, t.TempDir())
	ws := e.makeWorkspace(t, ref, machine, true) // the main token chose the folder and sandbox

	code, out := asTok(t, e, turnsTok, "POST", "/api/v0/sessions", `{"workspace":"`+ws+`"}`)
	if code != http.StatusCreated {
		t.Fatalf("turns token create session in an existing workspace: %d %s", code, out)
	}
	var sc SessionCreated
	if json.Unmarshal([]byte(out), &sc) != nil || sc.Session == "" || sc.Workspace != ws {
		t.Fatalf("session: %s", out)
	}
	// Only an EXISTING workspace: an unknown one is 404, never created.
	if code, out := asTok(t, e, turnsTok, "POST", "/api/v0/sessions", `{"workspace":"ws_0000000000000000"}`); code != http.StatusNotFound {
		t.Fatalf("turns token session in an unknown workspace: %d %s, want 404", code, out)
	}
	// It cannot create a workspace: that route is the main token's.
	if code, out := asTok(t, e, turnsTok, "POST", "/api/v0/workspaces", `{"folder_ref":"`+ref+`","machine":"`+machine+`"}`); code != http.StatusForbidden {
		t.Fatalf("turns token create workspace: %d %s, want 403", code, out)
	}
}

// GET /api/v0/turns/{id} answers one turn with its end: exit code, stopped,
// unsettled, error and timings, and what its turn.started recorded: the
// idempotency key and the rules version (#121), each left out when the start
// did not record it. 404 for a turn id with no turn.started.
func TestGetTurn(t *testing.T) {
	e := turnsEnv(t, nil)
	now := time.Now().UTC().Truncate(time.Millisecond)
	code := 0
	appendAll(t, e.store,
		event.Event{ID: "e1", Kind: event.RunStarted, Time: now, Session: "s1", Turn: "t_a", Hold: "h1", Harness: "claude", Folder: "/x"},
		event.Event{ID: "e2", Kind: event.TurnStarted, Time: now, Session: "s1", Turn: "t_a", Text: "hi", Harness: "claude", Folder: "/x", IdempotencyKey: "job-1", RulesVersion: "v-at-start"},
		event.Event{ID: "e3", Kind: event.RunEnded, Time: now.Add(time.Second), Session: "s1", Turn: "t_a", Hold: "h1", ExitCode: &code, Unsettled: true},
		event.Event{ID: "e4", Kind: event.RunStarted, Time: now, Session: "s2", Turn: "t_b", Hold: "h2", Harness: "claude", Folder: "/x"},
		event.Event{ID: "e5", Kind: event.TurnStarted, Time: now, Session: "s2", Turn: "t_b", Text: "go", Harness: "claude", Folder: "/x"},
		event.Event{ID: "e6", Kind: event.RunStarted, Time: now, Session: "s3", Turn: "t_c", Hold: "h3", Harness: "codex", Folder: "/x"},
		event.Event{ID: "e7", Kind: event.TurnStarted, Time: now, Session: "s3", Turn: "t_c", Text: "no", Harness: "codex", Folder: "/x"},
		event.Event{ID: "e8", Kind: event.RunEnded, Time: now, Session: "s3", Turn: "t_c", Hold: "h3", Error: "the agent could not be started"},
	)
	get := func(path string) (int, OneTurn) {
		t.Helper()
		resp, out := do(t, e.req(t, "GET", path, nil))
		var one OneTurn
		if resp.StatusCode == 200 {
			if err := json.Unmarshal([]byte(out), &one); err != nil {
				t.Fatal(err)
			}
		}
		return resp.StatusCode, one
	}
	status, one := get("/api/v0/turns/t_a")
	if status != 200 || one.Store != e.store.ID() || one.Seq != e.store.Last() {
		t.Fatalf("t_a: %d %+v", status, one)
	}
	tr := one.Turn
	if tr.ID != "t_a" || tr.Session != "s1" || tr.State != store.TurnFinished || tr.ExitCode == nil || *tr.ExitCode != 0 ||
		!tr.Unsettled || tr.Stopped || tr.Ended == nil || !tr.Ended.Equal(now.Add(time.Second)) || tr.IdempotencyKey != "job-1" ||
		tr.RulesVersion != "v-at-start" {
		t.Errorf("t_a: %+v", tr)
	}
	// A turn.started with no rules version: the field is left out, not empty.
	if resp, out := do(t, e.req(t, "GET", "/api/v0/turns/t_b", nil)); resp.StatusCode != 200 || strings.Contains(out, `"rules_version"`) {
		t.Errorf("t_b: %d %s, want no rules_version", resp.StatusCode, out)
	}
	if _, one = get("/api/v0/turns/t_b"); one.Turn.State != store.TurnRunning || one.Turn.Ended != nil || one.Turn.Unsettled {
		t.Errorf("t_b: %+v", one.Turn)
	}
	if _, one = get("/api/v0/turns/t_c"); one.Turn.State != store.TurnFailed || one.Turn.Error != "the agent could not be started" {
		t.Errorf("t_c: %+v", one.Turn)
	}
	if status, _ = get("/api/v0/turns/t_a?session=s2"); status != 404 {
		t.Errorf("t_a in another session: %d, want 404", status)
	}
	if status, _ = get("/api/v0/turns/t_none"); status != 404 {
		t.Errorf("an unknown turn: %d, want 404", status)
	}
	if status, _ = get("/api/v0/turns/t_a?session=a%20b"); status != 400 {
		t.Errorf("a bad session: %d, want 400", status)
	}
}

// The turns token starts, stops, reviews and reads turns, and their events,
// and gets 403 everywhere else.
// A wrong token still gets 401.
func TestTurnsTokenScope(t *testing.T) {
	e := turnsEnv(t, func(agent, baseURL string, _ run.Access) (run.Launch, error) { return run.Launch{}, run.ErrNotFound })
	appendAll(t, e.store,
		event.Event{ID: "e1", Kind: event.TurnStarted, Time: time.Now().UTC(), Session: "s1", Turn: "t_a", Text: "hi"})
	for _, c := range []struct {
		method, path, body string
		want               int
	}{
		{"GET", "/api/v0/turns", "", 200},
		{"GET", "/api/v0/turns?session=s1", "", 200},
		{"GET", "/api/v0/turns/t_a", "", 200},
		{"GET", "/api/v0/sessions/s1/events?turn=t_a", "", 200},
		{"GET", "/api/v0/sessions/s1/events", "", 200},
		{"POST", "/api/v0/turns/t_a/stop", "", 409},
		// Reached the handler: the agent is not found, so 400 and nothing stored.
		{"POST", "/api/v0/turns", `{"agent":"claude","folder":"` + t.TempDir() + `","prompt":"x"}`, 400},
		{"GET", "/api/v0/sessions", "", 403},
		{"GET", "/api/v0/sessions/s1/search?q=hi", "", 403},
		{"GET", "/api/v0/events", "", 403},
		{"POST", "/api/v0/events", `{"kind":"x.p.n","session":"s1"}`, 403},
		{"GET", "/api/v0/agents", "", 403},
		{"GET", "/api/v0/version", "", 403},
		{"GET", "/api/v0/turns/t_a/calls/x1", "", 403},
		{"POST", "/api/v0/workspaces/ws_a/apply", "", 403},
		{"PATCH", "/api/v0/sessions/s1", `{"closed":true}`, 403},
	} {
		got, out := asTok(t, e, turnsTok, c.method, c.path, c.body)
		if got != c.want {
			t.Errorf("%s %s: %d %s, want %d", c.method, c.path, got, out, c.want)
		}
		if c.want == 403 && !strings.Contains(out, turnsRefused) {
			t.Errorf("%s %s: %s, want the turns token's refusal", c.method, c.path, out)
		}
	}
	if got, _ := asTok(t, e, turnsTok+"x", "GET", "/api/v0/turns", ""); got != 401 {
		t.Errorf("a wrong turns token: %d, want 401", got)
	}
}

// Without TurnsToken there is no second token; the same token as the main one
// is refused at New.
func TestTurnsTokenOff(t *testing.T) {
	e := newEnv(t)
	if got, _ := asTok(t, e, turnsTok, "GET", "/api/v0/turns", ""); got != 401 {
		t.Errorf("no turns token configured: %d, want 401", got)
	}
	if _, err := New(Config{Store: e.store, Token: token, TurnsToken: token, Port: e.port}); err == nil {
		t.Error("a turns token equal to the main token was accepted")
	}
}

// endedTurn polls GET /api/v0/turns/{id} until the turn has ended, and
// returns it. POST /api/v0/turns answers at once, so a turn the runner refuses
// shows its refusal here.
func endedTurn(t *testing.T, e *env, turn string) Turn {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		var one OneTurn
		resp, b := do(t, e.req(t, "GET", "/api/v0/turns/"+turn, nil))
		if resp.StatusCode == 200 && json.Unmarshal([]byte(b), &one) == nil && one.Turn.Ended != nil {
			return one.Turn
		}
		if time.Now().After(deadline) {
			t.Fatalf("turn %s has not ended: %d %s", turn, resp.StatusCode, b)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// A turn the engine refuses is answered queued at once (POST never waits),
// then reads failed with the engine's words: the job failed with reason setup.
// A request the API refuses is never queued.
func TestTurnRefusalsComeFromTheJob(t *testing.T) {
	e := turnsEnv(t, func(agent, baseURL string, _ run.Access) (run.Launch, error) { return run.Launch{}, run.ErrNotFound })
	// A valid turn the engine refuses: the runner's setup fails with ErrNotFound,
	// and the turn reads failed with the engine's own words.
	for i := range 2 {
		s := e.newSession(t, t.TempDir(), true)
		resp, out := do(t, e.req(t, "POST", "/api/v0/turns", strings.NewReader(`{"session":"`+s+`","agent":"claude","prompt":"x"}`)))
		var st Started
		if resp.StatusCode != 202 || json.Unmarshal([]byte(out), &st) != nil || st.State != "queued" || st.Turn == "" {
			t.Fatalf("turn %d: %d %s, want 202 queued at once", i, resp.StatusCode, out)
		}
		if got := endedTurn(t, e, st.Turn); got.State != "failed" || !strings.Contains(got.Error, "is not on the service's PATH") {
			t.Fatalf("turn %d engine refusal: %+v", i, got)
		}
	}
	s1 := e.newSession(t, t.TempDir(), true)
	jobs, _ := e.q.List(queue.DefaultTeam, queue.Filter{Kind: queue.KindTurn}, 10)
	if len(jobs) != 2 || jobs[0].Reason != queue.ReasonSetup {
		t.Fatalf("jobs %+v", jobs)
	}
	// An unknown session is refused with 404 and no job.
	if resp, out := do(t, e.req(t, "POST", "/api/v0/turns", strings.NewReader(`{"session":"nosuch","agent":"claude","prompt":"x"}`))); resp.StatusCode != 404 || !strings.Contains(out, "no such session") {
		t.Fatalf("unknown session: %d %s", resp.StatusCode, out)
	}
	// A request the API refuses (a bad session shape, a missing agent, a missing
	// prompt, a null session) is refused with 4xx and never queued.
	for _, b := range []string{`{"session":"a b","agent":"claude","prompt":"x"}`,
		`{"session":"` + s1 + `","prompt":"x"}`, `{"session":"` + s1 + `","agent":"claude","prompt":""}`,
		`{"session":null,"agent":"claude","prompt":"x"}`} {
		if resp, out := do(t, e.req(t, "POST", "/api/v0/turns", strings.NewReader(b))); resp.StatusCode < 400 || resp.StatusCode > 404 {
			t.Errorf("%s: %d %s, want 4xx", b, resp.StatusCode, out)
		}
	}
	if jobs, _ := e.q.List(queue.DefaultTeam, queue.Filter{Kind: queue.KindTurn}, 10); len(jobs) != 2 {
		t.Errorf("%d turn jobs after requests refused before the queue, want 2", len(jobs))
	}
}

// A turn that failed before it started (#206) is a turn: GET /api/v0/turns/{id}
// answers it, so every route under it does too, with empty lists, never 404.
func TestAFailedTurnThatNeverStartedHasEmptyLists(t *testing.T) {
	e := turnsEnv(t, func(agent, baseURL string, _ run.Access) (run.Launch, error) { return run.Launch{}, run.ErrNotFound })
	s := e.newSession(t, t.TempDir(), true)
	resp, out := do(t, e.req(t, "POST", "/api/v0/turns", strings.NewReader(`{"session":"`+s+`","agent":"claude","prompt":"x"}`)))
	var st Started
	if resp.StatusCode != 202 || json.Unmarshal([]byte(out), &st) != nil || st.Turn == "" {
		t.Fatalf("start: %d %s", resp.StatusCode, out)
	}
	if got := endedTurn(t, e, st.Turn); got.State != "failed" || got.StartedSeq != 0 {
		t.Fatalf("want a turn that failed before it started: %+v", got)
	}
	base := "/api/v0/turns/" + st.Turn
	for _, tc := range []struct {
		path  string
		check func(map[string]any) string
	}{
		{"/diff", func(m map[string]any) string {
			mc, _ := m["model_calls"].(map[string]any)
			tools, _ := m["tools"].(map[string]any)
			if m["state"] != "failed" || m["files"] != nil || m["duration_ms"] != nil || mc["count"] != 0.0 || tools["count"] != 0.0 {
				return "want failed, null files and duration, no calls"
			}
			return ""
		}},
		{"/changes", emptyPage("changes")},
		{"/calls", emptyPage("calls")},
		{"/tools", emptyPage("calls")},
		{"/record", func(m map[string]any) string {
			files, _ := m["files"].([]any)
			cmds, _ := m["commands"].([]any)
			if m["state"] != "failed" || files == nil || len(files) != 0 || cmds == nil || len(cmds) != 0 {
				return "want failed, no files, no commands"
			}
			return ""
		}},
		{"/context", func(m map[string]any) string {
			if m["turn"] != st.Turn || m["calls"] != 0.0 || m["made_of"] != nil {
				return "want the turn with no calls"
			}
			return ""
		}},
	} {
		for _, q := range []string{"", "?session=" + s} {
			resp, out := do(t, e.req(t, "GET", base+tc.path+q, nil))
			var m map[string]any
			if resp.StatusCode != 200 || json.Unmarshal([]byte(out), &m) != nil {
				t.Errorf("%s%s: %d %s, want 200", tc.path, q, resp.StatusCode, out)
				continue
			}
			if why := tc.check(m); why != "" {
				t.Errorf("%s%s: %s: %s", tc.path, q, why, out)
			}
		}
		// Another session's turn of the same id is still no such turn.
		if resp, out := do(t, e.req(t, "GET", base+tc.path+"?session=s_other", nil)); resp.StatusCode != 404 {
			t.Errorf("%s in another session: %d %s, want 404", tc.path, resp.StatusCode, out)
		}
	}
}

// emptyPage checks a turn list page with no entries under key.
func emptyPage(key string) func(map[string]any) string {
	return func(m map[string]any) string {
		list, ok := m[key].([]any)
		if !ok || len(list) != 0 || m["count"] != 0.0 || m["next_before"] != nil {
			return "want an empty page"
		}
		return ""
	}
}
