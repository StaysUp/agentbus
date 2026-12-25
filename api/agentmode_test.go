package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/staysup/agentbus/ids"
	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/settings"
)

// 0.6.15 step 0: the mode is the agent's, and a session's turns are held to
// it. A Copy agent's turn in a workspace that works in the folder as it is,
// or a Sandbox agent's in a Copy one, is refused with 409 before the agent
// becomes the session's, so the session can still take another agent. A
// Direct agent works where it is pointed, in that workspace's mode. The
// agent's mode is on its job, where every later rule reads it.
func TestSessionTurnsAreHeldToTheAgentsMode(t *testing.T) {
	t.Parallel()
	e := newJobsEnv(t)
	withAgents(t, e)
	worker := saveAgent(t, e, "POST", "/api/v0/agents", `{"name":"Worker","harness":"claude","access":"subscription","mode":"copy"}`)
	lead := saveAgent(t, e, "POST", "/api/v0/agents", `{"name":"Lead","harness":"claude","access":"subscription","mode":"direct","box":"none"}`)
	careful := saveAgent(t, e, "POST", "/api/v0/agents", `{"name":"Careful","harness":"claude","access":"subscription","mode":"sandbox"}`)
	if worker.Mode != settings.ModeCopy || lead.Mode != settings.ModeDirect || careful.Mode != settings.ModeSandbox {
		t.Fatalf("modes %q %q %q, want copy, direct, sandbox", worker.Mode, lead.Mode, careful.Mode)
	}
	post := func(session string, agent ids.AgentID) (int, string) {
		t.Helper()
		resp, raw := do(t, e.req(t, "POST", "/api/v0/turns", strings.NewReader(fmt.Sprintf(`{"session":%q,"agent":%q,"prompt":"hi"}`, session, agent))))
		return resp.StatusCode, raw
	}

	direct := e.newSession(t, t.TempDir(), false)
	code, raw := post(direct, worker.ID)
	// The 409 names the agent, its mode and the workspace's, and how to
	// change the agent's mode.
	for _, want := range []string{`the agent \"` + string(worker.ID) + `\" has mode copy`, "workspace has mode direct",
		"PUT /api/v0/agents/" + string(worker.ID), "and mode direct"} {
		if !strings.Contains(raw, want) {
			t.Errorf("the 409 says %s, want it to say %s", raw, want)
		}
	}
	if code != http.StatusConflict {
		t.Fatalf("a Copy agent's turn in a folder used as it is: %d %s, want 409", code, raw)
	}
	if bound, found, err := e.store.SessionAgent(ids.SessionID(direct)); err != nil || found {
		t.Fatalf("the refused agent became the session's: %q %v", bound, err)
	}
	if code, raw := post(direct, lead.ID); code != http.StatusAccepted {
		t.Fatalf("a Direct agent's turn after the refusal: %d %s, want 202", code, raw)
	}

	copied := e.newSession(t, t.TempDir(), true)
	if code, raw := post(copied, careful.ID); code != http.StatusConflict || !strings.Contains(raw, `\"`+string(careful.ID)+`\" has mode sandbox, and this session's workspace has mode copy`) {
		t.Fatalf("a Sandbox agent's turn in a Copy workspace: %d %s, want 409", code, raw)
	}
	code, raw = post(copied, lead.ID)
	if code != http.StatusAccepted {
		t.Fatalf("a Direct agent's turn in a copy: %d %s, want 202", code, raw)
	}
	var st Started
	if err := json.Unmarshal([]byte(raw), &st); err != nil {
		t.Fatal(err)
	}
	j, err := e.q.JobByTurn(queue.DefaultTeam, st.Turn)
	if err != nil {
		t.Fatal(err)
	}
	if j.Spec.AgentMode != settings.ModeDirect || queue.TurnMode(j.Kind, j.Spec) != queue.ModeCopy {
		t.Fatalf("the job: agent mode %q, turn mode %q, want direct, in a copy", j.Spec.AgentMode, queue.TurnMode(j.Kind, j.Spec))
	}
}

// Two createSession calls with one idempotency key get different session ids
// but name one asked workspace, so it is stored once and the session the key
// keeps opens in it (CodeRabbit, 2026-12-09). Without a key, each session
// gets its own.
func TestAskedWorkspaceIDFollowsTheKey(t *testing.T) {
	t.Parallel()
	a, b := askedWorkspaceID("1111111111111111", "k1", "h"), askedWorkspaceID("2222222222222222", "k1", "h")
	if a != b || !sessionID.MatchString(a) || !strings.HasPrefix(a, "ws_") {
		t.Fatalf("one key: %q and %q, want one ws_ id", a, b)
	}
	if c := askedWorkspaceID("2222222222222222", "k2", "h"); c == a {
		t.Fatal("two keys named one workspace")
	}
	if x, y := askedWorkspaceID("1111111111111111", "", "h"), askedWorkspaceID("2222222222222222", "", "h"); x == y {
		t.Fatal("two sessions with no key named one workspace")
	}
}

// POST /api/v0/agents needs a mode: a body with none, or with a word that
// names no mode, gets 400 with the error the cockpit matches, and no agent
// is saved. PUT that leaves mode out keeps the agent's mode (his call,
// 2026-12-10: the mode is the room an agent gets, so its maker says it).
func TestCreateAgentNeedsAMode(t *testing.T) {
	t.Parallel()
	e := newJobsEnv(t)
	withAgents(t, e)
	before := len(e.api.cfg.Agents.List())
	want := `{"error":"mode must be direct, copy or sandbox"}`
	for _, body := range []string{
		`{"name":"Plain","harness":"claude","access":"subscription"}`,
		`{"name":"Plain","harness":"claude","access":"subscription","mode":""}`,
		`{"name":"Plain","harness":"claude","access":"subscription","mode":"admin"}`,
	} {
		resp, raw := do(t, e.req(t, "POST", "/api/v0/agents", strings.NewReader(body)))
		if resp.StatusCode != http.StatusBadRequest || strings.TrimSpace(raw) != want {
			t.Fatalf("POST %s: %d %s, want 400 %s", body, resp.StatusCode, raw, want)
		}
	}
	if after := e.api.cfg.Agents.List(); len(after) != before {
		t.Fatalf("a refused agent was saved: %+v", after)
	}
	lead := saveAgent(t, e, "POST", "/api/v0/agents", `{"name":"Lead","harness":"claude","access":"subscription","mode":"direct","box":"none"}`)
	kept := saveAgent(t, e, "PUT", "/api/v0/agents/"+string(lead.ID), `{"name":"Lead two","harness":"claude","access":"subscription"}`)
	if kept.Mode != settings.ModeDirect || kept.Name != "Lead two" {
		t.Fatalf("PUT with no mode: %+v, want direct kept", kept)
	}
}
