package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/staysup/agentbus/jobs"
	"github.com/staysup/agentbus/queue"
)

// Every answer says of a machine that joined and never ran that it is not
// running, and what to run there, in the same words: the machine's row, an agent
// that needs a tool, a turn of it that waits, and a folder typed for it. A key
// that may not list machines is told no name.
func TestAMachineThatNeverRanSaysSoEverywhere(t *testing.T) {
	t.Parallel()
	var skew atomic.Int64
	e := newJobsEnvAt(t, func() time.Time { return time.Now().Add(time.Duration(skew.Load())) })
	e.api.cfg.Now = func() time.Time { return time.Now().Add(time.Duration(skew.Load())) }
	withAgents(t, e)
	servePackage(t, e, "1", `{"runner":[{"name":"claude","version":">=2","how":"Update it."}]}`)
	b, _ := json.Marshal(jobs.JoinRequest{EnrollRequest: jobs.EnrollRequest{Name: "mac", Protocol: jobs.ProtocolVersion,
		Capabilities: &queue.Capabilities{OS: "darwin", Machine: newBox}}, JoinCode: joinCodeAs(t, e, token, ""), Server: "https://bus.example.invalid"})
	q := e.req(t, "POST", RunnerJoinPath, strings.NewReader(string(b)))
	q.Header.Del("Authorization")
	q.Header.Set("Content-Type", "application/json")
	resp, raw := do(t, q)
	var in jobs.Enrolled
	if code := resp.StatusCode; code != http.StatusCreated || json.Unmarshal([]byte(raw), &in) != nil {
		t.Fatalf("join: %d %s", code, raw)
	}
	const why = "mac has joined, but its runner is not running. Run on it: `agentbus runner -server https://bus.example.invalid`. If it joined with AGENTBUS_RUNNER_HOME set, set that first."
	const unnamed = "A machine has joined, but its runner is not running. Start agentbus runner on it."
	plain := keyWith(t, e, token, "plain", `"policy":{"forbid":[{"action":"listRunners"}]}`).Key

	r := machinesOf(t, e).Runners[0]
	if r.Online || !r.NeverConnected || r.NotRunning != why || !r.LastSeen.Equal(r.Enrolled) {
		t.Errorf("its row: online %v, never %v, %q, last seen %v, enrolled %v", r.Online, r.NeverConnected, r.NotRunning, r.LastSeen, r.Enrolled)
	}
	ag := saveAgent(t, e, "POST", "/api/v0/agents", `{"from":{"package":"test_role"}}`)
	if ag.Ready || ag.Why != why {
		t.Errorf("the agent: ready %v, %q", ag.Ready, ag.Why)
	}
	if _, raw := with(t, e, plain, "GET", "/api/v0/agents/"+string(ag.ID), ""); !strings.Contains(raw, unnamed) || strings.Contains(raw, "mac has") {
		t.Errorf("the agent, to a key that may not list machines: %s", raw)
	}
	l, _ := packagesAs(t, e, token)
	if n := needsIn(t, l, "test_role"); n.RunnerWhy != unnamed {
		t.Errorf("the package: %q", n.RunnerWhy)
	}
	typed := `{"mode":"direct","folder":"/tmp/x","machine":"` + newBox + `"}`
	if code, raw := with(t, e, token, "POST", "/api/v0/workspaces", typed); code != http.StatusServiceUnavailable || !strings.Contains(raw, "its runner is not running") {
		t.Errorf("a folder typed for it: %d %s", code, raw)
	}
	if code, raw := with(t, e, token, "POST", "/api/v0/workspaces", `{"mode":"direct","folder":"/tmp/x"}`); code != http.StatusServiceUnavailable || !strings.Contains(raw, "its runner is not running") {
		t.Errorf("a folder typed for no machine: %d %s", code, raw)
	}
	if code, raw := with(t, e, plain, "POST", "/api/v0/workspaces", typed); code != http.StatusServiceUnavailable || strings.Contains(raw, "mac has") {
		t.Errorf("a folder typed for it, to a key that may not list machines: %d %s", code, raw)
	}

	// A connected machine lacks the tool: that is said, and that another may have it.
	machineWith(t, e.q, "box", otherBox, "linux", "claude 1")
	if ag = saveAgent(t, e, "PUT", "/api/v0/agents/"+string(ag.ID), `{"name":"Role","harness":"claude","access":"subscription"}`); ag.Why != "no connected machine has claude >=2. "+why {
		t.Errorf("the agent, with a connected machine that lacks it: %q", ag.Why)
	}

	// It runs, and goes away: another sentence.
	if !beats(t, e, in.Token) {
		t.Fatal("its token is refused")
	}
	if r := machinesOf(t, e).Runners[0]; r.ID != newBox || !r.Online || r.NeverConnected || r.NotRunning != "" {
		t.Errorf("running: %+v", r)
	}
	skew.Store(int64(2 * time.Minute))
	for _, r := range machinesOf(t, e).Runners {
		if r.ID == newBox && (r.NeverConnected || !strings.HasPrefix(r.NotRunning, "mac was connected and went away")) {
			t.Errorf("gone: never %v, %q", r.NeverConnected, r.NotRunning)
		}
	}
}
