package store

import (
	"strconv"
	"testing"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/ids"
)

// What each saved agent spent sums its calls over every session it started
// turns in, read from the agent each event names (to), or for a call stored
// before events named their agent, from its turn's start. It says when the
// sum is not the whole cost: a call without a complete cost, a drop that
// names one of its sessions, or an older call no start can be found for.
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
	// Sessions e, f and g are stored as before 0.6.14, when no event named
	// its agent: each call is tied to its agent through its turn's start.
	// agt_4's older $2 call counts with its newer $0.50 one below.
	add(event.Event{Kind: event.TurnStarted, Session: "e", Turn: "t5", Harness: "claude", AgentID: "agt_4"})
	add(event.Event{Kind: event.ModelResponded, Session: "e", Turn: "t5", Usage: &event.Usage{InputTokens: 1}, CostUSD: cost(2), CostComplete: &yes})
	// agt_5's call is tied, but its session has a call of no turn: no start
	// says whose it is, so agt_5's sum may miss it.
	add(event.Event{Kind: event.TurnStarted, Session: "f", Turn: "t7", Harness: "claude", AgentID: "agt_5"})
	add(event.Event{Kind: event.ModelResponded, Session: "f", Turn: "t7", Usage: &event.Usage{InputTokens: 1}, CostUSD: cost(1), CostComplete: &yes})
	add(event.Event{Kind: event.ModelResponded, Session: "f", Usage: &event.Usage{InputTokens: 1}, CostUSD: cost(4), CostComplete: &yes})
	// agt_6's turn made a call and a probe, tied by its run. A turn asked by
	// harness name in the same session names no agent: its $9 is no one's,
	// and leaves agt_6's sum whole.
	add(event.Event{Kind: event.TurnStarted, Session: "g", Turn: "t8", Harness: "claude", AgentID: "agt_6"})
	add(event.Event{Kind: event.ModelResponded, Session: "g", Turn: "t8", Usage: &event.Usage{InputTokens: 1}, CostUSD: cost(0.75), CostComplete: &yes})
	add(event.Event{Kind: event.ModelResponded, Session: "g", Probe: true, Run: "t8", Usage: &event.Usage{InputTokens: 1}, CostUSD: cost(0.25), CostComplete: &yes})
	add(event.Event{Kind: event.TurnStarted, Session: "g", Turn: "t9", Harness: "claude"})
	add(event.Event{Kind: event.ModelResponded, Session: "g", Turn: "t9", Usage: &event.Usage{InputTokens: 1}, CostUSD: cost(9), CostComplete: &yes})
	// Only a test writes an event in place; the store never does.
	if _, err := s.w.Exec(`UPDATE events SET data = json_remove(data, '$.to') WHERE session IN ('e', 'f', 'g')`); err != nil {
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
		{"agt_4", 2, 2, "2.5", true},
		{"agt_5", 1, 1, "1", false},
		{"agt_6", 1, 2, "1", true},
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

// An older call's turn may have started in an earlier range of the fold
// than the call: the call is still tied to it, so folds split anywhere sum
// what one fold from the start does.
func TestAgentSpentTiesOlderCallsAcrossRanges(t *testing.T) {
	s := newStore(t)
	yes := true
	cost := func(c float64) *float64 { return &c }
	mustAppend(t, s, event.Event{ID: "evt_r1", Time: t0, Kind: event.TurnStarted, Session: "e", Turn: "t1", Harness: "claude", AgentID: "agt_old"})
	split := s.Last()
	mustAppend(t, s, event.Event{ID: "evt_r2", Time: t0, Kind: event.ModelResponded, Session: "e", Turn: "t1", Usage: &event.Usage{InputTokens: 1}, CostUSD: cost(2), CostComplete: &yes})
	mustAppend(t, s, event.Event{ID: "evt_r3", Time: t0, Kind: event.ModelResponded, Session: "e", Turn: "t1", Usage: &event.Usage{InputTokens: 1}, CostUSD: cost(0.5), CostComplete: &yes})
	if _, err := s.w.Exec(`UPDATE events SET data = json_remove(data, '$.to')`); err != nil {
		t.Fatal(err)
	}
	hi := s.Last()
	whole, err := s.foldRange(0, hi)
	if err != nil {
		t.Fatal(err)
	}
	for _, at := range []int64{split, split + 1} {
		a, err := s.foldRange(0, at)
		if err != nil {
			t.Fatal(err)
		}
		b, err := s.foldRange(at, hi)
		if err != nil {
			t.Fatal(err)
		}
		sameSnapshot(t, at, newFold(0).merge(a).merge(b).snapshot(s.ID()), newFold(0).merge(whole).snapshot(s.ID()))
		sp := newFold(0).merge(a).merge(b).snapshot(s.ID()).Spent("agt_old")
		if sp.Turns != 1 || sp.ModelCalls != 2 || !sp.CostComplete || !sameUSD(usdOf(sp.CostUSD), "2.5") {
			t.Errorf("split at %d: agt_old spent %+v (cost %s), want 1 turn, 2 calls, a complete $2.50", at, sp, usdOf(sp.CostUSD))
		}
	}
}
