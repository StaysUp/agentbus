package store

import (
	"strconv"
	"testing"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/ids"
)

// What each saved agent spent sums its calls over every session it answered,
// read from the agent each event names (to), and says when the sum is not the
// whole cost: a call without a complete cost, a drop that names one of its
// sessions, or a turn stored before events named their agent.
func TestAgentSpent(t *testing.T) {
	s := newStore(t)
	yes, no := true, false
	cost := func(c float64) *float64 { return &c }
	n := 0
	add := func(e event.Event) {
		n++
		e.ID = "evt_spent" + string(rune('a'+n))
		e.Time = t0
		mustAppend(t, s, e)
	}
	// agt_1 answers two sessions, every call priced.
	add(event.Event{Kind: event.TurnStarted, Session: "a", Turn: "t1", Harness: "claude", AgentID: "agt_1"})
	add(event.Event{Kind: event.ModelResponded, Session: "a", Turn: "t1", Usage: &event.Usage{InputTokens: 1}, CostUSD: cost(0.1), CostComplete: &yes})
	add(event.Event{Kind: event.ModelResponded, Session: "a", Turn: "t1", Usage: &event.Usage{InputTokens: 1}, CostUSD: cost(0.2), CostComplete: &yes})
	add(event.Event{Kind: event.TurnStarted, Session: "b", Turn: "t2", Harness: "claude", AgentID: "agt_1"})
	add(event.Event{Kind: event.ModelResponded, Session: "b", Turn: "t2", Usage: &event.Usage{InputTokens: 1}, CostUSD: cost(0.05), CostComplete: &yes})
	// agt_2's model has no price: its cost is unknown, never $0.
	add(event.Event{Kind: event.TurnStarted, Session: "c", Turn: "t3", Harness: "codex", AgentID: "agt_2"})
	add(event.Event{Kind: event.ModelResponded, Session: "c", Turn: "t3", Usage: &event.Usage{InputTokens: 1}, CostComplete: &no})
	// agt_3's session lost events: what is left is a lower bound.
	add(event.Event{Kind: event.TurnStarted, Session: "d", Turn: "t4", Harness: "claude", AgentID: "agt_3"})
	add(event.Event{Kind: event.ModelResponded, Session: "d", Turn: "t4", Usage: &event.Usage{InputTokens: 1}, CostUSD: cost(1), CostComplete: &yes})
	add(event.Event{Kind: event.EventsDropped, Sessions: []string{"d"}})
	// agt_4 ran a turn before events named their agent (0.6.14): its calls
	// cannot be counted, so its sum says it is not the whole cost.
	add(event.Event{Kind: event.TurnStarted, Session: "e", Turn: "t5", Harness: "claude", AgentID: "agt_4"})
	add(event.Event{Kind: event.ModelResponded, Session: "e", Turn: "t5", Usage: &event.Usage{InputTokens: 1}, CostUSD: cost(2), CostComplete: &yes})
	// Only a test writes an event in place; the store never does.
	if _, err := s.w.Exec(`UPDATE events SET data = json_remove(data, '$.to') WHERE session = 'e'`); err != nil {
		t.Fatal(err)
	}
	add(event.Event{Kind: event.TurnStarted, Session: "e2", Turn: "t6", Harness: "claude", AgentID: "agt_4"})
	add(event.Event{Kind: event.ModelResponded, Session: "e2", Turn: "t6", Usage: &event.Usage{InputTokens: 1}, CostUSD: cost(0.5), CostComplete: &yes})

	snap, err := s.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		agent    ids.AgentID
		turns    int
		calls    int
		usd      string
		complete bool
	}{
		{"agt_1", 2, 3, "0.35", true},
		{"agt_2", 1, 1, "unknown", false},
		{"agt_3", 1, 1, "1", false},
		{"agt_4", 2, 1, "0.5", false},
		{"agt_none", 0, 0, "0", true},
	} {
		got := snap.Spent(c.agent)
		if got.Turns != c.turns || got.ModelCalls != c.calls || got.CostComplete != c.complete || !sameUSD(usdOf(got.CostUSD), c.usd) {
			t.Errorf("%s spent %d turns, %d calls, $%s, complete %v; want %d, %d, $%s, %v",
				c.agent, got.Turns, got.ModelCalls, usdOf(got.CostUSD), got.CostComplete, c.turns, c.calls, c.usd, c.complete)
		}
	}
}

// sameUSD compares two printed costs to the cent's millionth, since a sum of
// floats may differ in its last bits.
func sameUSD(a, b string) bool {
	if a == b {
		return true
	}
	if a == "unknown" || b == "unknown" {
		return false
	}
	x, err := strconv.ParseFloat(a, 64)
	if err != nil {
		return false
	}
	y, err := strconv.ParseFloat(b, 64)
	if err != nil {
		return false
	}
	d := x - y
	return d < 1e-9 && d > -1e-9
}
