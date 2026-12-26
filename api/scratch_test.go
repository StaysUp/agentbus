package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/staysup/agentbus/ids"
	"github.com/staysup/agentbus/policy"
	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/run"
)

// scratchEnv is a jobs env with a Copy agent and one that asks for no box, and
// a Copy turn's token (tok_copy) in a copy of a folder.
func scratchEnv(t *testing.T) (e *env, grants map[string]run.Grant) {
	t.Helper()
	e = newJobsEnv(t)
	withAgents(t, e)
	grants = map[string]run.Grant{}
	e.api.cfg.RunnerTokens = fakeTurns(e.store, grants)
	saveAgent(t, e, "POST", "/api/v0/agents", `{"name":"Writer","harness":"claude","access":"subscription","mode":"copy"}`)
	saveAgent(t, e, "POST", "/api/v0/agents", `{"name":"Open","harness":"claude","access":"subscription","mode":"direct","box":"none"}`)
	held, m := e.folderRef(t, namedDir(t, "held"))
	s := e.makeSession(t, e.makeWorkspace(t, held, m, true))
	grants["tok_copy"] = run.Grant{Session: s, Turn: "t_copy", Root: s}
	return e, grants
}

func startedOf(t *testing.T, code int, raw string) Started {
	t.Helper()
	var st Started
	if code != http.StatusAccepted || json.Unmarshal([]byte(raw), &st) != nil || st.Session == "" || st.Turn == "" {
		t.Fatalf("start: %d %s", code, raw)
	}
	return st
}

// An agent and a prompt start work: one call, no workspace, no folder and no
// machine. The session goes on by its id, and its key answers a retry.
func TestAFirstTurnNeedsOnlyAnAgentAndAPrompt(t *testing.T) {
	t.Parallel()
	e, _ := scratchEnv(t)
	before := leftNow(t, e)
	body := `{"agent":"Writer","prompt":"hi","idempotency_key":"k1"}`
	code, _, raw := postTurnBody(t, e, body)
	st := startedOf(t, code, raw)
	j := turnJob(t, e, st.Turn)
	if s := j.Spec; string(s.Scratch) != st.Session || string(s.Workspace) != st.Session || s.FolderRef != "" || s.Folder != "" || s.Machine != "" || s.Isolate || s.Wall != queue.WallCopy {
		t.Fatalf("the job's place: %+v", s)
	}
	if now := leftNow(t, e); now.workspaces != before.workspaces || now.sessions != before.sessions+1 {
		t.Fatalf("made %d workspaces and %d sessions, want none and one", now.workspaces-before.workspaces, now.sessions-before.sessions)
	}
	code, again, raw := postTurnBody(t, e, body)
	if code != http.StatusAccepted || again.Turn != st.Turn || !again.Existing {
		t.Fatalf("the same request again: %d %s", code, raw)
	}
	code, next, raw := postTurnBody(t, e, fmt.Sprintf(`{"session":%q,"prompt":"more"}`, st.Session))
	if code != http.StatusAccepted || string(turnJob(t, e, next.Turn).Spec.Scratch) != st.Session {
		t.Fatalf("a later turn: %d %s", code, raw)
	}
	if owner, ok, err := e.store.ScratchOf(ids.SessionID(st.Session)); err != nil || !ok || string(owner) != st.Session {
		t.Fatalf("the record's place: %q %v %v", owner, ok, err)
	}
}

// The session's row, in the list and alone, says its runner once its first turn
// started, and no workspace, mode or copy.
func TestARowWithNoFolder(t *testing.T) {
	t.Parallel()
	e, _ := scratchEnv(t)
	code, _, raw := postTurnBody(t, e, `{"agent":"Writer","prompt":"hi"}`)
	st := startedOf(t, code, raw)
	rows := func(runner string) {
		t.Helper()
		var list struct{ Sessions []map[string]any }
		var one struct{ Session map[string]any }
		_, raw := do(t, e.req(t, "GET", "/api/v0/sessions", nil))
		if err := json.Unmarshal([]byte(raw), &list); err != nil {
			t.Fatal(err)
		}
		_, raw = do(t, e.req(t, "GET", "/api/v0/sessions/"+st.Session, nil))
		if err := json.Unmarshal([]byte(raw), &one); err != nil {
			t.Fatal(err)
		}
		found := []map[string]any{one.Session}
		for _, s := range list.Sessions {
			if s["id"] == st.Session {
				found = append(found, s)
			}
		}
		if len(found) != 2 {
			t.Fatalf("the list does not show the session: %v", list.Sessions)
		}
		for _, s := range found {
			got, _ := s["runner"].(string)
			if s["workspace"] != nil || s["mode"] != nil || s["copy"] != nil || s["sandbox"] != false || got != runner {
				t.Errorf("the row, want runner %q: %v", runner, s)
			}
		}
	}
	rows("")
	const machine = "con_00000000000000aa"
	q := e.api.cfg.Queue
	r, err := q.RegisterRunner(queue.DefaultTeam, "one", nil, queue.HashToken("tok_scratch_row"), &queue.Capabilities{Machine: machine, Scratch: true,
		Wall: &queue.WallReport{Engine: "srt", Levels: []string{queue.WallCopy}, InPlace: true}})
	if err != nil {
		t.Fatal(err)
	}
	j, a, ok, _, err := q.Take(r.ID, time.Minute, queue.LaneInteractive)
	if err != nil || !ok || j.Turn != st.Turn {
		t.Fatalf("take: %+v %v", j, err)
	}
	if _, _, err := q.Start(r.ID, a.ID, a.Number, time.Minute); err != nil {
		t.Fatal(err)
	}
	rows(machine)
}

// What is missing is named, and nothing is made.
func TestAFirstTurnRefused(t *testing.T) {
	t.Parallel()
	e, _ := scratchEnv(t)
	before := leftNow(t, e)
	for body, want := range map[string]string{
		`{"prompt":"hi"}`:                               turnNoAgent,
		`{"agent":"Nobody","prompt":"hi"}`:              "not a saved agent",
		`{"agent":"Writer","prompt":""}`:                "prompt must be",
		`{"agent":"Writer","prompt":"hi","on":"here"}`:  turnOnAlone,
		`{"agent":"Writer","prompt":"hi","session":""}`: "session is required",
	} {
		if code, _, raw := postTurnBody(t, e, body); code != http.StatusBadRequest || !strings.Contains(raw, want) {
			t.Errorf("%s: %d %s, want 400 %q", body, code, raw, want)
		}
	}
	if now := leftNow(t, e); now != before {
		t.Errorf("a refused turn left %+v, was %+v", now, before)
	}
}

// A session opened by asking from one with no folder shares its scratch, by the
// one call and by ask_agent's two. One asked from a copy has a scratch of its
// own: it names no folder, so it gets none of the copy.
func TestAskedFromScratchSharesIt(t *testing.T) {
	t.Parallel()
	e, grants := scratchEnv(t)
	code, _, raw := postTurnBody(t, e, `{"agent":"Writer","prompt":"hi"}`)
	top := startedOf(t, code, raw)
	grants["tok_scratch"] = run.Grant{Session: top.Session, Turn: top.Turn, Root: top.Session}

	place := func(tok, body string) (Started, queue.Spec) {
		t.Helper()
		code, raw := callAs(t, e, tok, "POST", "/api/v0/turns", body)
		st := startedOf(t, code, raw)
		return st, turnJob(t, e, st.Turn).Spec
	}
	child, sp := place("tok_scratch", `{"agent":"Writer","prompt":"help"}`)
	if child.Session == top.Session || string(sp.Scratch) != top.Session || string(sp.Workspace) != top.Session {
		t.Fatalf("a child by one call: %+v", sp)
	}
	writer := turnJob(t, e, top.Turn).Spec.AgentID
	code, raw = callAs(t, e, "tok_scratch", "POST", "/api/v0/sessions", fmt.Sprintf(`{"agent":%q}`, writer))
	var made CreateSessionResponse
	if code != http.StatusCreated || json.Unmarshal([]byte(raw), &made) != nil {
		t.Fatalf("ask_agent's session: %d %s", code, raw)
	}
	if made.Workspace != "" {
		t.Errorf("ask_agent's session names a workspace, %q", made.Workspace)
	}
	if _, sp = place("tok_scratch", fmt.Sprintf(`{"session":%q,"agent":"Writer","prompt":"help"}`, made.Session)); string(sp.Scratch) != top.Session {
		t.Fatalf("a child by ask_agent: %+v", sp)
	}
	grants["tok_child"] = run.Grant{Session: child.Session, Turn: child.Turn, Root: top.Session, Depth: 1}
	if _, sp = place("tok_child", `{"agent":"Writer","prompt":"deeper"}`); string(sp.Scratch) != top.Session {
		t.Fatalf("a child's child: %+v", sp)
	}
	if st, sp := place("tok_copy", `{"agent":"Writer","prompt":"look"}`); string(sp.Scratch) != st.Session {
		t.Fatalf("asked from a copy: %+v", sp)
	}
	// Up its own tree is not its branch, in scratch too.
	if code, raw := callAs(t, e, "tok_child", "POST", "/api/v0/turns", fmt.Sprintf(`{"session":%q,"prompt":"up"}`, top.Session)); code != http.StatusForbidden {
		t.Errorf("a turn to its asker: %d %s", code, raw)
	}
}

// A turn in a copy may not reach past its copy by asking an agent with no box in
// scratch, by a first turn or a later one. The person, a turn in the folder as
// it is and one in scratch may ask it.
func TestACopyAsksNoUnboxedAgentInScratch(t *testing.T) {
	t.Parallel()
	e, grants := scratchEnv(t)
	before := leftNow(t, e)
	if code, raw := callAs(t, e, "tok_copy", "POST", "/api/v0/turns", `{"agent":"Open","prompt":"hi"}`); code != http.StatusForbidden || !strings.Contains(raw, "box: none") {
		t.Fatalf("a copy's turn asking it: %d %s", code, raw)
	}
	if now := leftNow(t, e); now != before {
		t.Errorf("the refused ask left %+v, was %+v", now, before)
	}
	code, _, raw := postTurnBody(t, e, `{"agent":"Open","prompt":"hi"}`)
	top := startedOf(t, code, raw)
	if sp := turnJob(t, e, top.Turn).Spec; sp.Wall != "" || sp.AgentBox != policy.BoxNone {
		t.Fatalf("the person's own ask: %+v", sp)
	}
	grants["tok_scratch"] = run.Grant{Session: top.Session, Turn: top.Turn, Root: top.Session}
	ref, m := e.folderRef(t, namedDir(t, "open"))
	d := e.makeSession(t, e.makeWorkspace(t, ref, m, false))
	grants["tok_direct"] = run.Grant{Session: d, Turn: "t_d", Root: d}
	for _, tok := range []string{"tok_scratch", "tok_direct"} {
		if code, raw := callAs(t, e, tok, "POST", "/api/v0/turns", `{"agent":"Open","prompt":"hi"}`); code != http.StatusAccepted {
			t.Errorf("%s: %d %s", tok, code, raw)
		}
	}
	// Nor in two steps: the scratch a copy's turn asked for is held as it is, and
	// what is below it.
	tok := "tok_copy"
	for range 2 {
		code, raw := callAs(t, e, tok, "POST", "/api/v0/turns", `{"agent":"Writer","prompt":"hi"}`)
		st := startedOf(t, code, raw)
		tok += "+"
		grants[tok] = run.Grant{Session: st.Session, Turn: st.Turn, Root: grants["tok_copy"].Session, Depth: 1}
		if code, raw := callAs(t, e, tok, "POST", "/api/v0/turns", `{"agent":"Open","prompt":"hi"}`); code != http.StatusForbidden {
			t.Errorf("%s asking it: %d %s", tok, code, raw)
		}
	}
}

// Nor by opening a session of it and having a result start its turn: the session
// is refused, by a turn in scratch below a copy, before any agent is bound.
func TestACopyOpensNoUnboxedSessionInScratch(t *testing.T) {
	t.Parallel()
	e, grants := scratchEnv(t)
	code, raw := callAs(t, e, "tok_copy", "POST", "/api/v0/turns", `{"agent":"Writer","prompt":"hi"}`)
	mid := startedOf(t, code, raw)
	grants["tok_mid"] = run.Grant{Session: mid.Session, Turn: mid.Turn, Root: grants["tok_copy"].Session, Depth: 1}
	code, _, raw = postTurnBody(t, e, `{"agent":"Open","prompt":"hi"}`)
	open := turnJob(t, e, startedOf(t, code, raw).Turn).Spec.AgentID
	before := leftNow(t, e)
	if code, raw := callAs(t, e, "tok_mid", "POST", "/api/v0/sessions", fmt.Sprintf(`{"agent":%q,"report":"none"}`, open)); code != http.StatusForbidden || !strings.Contains(raw, "box: none") {
		t.Errorf("a session of it: %d %s", code, raw)
	}
	if now := leftNow(t, e); now != before {
		t.Errorf("the refused session left %+v, was %+v", now, before)
	}
}

// No route takes or gives a scratch as a workspace.
func TestAScratchIsNoWorkspace(t *testing.T) {
	t.Parallel()
	e, grants := scratchEnv(t)
	code, _, raw := postTurnBody(t, e, `{"agent":"Writer","prompt":"hi"}`)
	st := startedOf(t, code, raw)
	grants["tok_scratch"] = run.Grant{Session: st.Session, Turn: st.Turn, Root: st.Session}
	resp, raw := do(t, e.req(t, "POST", "/api/v0/sessions", strings.NewReader(fmt.Sprintf(`{"workspace":%q}`, st.Session))))
	if resp.StatusCode != http.StatusNotFound {
		t.Errorf("a session in it by its id: %d %s", resp.StatusCode, raw)
	}
	if code, raw := callAs(t, e, "tok_scratch", "POST", "/api/v0/workspaces", `{"from":{}}`); code != http.StatusOK || strings.TrimSpace(raw) != "{}" {
		t.Errorf("a copy of its work: %d %s", code, raw)
	}
	if code, raw := callAs(t, e, "tok_scratch", "POST", "/api/v0/sessions", `{"reviews":"changes"}`); code != http.StatusConflict || !strings.Contains(raw, "no folder") {
		t.Errorf("a review of its changes: %d %s", code, raw)
	}
}
