package jobs

import (
	"encoding/json"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/store"
)

// One rule per turn, by its access (own.go): with plan turns on each tool's
// own login, a plan turn of a harness that offers it starts with no stand-in,
// and control takes its plan readings from the runner's record, naming the
// runner itself. A key turn, and any turn with the switch off, gets its
// stand-in, and its runner's plan readings are refused: control's relay
// records those calls.
func TestOwnLoginStartAndRecord(t *testing.T) {
	for _, c := range []struct {
		name    string
		on      bool
		spec    queue.Spec
		own     bool
		planned int // the status a plan.usage batch gets
	}{
		{"a plan turn", true, queue.Spec{Harness: "claude", Folder: "/x", Prompt: "hi"}, true, 200},
		{"a plan turn, named", true, queue.Spec{Harness: "codex", Access: "subscription", Folder: "/x", Prompt: "hi"}, true, 200},
		{"a key turn", true, queue.Spec{Harness: "claude", Access: "api", Folder: "/x", Prompt: "hi"}, false, 400},
		{"a harness with no own login", true, queue.Spec{Harness: "opencode", Folder: "/x", Prompt: "hi"}, false, 400},
		{"the switch off", false, queue.Spec{Harness: "claude", Folder: "/x", Prompt: "hi"}, false, 400},
	} {
		t.Run(c.name, func(t *testing.T) {
			q, err := queue.Open(filepath.Join(t.TempDir(), "jobs.db"), nil)
			if err != nil {
				t.Fatal(err)
			}
			st, err := store.Open(filepath.Join(t.TempDir(), "events.db"))
			if err != nil {
				t.Fatal(err)
			}
			fr, _ := testFolders(t)
			s, err := New(Config{Queue: q, Token: mainTok, EnrollToken: enrollTok, MaxWait: 200 * time.Millisecond, Folders: fr, Record: st, OwnLogin: c.on})
			if err != nil {
				t.Fatal(err)
			}
			srv := httptest.NewServer(s)
			t.Cleanup(func() { srv.Close(); q.Close(); st.Close() })
			startFinisher(t, s)
			a := enroll(t, srv, 1)
			makeJob(t, q, c.spec)
			var taken TakenWork
			if code := send(t, srv, a.Token, "POST", "/api/v0/runner/take", TakeRequest{Protocol: ProtocolVersion, Lane: queue.LaneInteractive}, &taken); code != 200 {
				t.Fatalf("take: %d", code)
			}
			att := "/api/v0/runner/attempts/" + taken.Attempt.ID
			var started AttemptStarted
			if code := send(t, srv, a.Token, "POST", att+"/start", AttemptCall{Number: 1}, &started); code != 200 {
				t.Fatalf("start: %d", code)
			}
			if started.Attempt.OwnLogin != c.own || (started.StandIn == "") != c.own || (c.own && started.Signin != "") {
				t.Fatalf("own_login %v, stand-in %q, signin %q; want own login %v", started.Attempt.OwnLogin, started.StandIn, started.Signin, c.own)
			}

			account := strings.Repeat("ab", 32)
			plan := func(id string, p *event.Plan) json.RawMessage {
				b, _ := json.Marshal(event.Event{ID: id, Kind: event.PlanUsage, Time: time.Now().UTC(), Session: taken.Job.Session,
					Turn: taken.Job.Turn, Exchange: "x-run-1", Vendor: "anthropic", Plan: p})
				return b
			}
			reading := &event.Plan{Subscription: c.spec.Harness, Connection: "forged", Account: account, Runner: "rnr_forged", Window: "7d", UsedPercent: 25}
			if code := send(t, srv, a.Token, "POST", att+"/record", RecordBatch{Number: 1, Events: []json.RawMessage{plan("evt_p1", reading)}}, nil); code != c.planned {
				t.Fatalf("a plan.usage: %d, want %d", code, c.planned)
			}
			if !c.own {
				return
			}
			evs, err := st.PlanUsage()
			if err != nil || len(evs) != 1 {
				t.Fatalf("plan usage %d %v", len(evs), err)
			}
			if p := evs[0].Plan; p.Runner != a.Runner.ID || p.Connection != "" || p.Account != account || p.UsedPercent != 25 {
				t.Errorf("stored %+v, want runner %s and no connection", p, a.Runner.ID)
			}
			for name, bad := range map[string]*event.Plan{
				"no plan":         nil,
				"an account":      {Subscription: c.spec.Harness, Account: "someone@example.com", Window: "7d"},
				"a short account": {Subscription: c.spec.Harness, Account: "abcd", Window: "7d"},
			} {
				if code := send(t, srv, a.Token, "POST", att+"/record", RecordBatch{Number: 1, Events: []json.RawMessage{plan("evt_"+name, bad)}}, nil); code != 400 {
					t.Errorf("%s: %d, want 400", name, code)
				}
			}
		})
	}
}

// Who records a turn's calls is decided once, when its attempt starts, and
// kept on the attempt: a control started again with the switch off still
// takes the turn's plan readings and its probes from the runner, and a start
// sent again gets the first decision (review t_efa3bbead6fe2aff P2: the
// record decided again from control's settings and refused the whole batch).
// A probe of the run names it as run, not turn (review t_efa3bbead6fe2aff
// P1: the quota probe's events never reached control).
func TestOwnLoginDecidedOnceAtStart(t *testing.T) {
	dir := t.TempDir()
	q, err := queue.Open(filepath.Join(dir, "jobs.db"), nil)
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(filepath.Join(dir, "events.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { q.Close(); st.Close() })
	fr, _ := testFolders(t)
	serve := func(on bool) *httptest.Server {
		s, err := New(Config{Queue: q, Token: mainTok, EnrollToken: enrollTok, MaxWait: 200 * time.Millisecond, Folders: fr, Record: st, OwnLogin: on})
		if err != nil {
			t.Fatal(err)
		}
		srv := httptest.NewServer(s)
		t.Cleanup(srv.Close)
		return srv
	}
	first := serve(true)
	a := enroll(t, first, 1)
	makeJob(t, q, queue.Spec{Harness: "claude", Folder: "/x", Prompt: "hi"})
	var taken TakenWork
	if code := send(t, first, a.Token, "POST", "/api/v0/runner/take", TakeRequest{Protocol: ProtocolVersion, Lane: queue.LaneInteractive}, &taken); code != 200 {
		t.Fatalf("take: %d", code)
	}
	att := "/api/v0/runner/attempts/" + taken.Attempt.ID
	var started AttemptStarted
	if code := send(t, first, a.Token, "POST", att+"/start", AttemptCall{Number: 1}, &started); code != 200 || !started.Attempt.OwnLogin {
		t.Fatalf("start: %d, own login %v", code, started.Attempt.OwnLogin)
	}

	// Control again, with the switch off.
	again := serve(false)
	var restarted AttemptStarted
	if code := send(t, again, a.Token, "POST", att+"/start", AttemptCall{Number: 1}, &restarted); code != 200 || !restarted.Attempt.OwnLogin || restarted.StandIn != "" {
		t.Fatalf("start sent again: %d, own login %v, stand-in %q", code, restarted.Attempt.OwnLogin, restarted.StandIn)
	}
	now := time.Now().UTC()
	reading, _ := json.Marshal(event.Event{ID: "evt_p1", Kind: event.PlanUsage, Time: now, Session: taken.Job.Session,
		Turn: taken.Job.Turn, Exchange: "x-run-1", Vendor: "anthropic", Plan: &event.Plan{Subscription: "claude", Account: strings.Repeat("ab", 32), Window: "7d"}})
	probe, _ := json.Marshal(event.Event{ID: "evt_q1", Kind: event.ModelRequested, Time: now, Session: taken.Job.Session,
		Run: taken.Job.Turn, Probe: true, Exchange: "x-run-2", Vendor: "anthropic"})
	if code := send(t, again, a.Token, "POST", att+"/record", RecordBatch{Number: 1, Events: []json.RawMessage{reading, probe}}, nil); code != 200 {
		t.Fatalf("the turn's plan reading and probe: %d, want 200", code)
	}
	if evs, err := st.PlanUsage(); err != nil || len(evs) != 1 {
		t.Fatalf("plan usage %d %v", len(evs), err)
	}
	recs, err := st.After(0, store.Filter{Turn: taken.Job.Turn, TurnSession: taken.Job.Session, Run: true}, 100)
	found := false
	for _, r := range recs {
		found = found || strings.Contains(string(r.Data), `"evt_q1"`)
	}
	if err != nil || !found {
		t.Fatalf("the probe is not in the run's record (%v)", err)
	}
	// A probe that names another run is not the job's.
	other, _ := json.Marshal(event.Event{ID: "evt_q2", Kind: event.ModelRequested, Time: now, Session: taken.Job.Session,
		Run: "t_other", Probe: true, Exchange: "x-run-3", Vendor: "anthropic"})
	if code := send(t, again, a.Token, "POST", att+"/record", RecordBatch{Number: 1, Events: []json.RawMessage{other}}, nil); code != 400 {
		t.Fatalf("a probe of another run: %d, want 400", code)
	}
	// Only a probe has no turn: a call event that names the run but is not
	// one is refused, so none is stored without its turn.
	notProbe, _ := json.Marshal(event.Event{ID: "evt_q3", Kind: event.ModelRequested, Time: now, Session: taken.Job.Session,
		Run: taken.Job.Turn, Exchange: "x-run-4", Vendor: "anthropic"})
	if code := send(t, again, a.Token, "POST", att+"/record", RecordBatch{Number: 1, Events: []json.RawMessage{notProbe}}, nil); code != 400 {
		t.Fatalf("a call event of no turn that is not a probe: %d, want 400", code)
	}
}
