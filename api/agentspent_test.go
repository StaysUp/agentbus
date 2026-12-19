package api

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/policy"
	"github.com/staysup/agentbus/run"
)

// GET /api/v0/agents and /agents/{id} say what each agent spent, summed over
// every session it answered; an agent whose model has no price says its cost
// is unknown, never $0. A save answers the agent without spent.
func TestAgentsSaySpent(t *testing.T) {
	e := newEnv(t)
	withAgents(t, e)
	priced := saveAgent(t, e, "POST", "/api/v0/agents", `{"name":"Priced","harness":"claude","access":"subscription","mode":"copy"}`)
	unpriced := saveAgent(t, e, "POST", "/api/v0/agents", `{"name":"Unpriced","harness":"codex","access":"subscription","mode":"copy"}`)
	idle := saveAgent(t, e, "POST", "/api/v0/agents", `{"name":"Idle","harness":"claude","access":"subscription","mode":"copy"}`)
	if priced.Spent != nil {
		t.Errorf("a save answered spent %+v, want none", priced.Spent)
	}
	yes, no := true, false
	usd := func(c float64) *float64 { return &c }
	n := 0
	add := func(ev event.Event) {
		t.Helper()
		n++
		ev.ID = "evt_spent_api_" + string(rune('a'+n))
		ev.Time = time.Date(2026, 12, 10, 9, 0, n, 0, time.UTC)
		if _, _, err := e.store.Append(ev); err != nil {
			t.Fatal(err)
		}
	}
	for _, s := range []string{"s1", "s2"} {
		add(event.Event{Kind: event.TurnStarted, Session: s, Turn: "t_" + s, Harness: "claude", AgentID: priced.ID})
		add(event.Event{Kind: event.ModelResponded, Session: s, Turn: "t_" + s, Usage: &event.Usage{InputTokens: 1}, CostUSD: usd(0.25), CostComplete: &yes})
	}
	add(event.Event{Kind: event.TurnStarted, Session: "s3", Turn: "t_s3", Harness: "codex", AgentID: unpriced.ID})
	add(event.Event{Kind: event.ModelResponded, Session: "s3", Turn: "t_s3", Usage: &event.Usage{InputTokens: 1}, CostComplete: &no})

	resp, raw := do(t, e.req(t, "GET", "/api/v0/agents", nil))
	var list AgentList
	if resp.StatusCode != http.StatusOK || json.Unmarshal([]byte(raw), &list) != nil {
		t.Fatalf("GET /api/v0/agents: %d %s", resp.StatusCode, raw)
	}
	got := map[string]SavedAgent{}
	for _, a := range list.Agents {
		got[string(a.ID)] = a
	}
	for _, c := range []struct {
		id       string
		turns    int
		usd      string
		complete bool
	}{
		{string(priced.ID), 2, "0.5", true},
		{string(unpriced.ID), 1, "unknown", false},
		{string(idle.ID), 0, "0", true},
	} {
		sp := got[c.id].Spent
		if sp == nil {
			t.Errorf("agent %s has no spent in the list", c.id)
			continue
		}
		cost := "unknown"
		if sp.CostUSD != nil {
			cost = strconv.FormatFloat(*sp.CostUSD, 'f', -1, 64)
		}
		if sp.Turns != c.turns || cost != c.usd || sp.CostComplete != c.complete {
			t.Errorf("agent %s spent %d turns, $%s, complete %v; want %d, $%s, %v", c.id, sp.Turns, cost, sp.CostComplete, c.turns, c.usd, c.complete)
		}
	}
	// The unknown cost goes out as null, not 0.
	if !strings.Contains(raw, `"cost_usd":null`) {
		t.Errorf("the list sends no null cost for the unpriced agent: %s", raw)
	}

	resp, raw = do(t, e.req(t, "GET", "/api/v0/agents/"+string(priced.ID), nil))
	var one SavedAgent
	if resp.StatusCode != http.StatusOK || json.Unmarshal([]byte(raw), &one) != nil || one.Spent == nil || one.Spent.Turns != 2 || one.Spent.ModelCalls != 2 {
		t.Fatalf("GET /api/v0/agents/%s: %d %s, want spent of 2 turns and 2 calls", priced.ID, resp.StatusCode, raw)
	}
}

// spent sums every session, so a caller gets it only when its reach holds
// every workspace, as GET /api/v0/sessions leaves out what a reach does not
// hold: a Direct turn's token and the person's key get it, a Copy or Sandbox
// turn's token gets the saved agents without it.
func TestAgentsSpentIsTheWholeRecordsReaders(t *testing.T) {
	grants := map[string]run.Grant{
		"abr_direct":  {Session: "s_mine", Turn: "t_0000000000000001", Root: "s_mine", Policy: policy.Of(policy.Direct)},
		"abr_copy":    {Session: "s_mine", Turn: "t_0000000000000002", Root: "s_mine", Policy: policy.Of(policy.Copy)},
		"abr_sandbox": {Session: "s_mine", Turn: "t_0000000000000003", Root: "s_mine", Policy: policy.Of(policy.Sandbox)},
	}
	e, _ := rulesEnv(t, grants)
	withAgents(t, e)
	ag := saveAgent(t, e, "POST", "/api/v0/agents", `{"name":"Elsewhere","harness":"claude","access":"subscription","mode":"copy"}`)
	yes := true
	cost := 0.75
	for i, ev := range []event.Event{
		{Kind: event.TurnStarted, Session: "s_other", Turn: "t_other", Harness: "claude", AgentID: ag.ID},
		{Kind: event.ModelResponded, Session: "s_other", Turn: "t_other", Usage: &event.Usage{InputTokens: 1}, CostUSD: &cost, CostComplete: &yes},
	} {
		ev.ID = "evt_reach_" + string(rune('a'+i))
		ev.Time = time.Date(2026, 12, 11, 9, 0, i, 0, time.UTC)
		if _, _, err := e.store.Append(ev); err != nil {
			t.Fatal(err)
		}
	}
	for _, path := range []string{"/api/v0/agents", "/api/v0/agents/" + string(ag.ID)} {
		for _, c := range []struct {
			tok   string
			spent bool
		}{{token, true}, {"abr_direct", true}, {"abr_copy", false}, {"abr_sandbox", false}} {
			code, out := callAs(t, e, c.tok, "GET", path, "")
			if code != http.StatusOK || !strings.Contains(out, string(ag.ID)) {
				t.Fatalf("GET %s as %s: %d %s, want the agent", path, c.tok, code, out)
			}
			if got := strings.Contains(out, `"cost_usd":0.75`); got != c.spent {
				t.Errorf("GET %s as %s: spent of $0.75 %v, want %v: %s", path, c.tok, got, c.spent, out)
			}
			if !c.spent && strings.Contains(out, `"spent"`) {
				t.Errorf("GET %s as %s carries spent from a session outside its reach: %s", path, c.tok, out)
			}
		}
	}
}
