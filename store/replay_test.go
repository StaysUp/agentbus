package store

import (
	"encoding/json"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/staysup/agentbus/body"
	"github.com/staysup/agentbus/event"
)

// A reply is kept as one piece, byte for byte, read back by Reply and shown
// in the call's context; a second reply for the exchange is ignored.
func TestKeepReply(t *testing.T) {
	s := open(t, filepath.Join(t.TempDir(), "events.db"))
	if err := s.KeepCall(call("x-1", `{"role":"user","content":"a"}`)); err != nil {
		t.Fatal(err)
	}
	msg := `{"role":"assistant","content":[{"type":"thinking","thinking":"","signature":"c2ln"},{"type":"text","text":"<b> & c"}]}`
	if err := s.KeepReply(body.Reply{Exchange: "x-1", Status: 200, Stop: "end_turn", Time: time.Unix(1, 0), Message: json.RawMessage(msg)}); err != nil {
		t.Fatal(err)
	}
	if err := s.KeepReply(body.Reply{Exchange: "x-1", Status: 200, Stop: "other", Message: json.RawMessage(`{}`)}); err != nil {
		t.Fatal(err)
	}
	r, ok, err := s.Reply("x-1")
	if err != nil || !ok || string(r.Message) != msg || r.Stop != "end_turn" || r.Status != 200 {
		t.Fatalf("reply %+v %v %v", r, ok, err)
	}
	if _, ok, _ := s.Reply("x-2"); ok {
		t.Error("a reply for an exchange never kept")
	}
	c, ok, err := s.CallContext("x-1", true)
	if err != nil || !ok || c.Reply == nil || string(c.Reply.JSON) != msg || c.Reply.Size != len(msg) ||
		c.Reply.Hash != (body.Piece{JSON: json.RawMessage(msg)}).Hash() || c.StopReason != "end_turn" {
		t.Fatalf("context %+v %v %v", c, ok, err)
	}
	c, _, _ = s.CallContext("x-1", false)
	if c.Reply == nil || c.Reply.JSON != nil {
		t.Errorf("full=false reply %+v, want sizes only", c.Reply)
	}
}

// What a replayed turn reads: its turn.started, the session's turns newest
// first, and a turn's calls from model.requested, newest request first,
// without probes, with what their model.responded says.
func TestReplayQueries(t *testing.T) {
	s := open(t, filepath.Join(t.TempDir(), "events.db"))
	now := time.Unix(1793858039, 0)
	for _, e := range []event.Event{
		{ID: "1", Kind: event.TurnStarted, Session: "s", Turn: "t1", Text: "first"},
		{ID: "2", Kind: event.ModelRequested, Session: "s", Turn: "t1", Exchange: "x-1"},
		{ID: "3", Kind: event.ModelRequested, Session: "s", Turn: "t1", Exchange: "x-2", Probe: true},
		{ID: "4", Kind: event.ModelResponded, Session: "s", Turn: "t1", Exchange: "x-2", Status: 200, Probe: true},
		{ID: "5", Kind: event.ModelRequested, Session: "s", Turn: "t1", Exchange: "x-3"},
		{ID: "6", Kind: event.ModelRequested, Session: "s", Turn: "t1", Exchange: "x-4"},
		{ID: "7", Kind: event.ModelResponded, Session: "s", Turn: "t1", Exchange: "x-4", Status: 200, StopReason: "end_turn"},
		{ID: "8", Kind: event.ModelResponded, Session: "s", Turn: "t1", Exchange: "x-3", Status: 529, Error: "overloaded"},
		{ID: "9", Kind: event.ModelResponded, Session: "s", Turn: "t1", Exchange: "x-1", Status: 200, StopReason: "max_tokens"},
		{ID: "10", Kind: event.ModelRequested, Session: "s", Turn: "t1", Exchange: "x-5"}, // its reply event lost
		// The gateway's verdict on x-4: compacted (another turn's does not count).
		{ID: "10a", Kind: event.HistoryCompacted, Session: "s", Turn: "t1", Exchange: "x-4"},
		{ID: "10b", Kind: event.HistoryCompacted, Session: "s", Turn: "t2", Exchange: "x-1"},
		{ID: "11", Kind: event.TurnStarted, Session: "s", Turn: "t2", Text: "second", ReplayFrom: "t1"},
		{ID: "12", Kind: event.TurnStarted, Session: "other", Turn: "t9", Text: "elsewhere"},
	} {
		e.Time = now
		if _, _, err := s.Append(e); err != nil {
			t.Fatal(err)
		}
	}
	p, _, from, tr, ok, err := s.TurnStart("s", "t2")
	if err != nil || !ok || p != "second" || from != "t1" || tr {
		t.Errorf("turn start %q %q %v %v", p, from, ok, err)
	}
	if _, _, _, _, ok, _ := s.TurnStart("s", "t9"); ok {
		t.Error("another session's turn found")
	}
	if got, err := s.SessionTurns("s"); err != nil || !reflect.DeepEqual(got, []string{"t2", "t1"}) {
		t.Errorf("turns %v %v", got, err)
	}
	// Request order, whatever order the replies landed in; the lost reply
	// is still listed.
	// A reply's error is carried, so a reply that did not arrive whole is
	// never read as finished from its stop reason alone.
	want := []Call{{"x-5", false, 0, "", "", false}, {"x-4", true, 200, "end_turn", "", true}, {"x-3", true, 529, "", "overloaded", false},
		{"x-1", true, 200, "max_tokens", "", false}}
	if got, err := s.TurnCalls("s", "t1"); err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("calls %v %v\nwant %v", got, err, want)
	}
	if used, err := s.UsedReplay("s"); err != nil || !used {
		t.Errorf("used replay %v %v, want true", used, err)
	}
	if used, err := s.UsedReplay("other"); err != nil || used {
		t.Errorf("other used replay %v %v, want false", used, err)
	}
	if closed, err := s.TurnClosed("s", "t1"); err != nil || closed {
		t.Errorf("t1 closed %v %v, want false", closed, err)
	}
	if _, _, err := s.Append(event.Event{ID: "13", Kind: event.RunEnded, Session: "s", Turn: "t1", Time: now}); err != nil {
		t.Fatal(err)
	}
	if closed, err := s.TurnClosed("s", "t1"); err != nil || !closed {
		t.Errorf("t1 closed %v %v, want true", closed, err)
	}
}

// A drop naming the session after the turn started, a drop for every
// session, or an unsettled run.ended make a turn incomplete; a drop
// before the turn or for another session does not.
func TestTurnIncomplete(t *testing.T) {
	now := time.Unix(1793858039, 0)
	for name, tc := range map[string]struct {
		evs  []event.Event
		want bool
	}{
		"clean":                {nil, false},
		"drop before the turn": {[]event.Event{{ID: "d", Kind: event.EventsDropped, Dropped: 1, Sessions: []string{"s"}}}, false},
		"drop after, this session": {[]event.Event{{ID: "a", Kind: event.TurnStarted, Session: "s", Turn: "t1"},
			{ID: "d", Kind: event.EventsDropped, Dropped: 1, Sessions: []string{"x", "s"}}}, true},
		"drop after, other session": {[]event.Event{{ID: "a", Kind: event.TurnStarted, Session: "s", Turn: "t1"},
			{ID: "d", Kind: event.EventsDropped, Dropped: 1, Sessions: []string{"x"}}}, false},
		"drop after, every session": {[]event.Event{{ID: "a", Kind: event.TurnStarted, Session: "s", Turn: "t1"},
			{ID: "d", Kind: event.EventsDropped, Dropped: 1, AllSessions: true}}, true},
		"unsettled": {[]event.Event{{ID: "a", Kind: event.TurnStarted, Session: "s", Turn: "t1"},
			{ID: "c", Kind: event.RunEnded, Session: "s", Turn: "t1", Unsettled: true}}, true},
	} {
		s := open(t, filepath.Join(t.TempDir(), "events.db"))
		evs := tc.evs
		if name == "drop before the turn" {
			evs = append(evs, event.Event{ID: "a", Kind: event.TurnStarted, Session: "s", Turn: "t1"})
		}
		for _, e := range evs {
			e.Time = now
			if _, _, err := s.Append(e); err != nil {
				t.Fatal(err)
			}
		}
		if got, err := s.TurnIncomplete("s", "t1"); err != nil || got != tc.want {
			t.Errorf("%s: %v %v, want %v", name, got, err, tc.want)
		}
	}
}

// TurnEnd reads stopped from the turn's newest run.ended.
func TestTurnEndStopped(t *testing.T) {
	s := open(t, filepath.Join(t.TempDir(), "events.db"))
	code := 143
	for _, e := range []event.Event{
		{ID: "c1", Kind: event.RunEnded, Time: time.Unix(1, 0), Session: "s", Turn: "t_a", ExitCode: &code, Stopped: true},
		{ID: "c2", Kind: event.RunEnded, Time: time.Unix(2, 0), Session: "s", Turn: "t_b", ExitCode: &code},
	} {
		if _, _, err := s.Append(e); err != nil {
			t.Fatal(err)
		}
	}
	if e, err := s.TurnEnd("s", "t_a"); err != nil || !e.Stopped || !e.Closed || *e.ExitCode != 143 {
		t.Errorf("t_a %+v %v, want stopped", e, err)
	}
	if e, err := s.TurnEnd("s", "t_b"); err != nil || e.Stopped {
		t.Errorf("t_b %+v %v, want not stopped", e, err)
	}
	if e, err := s.TurnEnd("s", "t_none"); err != nil || e.Stopped || e.Closed {
		t.Errorf("t_none %+v %v", e, err)
	}
}

// TurnBudget reads the history budget a turn's first turn.started records:
// none for a turn that records none (one from before 0.6.14), none for a
// turn not in the record, and never a later turn.started's.
func TestTurnBudget(t *testing.T) {
	s := open(t, filepath.Join(t.TempDir(), "events.db"))
	now := time.Now().UTC()
	for _, e := range []event.Event{
		{ID: "1", Kind: event.TurnStarted, Session: "s", Turn: "t1", Text: "first", HistoryBudget: 0.3},
		{ID: "2", Kind: event.TurnStarted, Session: "s", Turn: "t1", Text: "first", HistoryBudget: 0.9}, // a later one
		{ID: "3", Kind: event.TurnStarted, Session: "s", Turn: "t2", Text: "older"},
	} {
		e.Time = now
		if _, _, err := s.Append(e); err != nil {
			t.Fatal(err)
		}
	}
	if b, ok, err := s.TurnBudget("s", "t1"); err != nil || !ok || b != 0.3 {
		t.Errorf("t1 budget %v %v %v, want 0.3", b, ok, err)
	}
	for _, turn := range []string{"t2", "t9"} {
		if b, ok, err := s.TurnBudget("s", turn); err != nil || ok || b != 0 {
			t.Errorf("%s budget %v %v %v, want none", turn, b, ok, err)
		}
	}
}

// TurnStarts walks the session's turns once, as SessionTurns lists them,
// each with its first turn.started's values, in batches: a turn.started
// stored in the middle of the walk is not in it, and no turn comes twice.
func TestTurnStartsIsOneWalk(t *testing.T) {
	s := open(t, filepath.Join(t.TempDir(), "events.db"))
	batch := turnStartsBatch
	turnStartsBatch = 2
	t.Cleanup(func() { turnStartsBatch = batch })
	now := time.Now().UTC()
	for i, e := range []event.Event{
		{Turn: "t1", Text: "one"}, {Turn: "t2", Text: "two"}, {Turn: "t1", Text: "one again"},
		{Turn: "t3", Text: "three", Continuity: "transcript"}, {Turn: "t4", Text: "four"},
	} {
		e.ID, e.Kind, e.Session, e.Time = "e"+string(rune('0'+i)), event.TurnStarted, "s", now
		if _, _, err := s.Append(e); err != nil {
			t.Fatal(err)
		}
	}
	want, err := s.SessionTurns("s")
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	var prompts []string
	err = s.TurnStarts("s", func(p string, _ int) []string { return []string{p} }, func(r TurnStartRow) error {
		if len(got) == 1 {
			if _, _, err := s.Append(event.Event{ID: "late", Kind: event.TurnStarted, Session: "s", Turn: "t_late", Time: now}); err != nil {
				return err
			}
		}
		got = append(got, r.Turn)
		prompts = append(prompts, r.Keys[0])
		if r.Turn == "t3" != r.Transcript {
			t.Errorf("turn %s: transcript %v", r.Turn, r.Transcript)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("the walk read %v, want %v", got, want)
	}
	if !reflect.DeepEqual(prompts, []string{"four", "three", "two", "one"}) {
		t.Fatalf("prompts %v: each must be its turn's first", prompts)
	}
}
