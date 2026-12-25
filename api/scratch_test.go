package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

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
	for _, path := range []string{"/api/v0/sessions", "/api/v0/sessions/" + st.Session, "/api/v0/turns/" + st.Turn, "/api/v0/turns?session=" + st.Session} {
		resp, raw := do(t, e.req(t, "GET", path, nil))
		if resp.StatusCode != 200 {
			t.Errorf("GET %s: %d %s", path, resp.StatusCode, raw)
		}
		t.Logf("%s: %s", path, raw)
	}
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
