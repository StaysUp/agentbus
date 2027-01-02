package api

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/staysup/agentbus/agents"
	"github.com/staysup/agentbus/harness"
	"github.com/staysup/agentbus/homefiles"
	"github.com/staysup/agentbus/jobs"
	"github.com/staysup/agentbus/packages/packagestest"
	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/run"
)

// putHome is the edit of agent a to home, by bearer who, as PUT
// /api/v0/agents/{id} takes it, and its answer.
func putHome(t *testing.T, e *env, who string, a SavedAgent, home string) (int, SavedAgent, string) {
	t.Helper()
	body, _ := json.Marshal(map[string]any{"name": a.Name, "harness": a.Harness, "access": a.Access, "home": home})
	code, raw := with(t, e, who, "PUT", "/api/v0/agents/"+string(a.ID), string(body))
	var out SavedAgent
	_ = json.Unmarshal([]byte(raw), &out)
	return code, out, raw
}

// reportOn registers a runner called name on machine, and has it report its CLIs
// and its agents' homes' logins.
func reportOn(t *testing.T, e *env, name, machine string, clis []harness.Report, logins []queue.HomeLogin) {
	t.Helper()
	caps := &queue.Capabilities{OS: "linux", Machine: machine, CLIs: clis, Logins: logins}
	r, err := e.q.RegisterRunner(queue.DefaultTeam, name, nil, queue.HashToken(queue.NewID("tok_")), caps)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.q.RunnerBeat(r.ID, queue.Beat{Generation: 1, Report: caps, Probed: true, HomesProbed: true}); err != nil {
		t.Fatal(err)
	}
}

// An edit moves an agent's home either way, at the version it names. Its id, key
// and files stay; login is set as a create sets it. The reply names, for each
// machine that has the tool, the login a turn would lack there now, in that
// turn's own words: on the way to home person the machine's own login of the
// tool; on the way back the home's, which is signed in on one machine from
// before and never on the other. A machine without the tool is not named, nor
// any to a key that may not list the machines.
func TestAHomeMoveSaysWhatLoginIsMissing(t *testing.T) {
	t.Parallel()
	e := newJobsEnv(t)
	resp, raw := do(t, e.req(t, "POST", "/api/v0/agents", strings.NewReader(packagestest.Agent(`{"name":"Coder","harness":"codex","access":"subscription","mode":"direct","files":{"AGENTS.md":"rules"}}`))))
	var a SavedAgent
	if resp.StatusCode != http.StatusCreated || json.Unmarshal([]byte(raw), &a) != nil || a.Login != harness.AgentLoginHome {
		t.Fatalf("create: %d %s", resp.StatusCode, raw)
	}
	codex, _ := harness.Get("codex")
	reportOn(t, e, "vm", "con_0123456789abcdef", []harness.Report{{Name: "codex", Installed: true, Login: harness.LoginYes}},
		[]queue.HomeLogin{{Agent: a.ID, Harness: "codex", Login: harness.LoginYes, Own: true, Home: "/w/homes/agents/" + string(a.ID), Line: "x"}})
	reportOn(t, e, "far", "con_fedcba9876543210", []harness.Report{{Name: "codex", Installed: true, Login: harness.LoginNo}}, nil)
	reportOn(t, e, "bare", "con_00000000000000aa", []harness.Report{{Name: "codex", Installed: false}}, nil)

	if code, _, raw := putHome(t, e, token, a, "shared"); code != http.StatusBadRequest {
		t.Errorf("a home that names none: %d %s", code, raw)
	}
	stale := e.req(t, "PUT", "/api/v0/agents/"+string(a.ID), strings.NewReader(`{"name":"Coder","harness":"codex","access":"subscription","home":"person"}`))
	stale.Header.Set("If-Match", `"999"`)
	if resp, raw := do(t, stale); resp.StatusCode != http.StatusPreconditionFailed {
		t.Errorf("a move at a version the agent is not at: %d %s", resp.StatusCode, raw)
	}
	code, p, raw := putHome(t, e, token, a, "person")
	if code != http.StatusOK || p.ID != a.ID || p.KeyID != a.KeyID || p.Home != "person" || p.Login != "" || !slices.Equal(p.Files, a.Files) {
		t.Fatalf("to person: %d %s", code, raw)
	}
	if want := []string{jobs.NotLoggedIn(codex.Info(), "far")}; !slices.Equal(p.Warnings, want) {
		t.Errorf("to person, warnings %q, want %q", p.Warnings, want)
	}
	// On home person a file is kept, not written.
	if resp, raw := do(t, e.req(t, "PUT", "/api/v0/agents/"+string(a.ID)+"/files/AGENTS.md", strings.NewReader("new"))); resp.StatusCode != http.StatusBadRequest {
		t.Errorf("a file written on home person: %d %s", resp.StatusCode, raw)
	}
	code, back, raw := putHome(t, e, token, p, "agent")
	if code != http.StatusOK || back.Home != "agent" || back.Login != harness.AgentLoginHome || !slices.Equal(back.Files, []AgentFile{{Path: "AGENTS.md", File: homefiles.FileOf([]byte("rules"))}}) {
		t.Fatalf("back to agent: %d %s", code, raw)
	}
	if want := []string{run.NotSignedInHome(codex.Info(), "far")}; !slices.Equal(back.Warnings, want) {
		t.Errorf("back, warnings %q, want %q", back.Warnings, want)
	}
	// An edit that moves nothing says nothing of logins.
	if code, same, raw := putHome(t, e, token, back, ""); code != http.StatusOK || len(same.Warnings) != 0 {
		t.Errorf("an edit that keeps the home: %d %s", code, raw)
	}
	blind := keyWith(t, e, token, "blind", `"policy":{"forbid":[{"action":"listRunners"}]}`).Key
	if code, p, raw := putHome(t, e, blind, back, "person"); code == http.StatusOK && len(p.Warnings) != 0 {
		t.Errorf("a key that may not list the machines is told of them: %s", raw)
	}
}

// A login that a turn found ended is one a turn would lack, in the home the agent
// moves to, though at a turn's start it is the runner that refuses it (#989).
func TestAHomeMoveNamesALoginThatEnded(t *testing.T) {
	t.Parallel()
	e := newJobsEnv(t)
	withAgents(t, e)
	a := saveWorker(t, e, `{"name":"Worn","harness":"codex","access":"subscription","mode":"direct"}`)
	codex, _ := harness.Get("codex")
	reportOn(t, e, "vm", "con_0123456789abcdef", []harness.Report{{Name: "codex", Installed: true, Login: harness.LoginNo, Ended: true}},
		[]queue.HomeLogin{{Agent: a.ID, Harness: "codex", Login: harness.LoginNo, Own: true, Ended: true, Home: "/w/homes/agents/" + string(a.ID), Line: "x"}})
	for _, c := range []struct{ home, want string }{
		{"person", jobs.NotLoggedIn(codex.Info(), "vm")},
		{"agent", run.SignedOutHome(codex.Info(), "vm")},
	} {
		code, moved, raw := putHome(t, e, token, a, c.home)
		if code != http.StatusOK || !slices.Equal(moved.Warnings, []string{c.want}) {
			t.Errorf("to %s: %d, warnings %q, want %q\n%s", c.home, code, moved.Warnings, c.want, raw)
		}
		a = moved
	}
}

// A move to home person is decided as a create of an agent of its name is: a
// caller whose policy may not make one may not move one there, and is refused
// as a create is, with nothing changed. A move to home agent, which gives the
// agent less, is an edit as any other. The agent's own key may move it, when
// its lines let it make such an agent.
func TestAMoveToThePersonsHomeIsDecidedAsACreate(t *testing.T) {
	t.Parallel()
	e := newJobsEnv(t)
	withAgents(t, e)
	jobTurnTokens(e)
	free := saveWorker(t, e, `{"name":"Free","harness":"claude","access":"subscription","mode":"direct","policy":{}}`)
	bound := saveWorker(t, e, `{"name":"Bound","harness":"claude","access":"subscription","mode":"direct","policy":{"forbid":[{"action":"createAgent"}]}}`)
	ref, m := e.folderRef(t, namedDir(t, "held"))
	tokenOf := func(a SavedAgent) string {
		tok := "tok_" + startTurnOf(t, e, e.makeSession(t, e.makeWorkspace(t, ref, m, false)), a.ID)
		takenBy(t, e, folderRunner(t, e), strings.TrimPrefix(tok, "tok_"))
		return tok
	}
	freeTok, boundTok := tokenOf(free), tokenOf(bound)

	// Its own key, whose lines are its maker's, moves it both ways.
	if code, p, raw := putHome(t, e, freeTok, free, "person"); code != http.StatusOK || p.Home != "person" {
		t.Errorf("the agent's own key, to person: %d %s", code, raw)
	} else if code, p, raw := putHome(t, e, freeTok, p, "agent"); code != http.StatusOK || p.Home != "agent" {
		t.Errorf("the agent's own key, back: %d %s", code, raw)
	}
	// One whose lines may not make an agent may not make one, nor move itself.
	if code, raw := callAs(t, e, boundTok, "POST", "/api/v0/agents", `{"name":"Other","harness":"claude","access":"subscription","mode":"direct","home":"person"}`); code != http.StatusForbidden {
		t.Fatalf("a create by a key that may not: %d %s", code, raw)
	}
	code, _, raw := putHome(t, e, boundTok, bound, "person")
	if code != http.StatusForbidden || !strings.Contains(raw, `"action":"createAgent","on":"Agent::Bound"`) {
		t.Errorf("a move to person by a key that may not make one: %d %s", code, raw)
	}
	if got, _ := e.api.cfg.Agents.Get(bound.ID); got.Home != "agent" || string(got.Tag()) != bound.Version {
		t.Errorf("the refused move changed the agent: %+v", got)
	}
	// Its other edits are edits as before.
	if code, raw := callAs(t, e, boundTok, "PUT", "/api/v0/agents/"+string(bound.ID), `{"name":"Bound","harness":"claude","access":"subscription","description":"mine"}`); code != http.StatusOK {
		t.Errorf("another edit by the same key: %d %s", code, raw)
	}
	// The person moves it, and it may move itself back.
	code, p, raw := putHome(t, e, token, bound, "person")
	if code != http.StatusOK {
		t.Fatalf("the person's move: %d %s", code, raw)
	}
	if code, _, raw := putHome(t, e, boundTok, p, "agent"); code != http.StatusOK {
		t.Errorf("a move to agent by a key that may not make one: %d %s", code, raw)
	}
}

// Two edits at once: one names home person for an agent it read there, so nobody is
// asked, and another moves the agent to its own home before the first is written.
// The agent stays in its own home.
func TestAnEditMovesNoAgentBackUnasked(t *testing.T) {
	t.Parallel()
	e := newJobsEnv(t)
	withAgents(t, e)
	a := saveWorker(t, e, `{"name":"Two","harness":"claude","access":"subscription","mode":"direct","home":"person"}`)
	read, err := e.api.cfg.Agents.Get(a.ID)
	if err != nil {
		t.Fatal(err)
	}
	said := "new"
	f := AgentRequest{Name: "Two", Harness: "claude", Access: "subscription", Description: &said, Home: "person"}
	if movesToPerson(read, &f) {
		t.Error("an agent in the person's home is moved there")
	}
	if code, _, raw := putHome(t, e, token, a, "agent"); code != http.StatusOK {
		t.Fatalf("the edit between: %d %s", code, raw)
	}
	got, err := e.api.cfg.Agents.Update(a.ID, agents.Fields(f))
	if err != nil || got.Home != "agent" || got.Login == "" || got.Description != "new" {
		t.Errorf("after both: %+v %v", got, err)
	}
	f.Home = "person"
	if !movesToPerson(got, &f) || f.Home != "person" {
		t.Error("a move to the person's home is not asked for")
	}
}
