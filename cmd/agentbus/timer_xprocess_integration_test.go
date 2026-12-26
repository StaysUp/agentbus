//go:build integration

package main

import (
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/queue"
)

// xTimer is a timer as GET /api/v0/ons lists it.
type xTimer struct {
	ID      string
	Event   string
	Due     time.Time
	Skipped *struct{ Reason string }
}

func (x *xproc) timer(id string) xTimer {
	x.t.Helper()
	code, raw := x.get("/api/v0/ons")
	var l struct{ Ons []xTimer }
	if code != 200 || json.Unmarshal(raw, &l) != nil {
		x.t.Fatalf("GET /api/v0/ons: %d %s", code, raw)
	}
	for _, o := range l.Ons {
		if o.ID == id {
			return o
		}
	}
	x.t.Fatalf("no timer %s: %s", id, raw)
	return xTimer{}
}

// timerTurns are the turns timer id started, as GET /api/v0/turns lists them.
func (x *xproc) timerTurns(id string) (out []string) {
	x.t.Helper()
	code, raw := x.get("/api/v0/turns")
	var l struct {
		Turns []struct {
			ID     string
			Origin *event.Origin
		}
	}
	if code != 200 || json.Unmarshal(raw, &l) != nil {
		x.t.Fatalf("GET /api/v0/turns: %d %s", code, raw)
	}
	for _, turn := range l.Turns {
		if o := turn.Origin; o != nil && o.Kind == event.OriginOn && o.On == id {
			out = append(out, turn.ID)
		}
	}
	return out
}

// A timer, across control and a runner process of its own. It fires with no
// runner there and control is stopped before one takes the turn: the turn runs
// once, after. Control is stopped across the next due time: no turn starts, and
// the record says it was missed. The one after starts a turn again.
func TestXProcATimer(t *testing.T) {
	t.Parallel()
	clock := filepath.Join(t.TempDir(), "clock")
	x := startServerEnv(t, []string{"AGENTBUS_TEST_CLOCK_SKEW_FILE=" + clock}, "claude")
	boxAgent(t, x, "Writer", "")
	x.setAgentEnv("ABTEST_FAKE_STDOUT=done")
	code, raw := x.get("/api/v0/keys")
	var keys struct {
		Keys []struct {
			ID     string
			Agent  string
			MadeBy string `json:"made_by"`
		}
	}
	if code != 200 || json.Unmarshal(raw, &keys) != nil {
		t.Fatalf("keys: %d %s", code, raw)
	}
	root := ""
	for _, k := range keys.Keys {
		if k.MadeBy == "" && k.Agent == "" {
			root = k.ID
		}
	}
	code, raw = x.post("/api/v0/ons", map[string]any{"every": "2h", "key": root, "turn": map[string]any{"agent": "Writer", "prompt": "look"}})
	var made xTimer
	if code != 201 || json.Unmarshal(raw, &made) != nil || made.Event != queue.OnTimer {
		t.Fatalf("make a timer: %d %s", code, raw)
	}
	// to moves control's clock to at.
	to := func(at time.Time) { moveClockOn(t, clock, at.Sub(time.Now())) }

	to(made.Due)
	waitFor(t, "the due timer starts a turn", func() bool { return len(x.timerTurns(made.ID)) == 1 })
	x.whileStopped(func() {})
	x.addRunner("far")
	first := x.timerTurns(made.ID)
	if len(first) != 1 {
		t.Fatalf("after a restart the timer has started %v", first)
	}
	if state, why := waitEndedState(t, x, first[0]); state != queue.TurnCompleted {
		t.Fatalf("its turn ended %s %q", state, why)
	}
	for _, e := range x.onControl(event.TurnStarted) {
		if e.Turn == first[0] && (e.Origin == nil || e.Origin.Kind != event.OriginOn || e.Origin.Due == nil || !e.Origin.Due.Equal(made.Due)) {
			t.Errorf("turn.started's origin: %+v", e.Origin)
		}
	}

	second := x.timer(made.ID).Due
	x.whileStopped(func() { to(second.Add(5 * time.Minute)) })
	waitFor(t, "the missed due time is skipped", func() bool { return x.timer(made.ID).Skipped != nil })
	skips := x.onControl(event.OnSkipped)
	if len(skips) != 1 || skips[0].On == nil || skips[0].On.Reason != queue.SkipMissed || !skips[0].On.Due.Equal(second) {
		t.Fatalf("on.skipped: %+v", skips)
	}
	if n := len(x.timerTurns(made.ID)); n != 1 {
		t.Fatalf("%d turns after a missed due time, want the first alone", n)
	}

	third := x.timer(made.ID).Due
	if !third.Equal(second.Add(2 * time.Hour)) {
		t.Errorf("next due %s, want %s", third, second.Add(2*time.Hour))
	}
	to(third)
	waitFor(t, "the timer goes on", func() bool { return len(x.timerTurns(made.ID)) == 2 })
	for _, turn := range x.timerTurns(made.ID) {
		if state, why := waitEndedState(t, x, turn); state != queue.TurnCompleted {
			t.Errorf("turn %s ended %s %q", turn, state, why)
		}
	}
}
