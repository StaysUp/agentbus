package api

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/staysup/agentbus/event"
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
