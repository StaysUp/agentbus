package api

import (
	"encoding/json"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/queue"
)

// A turn names its machine on GET /api/v0/turns and /turns/{id}: from the
// record's latest turn.taken once started (even after the machine is removed),
// or from its job while it waits when decided, or from its runner once taken.
func TestTurnSaysItsRunner(t *testing.T) {
	t.Parallel()
	start := time.Date(2026, 12, 28, 9, 0, 0, 0, time.UTC)
	var skew atomic.Int64
	e := newJobsEnvAt(t, func() time.Time { return start.Add(time.Duration(skew.Load())) })
	const conA, conB = "con_aaaaaaaaaaaaaaaa", "con_bbbbbbbbbbbbbbbb"
	var rB queue.Runner
	for name, machine := range map[string]string{"ra": conA, "rb": conB} {
		r, err := e.q.RegisterRunner(queue.DefaultTeam, name, nil, "hash-"+name,
			&queue.Capabilities{Machine: machine, Inventory: &queue.Inventory{Turns: queue.Class{Total: 2}}})
		if err != nil {
			t.Fatal(err)
		}
		if machine == conB {
			rB = r
		}
	}
	check := func(when, turn, want string) {
		t.Helper()
		var one struct {
			Turn map[string]json.RawMessage `json:"turn"`
		}
		if code := getJSON(t, e, "/api/v0/turns/"+turn, &one); code != http.StatusOK {
			t.Fatalf("%s: GET /turns/%s: %d", when, turn, code)
		}
		views := map[string]map[string]json.RawMessage{"/turns/{id}": one.Turn}
		var list struct {
			Turns []map[string]json.RawMessage `json:"turns"`
		}
		if code := getJSON(t, e, "/api/v0/turns", &list); code != http.StatusOK {
			t.Fatalf("%s: GET /turns: %d", when, code)
		}
		for _, v := range list.Turns {
			if string(v["id"]) == `"`+turn+`"` {
				views["/turns"] = v
			}
		}
		if len(views) != 2 {
			t.Fatalf("%s: turn %s missing from list", when, turn)
		}
		for route, v := range views {
			raw, has := v["runner"]
			if want == "" {
				if has {
					t.Errorf("%s: %s has runner %s, want none", when, route, raw)
				}
				continue
			}
			var got string
			if !has || json.Unmarshal(raw, &got) != nil || got != want {
				t.Errorf("%s: %s has runner %s, want %q", when, route, raw, want)
			}
		}
	}

	// Queued with no machine decided yet.
	free, _, err := e.q.Create(queue.DefaultTeam, queue.KindTurn, "", queue.Spec{Harness: "claude", Prompt: "x"}, queue.Links{})
	if err != nil {
		t.Fatal(err)
	}
	check("queued undecided", free.Turn, "")

	// Queued with machine decided.
	pinned, _, err := e.q.Create(queue.DefaultTeam, queue.KindTurn, "", queue.Spec{Harness: "claude", Prompt: "x", Machine: conA}, queue.Links{})
	if err != nil {
		t.Fatal(err)
	}
	check("queued pinned", pinned.Turn, conA)

	// Taken before turn.started: reports the runner that took it.
	taken, att, ok, _, err := e.q.Take(rB.ID, time.Hour, queue.LaneInteractive)
	if err != nil || !ok || taken.Turn != free.Turn {
		t.Fatalf("take: %+v %v %v", taken, ok, err)
	}
	check("taken before start", free.Turn, conB)

	// Started with turn.taken in the record; stays named after removal.
	if _, _, err := e.q.Start(rB.ID, att.ID, att.Number, time.Hour); err != nil {
		t.Fatal(err)
	}
	appendAll(t, e.store,
		event.Event{ID: "evt_tk_" + free.ID, Kind: event.TurnTaken, Time: taken.Created, Turn: free.Turn, JobSession: free.Session, Runner: conB},
		event.Event{ID: "evt_st_" + free.Turn, Kind: event.TurnStarted, Time: taken.Created, Session: free.Session, Turn: free.Turn, Harness: "claude"},
	)
	if _, err := e.q.End(rB.ID, att.ID, att.Number, queue.Finish{Status: queue.Finished, Session: free.Session}); err != nil {
		t.Fatal(err)
	}
	skew.Store(int64(queue.RunnerFresh + time.Second))
	if err := e.q.RemoveRunner(queue.DefaultTeam, conB); err != nil {
		t.Fatal(err)
	}
	check("started after removal", free.Turn, conB)

	// Started with no turn.taken in the record stays empty even if the job named a machine.
	appendAll(t, e.store,
		event.Event{ID: "evt_st_" + pinned.Turn, Kind: event.TurnStarted, Time: pinned.Created, Session: pinned.Session, Turn: pinned.Turn, Harness: "claude"},
	)
	check("started without turn.taken", pinned.Turn, "")
}

// A turn canceled before any take omits its planned machine, and a turn
// requeued after an expired take does not report the historical attempt's machine.
func TestTurnRunnerCanceledAndRequeued(t *testing.T) {
	t.Parallel()
	start := time.Date(2026, 12, 28, 10, 0, 0, 0, time.UTC)
	var skew atomic.Int64
	e := newJobsEnvAt(t, func() time.Time { return start.Add(time.Duration(skew.Load())) })
	const conA, conC = "con_aaaaaaaaaaaaaaaa", "con_cccccccccccccccc"
	rC, err := e.q.RegisterRunner(queue.DefaultTeam, "rc", nil, "hash-rc",
		&queue.Capabilities{Machine: conC, Inventory: &queue.Inventory{Turns: queue.Class{Total: 2}}})
	if err != nil {
		t.Fatal(err)
	}
	check := func(when, turn, want string) {
		t.Helper()
		var one struct {
			Turn map[string]json.RawMessage `json:"turn"`
		}
		if code := getJSON(t, e, "/api/v0/turns/"+turn, &one); code != http.StatusOK {
			t.Fatalf("%s: GET /turns/%s: %d", when, turn, code)
		}
		views := map[string]map[string]json.RawMessage{"/turns/{id}": one.Turn}
		var list struct {
			Turns []map[string]json.RawMessage `json:"turns"`
		}
		if code := getJSON(t, e, "/api/v0/turns", &list); code != http.StatusOK {
			t.Fatalf("%s: GET /turns: %d", when, code)
		}
		for _, v := range list.Turns {
			if string(v["id"]) == `"`+turn+`"` {
				views["/turns"] = v
			}
		}
		if len(views) != 2 {
			t.Fatalf("%s: turn %s missing from list", when, turn)
		}
		for route, v := range views {
			raw, has := v["runner"]
			if want == "" {
				if has {
					t.Errorf("%s: %s has runner %s, want none", when, route, raw)
				}
				continue
			}
			var got string
			if !has || json.Unmarshal(raw, &got) != nil || got != want {
				t.Errorf("%s: %s has runner %s, want %q", when, route, raw, want)
			}
		}
	}

	canceled, _, err := e.q.Create(queue.DefaultTeam, queue.KindTurn, "", queue.Spec{Harness: "claude", Prompt: "x", Machine: conA}, queue.Links{})
	if err != nil {
		t.Fatal(err)
	}
	check("queued before cancel", canceled.Turn, conA)
	if resp, raw := do(t, e.req(t, "POST", "/api/v0/turns/"+canceled.Turn+"/stop", nil)); resp.StatusCode != http.StatusAccepted {
		t.Fatalf("stop: %d %s", resp.StatusCode, raw)
	}
	check("canceled before take", canceled.Turn, "")

	expired, _, err := e.q.Create(queue.DefaultTeam, queue.KindTurn, "", queue.Spec{Harness: "claude", Prompt: "x"}, queue.Links{})
	if err != nil {
		t.Fatal(err)
	}
	expJob, _, ok, _, err := e.q.Take(rC.ID, time.Second, queue.LaneInteractive)
	if err != nil || !ok || expJob.Turn != expired.Turn {
		t.Fatalf("take expired: %+v %v %v", expJob, ok, err)
	}
	check("taken before expire", expired.Turn, conC)
	skew.Add(int64(2 * time.Second))
	if _, err := e.q.Sweep(); err != nil {
		t.Fatal(err)
	}
	check("requeued after expire", expired.Turn, "")
}
