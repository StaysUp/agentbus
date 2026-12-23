package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/staysup/agentbus/body"
	"github.com/staysup/agentbus/event"
)

// fullScan matches a plan step that reads a whole table of the record, or
// the whole of one of its indexes.
var fullScan = regexp.MustCompile(`\bSCAN (events|calls|replies)\b`)

// lacksScale builds control's record for TestLacksAsksAFixedNumberOfIndexedQueries:
// a session with many other turns and probes, and a turn t of 2000 events
// whose ids control lacks. Control holds the events of the even calls under
// ids of its own (its relay's), and none of the odd calls'. It keeps the
// request and reply of the even calls. It answers the runner's holding of t.
func lacksScale(t *testing.T, ctl *Store) TurnHolding {
	t.Helper()
	now := time.Now().UTC()
	var evs []event.Event
	// The rest of the session: 60 turns of 50 events each, and a probe of
	// each run, none of them t.
	for i := range 60 {
		turn := fmt.Sprintf("o%d", i)
		for j := range 50 {
			evs = append(evs, event.Event{ID: fmt.Sprintf("%s-%d", turn, j), Kind: event.ModelRequested, Session: "s",
				Turn: turn, Exchange: fmt.Sprintf("%s-x%d", turn, j/2), Time: now})
		}
		evs = append(evs, event.Event{ID: turn + "-probe", Kind: event.ModelRequested, Session: "s", Run: turn, Probe: true,
			Exchange: turn + "-px", Time: now})
	}
	var h TurnHolding
	kinds := []event.Kind{event.ModelRequested, event.ToolRequested}
	for i := range 2000 {
		x := fmt.Sprintf("t-x%d", i/4)
		k := kinds[i%2]
		h.Events = append(h.Events, HeldEvent{ID: fmt.Sprintf("r%d", i), Kind: string(k), Exchange: x, Of: 2})
		if (i/4)%2 == 0 {
			evs = append(evs, event.Event{ID: fmt.Sprintf("relay%d", i), Kind: k, Session: "s", Turn: "t", Exchange: x, Time: now})
		}
	}
	// A probe of run t, which control holds by the runner's own id.
	h.Events = append(h.Events, HeldEvent{ID: "t-probe", Kind: string(event.ModelRequested), Exchange: "t-px", Of: 1})
	evs = append(evs, event.Event{ID: "t-probe", Kind: event.ModelRequested, Session: "s", Run: "t", Probe: true, Exchange: "t-px", Time: now})
	if _, err := ctl.AppendOnceAll(evs); err != nil {
		t.Fatal(err)
	}
	for i := range 500 {
		x := fmt.Sprintf("t-x%d", i)
		h.Calls = append(h.Calls, x)
		h.Replies = append(h.Replies, x)
		if i%2 != 0 {
			continue
		}
		if err := ctl.KeepCall(body.Call{Exchange: x, Session: "s", Vendor: "anthropic", Time: now, Size: 2,
			Request: body.Request{Top: json.RawMessage(`{}`)}}); err != nil {
			t.Fatal(err)
		}
		if err := ctl.KeepReply(body.Reply{Exchange: x, Status: 200, Time: now, Message: json.RawMessage(`{}`)}); err != nil {
			t.Fatal(err)
		}
	}
	return h
}

// Lacks asks control's record a fixed number of queries, each of them a
// search of an index, however many events a turn has: it read every event
// one query at a time, and counted a call's events once per event it could
// not find by id, and a large turn's question then took 10 to 23 s, past the
// runner's 10 s (2026-12-16). Its answer stays the same: nothing control
// lacks reads as held.
func TestLacksAsksAFixedNumberOfIndexedQueries(t *testing.T) {
	ctl, err := Open(filepath.Join(t.TempDir(), "events.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer ctl.Close()
	h := lacksScale(t, ctl)

	type asked struct {
		query string
		args  []any
	}
	var queries []asked
	ctl.lacksQuery = func(q string, args []any) { queries = append(queries, asked{q, args}) }

	small := TurnHolding{Events: h.Events[:8], Calls: h.Calls[:2], Replies: h.Replies[:2]}
	if _, err := ctl.Lacks("s", "t", small); err != nil {
		t.Fatal(err)
	}
	few := len(queries)
	queries = nil
	l, err := ctl.Lacks("s", "t", h)
	if err != nil {
		t.Fatal(err)
	}
	if len(queries) != few || few == 0 {
		t.Fatalf("Lacks asked %d queries for 8 events and %d for %d: the count must not grow with the events", few, len(queries), len(h.Events))
	}
	for _, q := range queries {
		rows, err := ctl.r.Query("EXPLAIN QUERY PLAN "+q.query, q.args...)
		if err != nil {
			t.Fatal(err)
		}
		var plan []string
		for rows.Next() {
			var id, parent, unused int
			var detail string
			if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
				t.Fatal(err)
			}
			plan = append(plan, detail)
		}
		rows.Close()
		if q.query == lacksUnfound && strings.Count(strings.Join(plan, "\n"), "INDEX events_id ") != 2 {
			t.Errorf("the id lookup does not search events_id in both branches:\n  %s", strings.Join(plan, "\n  "))
		}
		for _, d := range plan {
			if fullScan.MatchString(d) {
				t.Errorf("a query of Lacks reads a whole table:\n%s\nplan:\n  %s", q.query, strings.Join(plan, "\n  "))
			}
		}
	}

	// The answer: the events of the odd calls, which control holds under no
	// id, and the odd calls' requests and replies.
	var wantEvents, wantCalls []string
	for i := range 2000 {
		if (i/4)%2 != 0 {
			wantEvents = append(wantEvents, fmt.Sprintf("r%d", i))
		}
	}
	for i := range 500 {
		if i%2 != 0 {
			wantCalls = append(wantCalls, fmt.Sprintf("t-x%d", i))
		}
	}
	if want := len(h.Events) + len(h.Calls) + len(h.Replies); l.Checked != want {
		t.Errorf("checked %d names, want every one asked, %d", l.Checked, want)
	}
	if !slices.Equal(l.Events, wantEvents) {
		t.Errorf("lacking %d events, want %d (first %v)", len(l.Events), len(wantEvents), l.Events[:min(4, len(l.Events))])
	}
	if !slices.Equal(l.Calls, wantCalls) || !slices.Equal(l.Replies, wantCalls) {
		t.Errorf("lacking %d calls and %d replies, want %d of each", len(l.Calls), len(l.Replies), len(wantCalls))
	}
}

// A count of a call's events by kind holds no more than control has of it:
// one event of a pair control holds under another id does not make the pair
// held, and an event of a call in another turn counts for none of t's.
func TestLacksCountsOnlyTheTurnsOwnEvents(t *testing.T) {
	ctl, err := Open(filepath.Join(t.TempDir(), "events.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer ctl.Close()
	now := time.Now().UTC()
	for _, e := range []event.Event{
		{ID: "relay-a", Kind: event.ToolRequested, Session: "s", Turn: "t", Exchange: "x", Time: now},
		{ID: "other", Kind: event.ToolRequested, Session: "s", Turn: "u", Exchange: "y", Time: now},
		{ID: "probe", Kind: event.ToolRequested, Session: "s", Run: "t", Probe: true, Exchange: "px", Time: now},
	} {
		if _, err := ctl.AppendOnce(e); err != nil {
			t.Fatal(err)
		}
	}
	h := TurnHolding{Events: []HeldEvent{
		{ID: "a", Kind: string(event.ToolRequested), Exchange: "x", Of: 2},
		{ID: "b", Kind: string(event.ToolRequested), Exchange: "x", Of: 2},
		{ID: "c", Kind: string(event.ToolRequested), Exchange: "y", Of: 1},
		{ID: "d", Kind: string(event.ToolRequested), Exchange: "px", Of: 1},
		{ID: "e", Kind: string(event.ModelRequested), Exchange: "px", Of: 1},
		{ID: "probe", Kind: string(event.ModelRequested)},
		{ID: "other", Kind: string(event.ToolRequested)},
	}}
	l, err := ctl.Lacks("s", "t", h)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"a", "b", "c", "e", "other"}; !slices.Equal(l.Events, want) {
		t.Fatalf("lacking %v, want %v", l.Events, want)
	}
}

// A question whose asker has left stops: control does no more work for it.
func TestLacksStopsWithItsContext(t *testing.T) {
	ctl, err := Open(filepath.Join(t.TempDir(), "events.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer ctl.Close()
	h := lacksScale(t, ctl)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := ctl.LacksContext(ctx, "s", "t", h); !errors.Is(err, context.Canceled) {
		t.Fatalf("a question whose context ended: %v, want context.Canceled", err)
	}
}
