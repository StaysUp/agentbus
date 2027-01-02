package api

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/staysup/agentbus/harness"
	"github.com/staysup/agentbus/homefiles"
	"github.com/staysup/agentbus/jobs"
	"github.com/staysup/agentbus/packages/packagestest"
	"github.com/staysup/agentbus/queue"
)

// An agent made through the API with a home of its own replies with the
// login its turns use and its package's files; files in the person's home are
// refused. GET /api/v0/runners lists no login row for the home of an agent
// on the machine's login or a key: it needs none. A codex agent's home
// keeps its row.
func TestBuiltHomeThroughTheAPI(t *testing.T) {
	t.Parallel()
	e := newJobsEnv(t)
	create := func(body string) (int, SavedAgent) {
		t.Helper()
		resp, raw := do(t, e.req(t, "POST", "/api/v0/agents", strings.NewReader(packagestest.Agent(body))))
		var a SavedAgent
		_ = json.Unmarshal([]byte(raw), &a)
		return resp.StatusCode, a
	}
	code, claude := create(`{"name":"Builder","harness":"claude","access":"subscription","mode":"direct","home":"agent","files":{"CLAUDE.md":"rules"}}`)
	if code != http.StatusCreated || claude.Login != harness.AgentLoginMachine || !slices.Equal(claude.Files, []AgentFile{{Path: "CLAUDE.md", File: homefiles.FileOf([]byte("rules"))}}) {
		t.Fatalf("claude: %d %+v", code, claude)
	}
	_, onKey := create(`{"name":"Keyed","harness":"claude","access":"api","mode":"direct","home":"agent"}`)
	_, codex := create(`{"name":"Coder","harness":"codex","access":"subscription","mode":"direct","home":"agent"}`)
	_, mine := create(`{"name":"Mine","harness":"claude","access":"subscription","mode":"direct","home":"person"}`)
	if onKey.Login != harness.AgentLoginNone || codex.Login != harness.AgentLoginHome || mine.Login != "" {
		t.Fatalf("logins: key %q codex %q person %q", onKey.Login, codex.Login, mine.Login)
	}
	// Sent no home, the agent's home is its own, and it may have files.
	if code, a := create(`{"name":"Plain","harness":"claude","access":"subscription","mode":"direct","files":{"CLAUDE.md":"x"}}`); code != http.StatusCreated || a.Home != "agent" || a.Login != harness.AgentLoginMachine {
		t.Errorf("no home sent: %d home %q login %q, want agent and machine", code, a.Home, a.Login)
	}
	if code, _ := create(`{"name":"Bad","harness":"claude","access":"subscription","mode":"direct","home":"person","files":{"CLAUDE.md":"x"}}`); code != http.StatusBadRequest {
		t.Errorf("files in the person's home: %d", code)
	}

	const machine = "con_0123456789abcdef"
	register := e.req(t, "POST", "/api/v0/runner/register", strings.NewReader(`{"name":"vm","protocol":27,"capabilities":{"machine":"`+machine+`"}}`))
	register.Header.Set("Authorization", "Bearer "+enrollTok)
	resp, raw := do(t, register)
	var run jobs.Enrolled
	if resp.StatusCode != http.StatusCreated || json.Unmarshal([]byte(raw), &run) != nil {
		t.Fatalf("register: %d %s", resp.StatusCode, raw)
	}
	var logins []queue.HomeLogin
	for _, a := range []SavedAgent{claude, onKey, codex} {
		logins = append(logins, queue.HomeLogin{Agent: a.ID, Harness: a.Harness, Login: harness.LoginNo, Home: "/w/homes/agents/" + string(a.ID), Line: "x"})
	}
	body, _ := json.Marshal(jobs.RunnerBeat{Protocol: jobs.ProtocolVersion, Generation: 1, Probed: true, HomesProbed: true,
		Capabilities: &queue.Capabilities{OS: "linux", Machine: machine, Logins: logins}})
	hb := e.req(t, "POST", "/api/v0/runner/heartbeat", strings.NewReader(string(body)))
	hb.Header.Set("Authorization", "Bearer "+run.Token)
	if resp, raw := do(t, hb); resp.StatusCode != http.StatusOK {
		t.Fatalf("report: %d %s", resp.StatusCode, raw)
	}
	resp, raw = do(t, e.req(t, "GET", "/api/v0/runners", nil))
	var list struct {
		Runners []RunnerInfo `json:"runners"`
	}
	if resp.StatusCode != http.StatusOK || json.Unmarshal([]byte(raw), &list) != nil || len(list.Runners) != 1 {
		t.Fatalf("runners: %d %s", resp.StatusCode, raw)
	}
	got := list.Runners[0].Logins
	if len(got) != 1 || got[0].Agent != codex.ID {
		t.Errorf("logins %+v, want only the codex agent's home", got)
	}
	resp, raw = do(t, e.req(t, "GET", "/api/v0/runners/"+machine, nil))
	var one RunnerInfo
	if resp.StatusCode != http.StatusOK || json.Unmarshal([]byte(raw), &one) != nil || len(one.Logins) != 1 || one.Logins[0].Agent != codex.ID {
		t.Errorf("one machine: %d, logins %+v", resp.StatusCode, one.Logins)
	}
	// The machine as a change of its turns at once answers it: the same.
	resp, raw = do(t, e.req(t, "PUT", "/api/v0/runners/"+machine+"/turns-at-once", strings.NewReader(`{"turns_at_once":3}`)))
	one = RunnerInfo{}
	if resp.StatusCode != http.StatusOK || json.Unmarshal([]byte(raw), &one) != nil || len(one.Logins) != 1 || one.Logins[0].Agent != codex.ID {
		t.Errorf("turns at once: %d, logins %+v", resp.StatusCode, one.Logins)
	}
}
