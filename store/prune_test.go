package store

import (
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/staysup/agentbus/body"
	"github.com/staysup/agentbus/event"
)

// A turn removed from the store takes its events and its call's bodies with
// it, and the sweep then takes only the pieces no other call names. A turn
// that holds more than was checked (an event recorded after the check) is not
// removed at all.
func TestRemoveTurnAndSweep(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "events.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	now := time.Now().UTC()
	for _, turn := range []string{"t_a", "t_b"} {
		x := "x-" + turn
		for _, e := range []event.Event{
			{ID: "s-" + turn, Kind: event.TurnStarted, Session: "s", Turn: turn, Time: now},
			{ID: "q-" + turn, Kind: event.ModelRequested, Session: "s", Turn: turn, Exchange: x, Time: now},
			{ID: "p-" + turn, Kind: event.ModelRequested, Session: "s", Run: turn, Probe: true, Exchange: x + "-probe", Time: now},
		} {
			if _, _, err := st.Append(e); err != nil {
				t.Fatal(err)
			}
		}
		if err := st.KeepCall(body.Call{Exchange: x, Session: "s", Vendor: "anthropic", Time: now, Size: 2,
			Request: body.Request{Top: json.RawMessage(`{}`), Pieces: []body.Piece{
				{Kind: body.Message, Label: "user", JSON: json.RawMessage(`{"own":"` + turn + `"}`)},
				{Kind: body.Message, Label: "user", JSON: json.RawMessage(`{"shared":1}`)}}}}); err != nil {
			t.Fatal(err)
		}
		if err := st.KeepReply(body.Reply{Exchange: x, Status: 200, Time: now, Message: json.RawMessage(`{"r":"` + turn + `"}`)}); err != nil {
			t.Fatal(err)
		}
	}
	h, err := st.HoldingOf("s", "t_a")
	if err != nil {
		t.Fatal(err)
	}
	if len(h.Events) != 3 || len(h.Calls) != 1 || len(h.Replies) != 1 {
		t.Fatalf("holding of t_a: %+v", h)
	}
	// Recorded after the check: the removal must not take it unchecked.
	if _, _, err := st.Append(event.Event{ID: "late", Kind: event.RunEnded, Session: "s", Turn: "t_a", Time: now}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.RemoveTurn("s", "t_a", h); !errors.Is(err, ErrTurnGrew) {
		t.Fatalf("a turn that grew: %v, want ErrTurnGrew", err)
	}
	if h, _ = st.HoldingOf("s", "t_a"); len(h.Events) != 4 {
		t.Fatalf("a turn that grew lost events: %d of 4", len(h.Events))
	}
	gone, err := st.RemoveTurn("s", "t_a", h)
	if err != nil || gone.Events != 4 || gone.Calls != 1 || gone.Replies != 1 {
		t.Fatalf("removed %+v, %v; want 4 events, 1 call, 1 reply", gone, err)
	}
	pieces, err := st.SweepPieces()
	if err != nil || pieces != 2 {
		t.Fatalf("swept %d pieces, %v; want t_a's own message and its reply", pieces, err)
	}
	c, ok, err := st.CallContext("x-t_b", true)
	if err != nil || !ok || len(c.Pieces) != 2 || string(c.Pieces[1].JSON) != `{"shared":1}` {
		t.Fatalf("t_b's call after the sweep: %+v %v %v", c, ok, err)
	}
}

// An event control lacks by id is held by its kind and call only when control
// holds as many events of that kind and call: one call with two events of a
// kind, one never sent, is not held whole (Fable t_359b32b5ad4e4b46 P2).
func TestLacksCountsEventsOfOneCall(t *testing.T) {
	ctl, err := Open(filepath.Join(t.TempDir(), "events.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer ctl.Close()
	now := time.Now().UTC()
	if _, err := ctl.AppendOnce(event.Event{ID: "relay-1", Kind: event.ToolRequested, Session: "s", Turn: "t", Exchange: "x", Time: now}); err != nil {
		t.Fatal(err)
	}
	h := TurnHolding{Events: []HeldEvent{{ID: "a", Kind: string(event.ToolRequested), Exchange: "x"}, {ID: "b", Kind: string(event.ToolRequested), Exchange: "x"}}}
	l, err := ctl.Lacks("s", "t", h)
	if err != nil {
		t.Fatal(err)
	}
	if len(l.Events) != 2 {
		t.Fatalf("control holds 1 of the call's 2 tool.requested, and lacks %v; want both named", l.Events)
	}
	if _, err := ctl.AppendOnce(event.Event{ID: "relay-2", Kind: event.ToolRequested, Session: "s", Turn: "t", Exchange: "x", Time: now}); err != nil {
		t.Fatal(err)
	}
	if l, err = ctl.Lacks("s", "t", h); err != nil || !l.Empty() {
		t.Fatalf("control holds both, and lacks %v %v", l, err)
	}
}

// Two events of one kind and call that control holds under ids of its own
// are held whole: the count each names (HoldingOf) is the count wanted, not
// one more (CodeRabbit on the split fix, 2026-12-14).
func TestLacksHoldsAPairOfOneCallUnderOtherIDs(t *testing.T) {
	runner, err := Open(filepath.Join(t.TempDir(), "runner.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer runner.Close()
	ctl, err := Open(filepath.Join(t.TempDir(), "control.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer ctl.Close()
	now := time.Now().UTC()
	for _, id := range []string{"a", "b"} {
		e := event.Event{ID: id, Kind: event.ToolRequested, Session: "s", Turn: "t", Exchange: "x", Time: now}
		if _, err := runner.AppendOnce(e); err != nil {
			t.Fatal(err)
		}
		e.ID = "relay-" + id
		if _, err := ctl.AppendOnce(e); err != nil {
			t.Fatal(err)
		}
	}
	h, err := runner.HoldingOf("s", "t")
	if err != nil {
		t.Fatal(err)
	}
	l, err := ctl.Lacks("s", "t", h)
	if err != nil || !l.Empty() {
		t.Fatalf("control holds both events of the call, and lacks %v %v", l, err)
	}
}

// A call kept while a sweep runs, after the sweep read what the calls name,
// keeps every piece it names: the sweep's journal holds them (the sweep reads
// the calls with no lock held, 2026-12-14).
func TestSweepKeepsAPieceACallNamesMidSweep(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "events.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	now := time.Now().UTC()
	piece := body.Piece{Kind: body.Message, Label: "user", JSON: json.RawMessage(`{"again":1}`)}
	// A piece no call names now: its call was removed.
	if err := st.KeepCall(body.Call{Exchange: "x-old", Session: "s", Vendor: "anthropic", Time: now, Size: 1,
		Request: body.Request{Top: json.RawMessage(`{}`), Pieces: []body.Piece{piece}}}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.AppendOnce(event.Event{ID: "q", Kind: event.ModelRequested, Session: "s", Turn: "t_old", Exchange: "x-old", Time: now}); err != nil {
		t.Fatal(err)
	}
	h, _ := st.HoldingOf("s", "t_old")
	if _, err := st.RemoveTurn("s", "t_old", h); err != nil {
		t.Fatal(err)
	}
	// The sweep has read the calls and found the piece named by none; a new
	// call names it before the sweep deletes.
	st.sweepRead = func() {
		if err := st.KeepCall(body.Call{Exchange: "x-new", Session: "s", Vendor: "anthropic", Time: now, Size: 1,
			Request: body.Request{Top: json.RawMessage(`{}`), Pieces: []body.Piece{piece}}}); err != nil {
			t.Error(err)
		}
	}
	if _, err := st.SweepPieces(); err != nil {
		t.Fatal(err)
	}
	c, ok, err := st.CallContext("x-new", true)
	if err != nil || !ok || len(c.Pieces) != 1 || c.Pieces[0].JSON == nil {
		t.Fatalf("the call kept mid-sweep lost its piece: %+v %v %v", c, ok, err)
	}
}
