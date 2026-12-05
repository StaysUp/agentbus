package jobs

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/gateway"
	"github.com/staysup/agentbus/ids"
	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/store"
)

// A turn that fails because its model's vendor could not be reached is
// continued, not ended for good (queue/retry.go; the outage of 2026-12-03,
// turns t_ae182954813f7d94, t_e9c43f14edea93c5 and t_ef80c84dea79a705).

type retryEnv struct {
	q  *queue.Queue
	st *store.Store
	r  queue.Runner
}

func newRetryEnv(t *testing.T) *retryEnv {
	t.Helper()
	q, err := queue.Open(filepath.Join(t.TempDir(), "jobs.db"), nil)
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(filepath.Join(t.TempDir(), "events.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { q.Close(); st.Close() })
	q.ReadRetryLimitsWith(func() (queue.Limits, error) { return queue.Limits{}, nil })
	q.ReadCostWith(func([]string) (float64, error) { return 0, nil })
	// Its report names its default turns at once, as every runner's does
	// (protocol 11): control makes up none for a machine that reports none.
	r, err := q.RegisterRunner(queue.DefaultTeam, "r", nil, "hash",
		&queue.Capabilities{Inventory: &queue.Inventory{Turns: queue.Class{Total: 2}, FolderJobs: queue.Class{Total: queue.FolderCapacity}}})
	if err != nil {
		t.Fatal(err)
	}
	return &retryEnv{q: q, st: st, r: r}
}

// call records one model call of turn j: its request, and its reply with
// status and error.
func (e *retryEnv) call(t *testing.T, j queue.Job, n int, status int, msg string) {
	t.Helper()
	x := j.Turn + "-x" + string(rune('0'+n))
	for _, ev := range []event.Event{
		{ID: "evt_rq_" + x, Kind: event.ModelRequested, Session: j.Session, Turn: j.Turn, Exchange: x},
		{ID: "evt_rs_" + x, Kind: event.ModelResponded, Session: j.Session, Turn: j.Turn, Exchange: x, Status: status, Error: msg},
	} {
		if _, err := e.st.AppendOnce(ev); err != nil {
			t.Fatal(err)
		}
	}
}

// run takes the next due job, lets calls record its turn's model calls, and
// ends it with finish f as control's finisher does.
func (e *retryEnv) run(t *testing.T, f queue.Finish, calls func(j queue.Job)) queue.Job {
	t.Helper()
	j, a, ok, _, err := e.q.Take(e.r.ID, time.Minute, queue.LaneInteractive)
	if err == nil && !ok {
		j, a, ok, _, err = e.q.Take(e.r.ID, time.Minute, queue.LaneDelegated)
	}
	if err != nil || !ok {
		t.Fatalf("take: %v %v", ok, err)
	}
	if _, _, err := e.q.Start(e.r.ID, a.ID, a.Number, time.Minute); err != nil {
		t.Fatal(err)
	}
	if calls != nil {
		calls(j)
	}
	// As a runner's finish says where the turn's session runs.
	f.Session, f.Workspace = j.Session, &queue.Workspace{Kind: queue.WorkspaceCopy}
	if _, _, err := e.q.Accept(e.r.ID, a.ID, a.Number, f); err != nil {
		t.Fatal(err)
	}
	got, err := endAccepted(e.st, e.q, queue.AcceptedFinish{Runner: e.r.ID, Attempt: a.ID, Number: a.Number, Job: j, Finish: f})
	if err != nil {
		t.Fatal(err)
	}
	return got
}

// queued is the session's turn jobs that have not ended.
func (e *retryEnv) queued(t *testing.T, session string) []queue.Job {
	t.Helper()
	all, err := e.q.Waiting(queue.DefaultTeam)
	if err != nil {
		t.Fatal(err)
	}
	var out []queue.Job
	for _, j := range all {
		if j.Session == session {
			out = append(out, j)
		}
	}
	return out
}

var agentFailed = queue.Finish{Status: queue.Failed, Reason: queue.ReasonAgent}

// The failed turn ends continued, and the turn that continues it is queued in
// its session in the same write, held back by the policy's first wait, with
// the continue prompt and the same tree.
func TestUnreachedTurnIsContinued(t *testing.T) {
	e := newRetryEnv(t)
	chain := &queue.Chain{Root: "s_root", Depth: 1, By: "t_asker", BySession: "s_root"}
	if _, _, err := e.q.Create(queue.DefaultTeam, queue.KindTurn, "", queue.Spec{Harness: "claude", Prompt: "build it"},
		queue.Links{Chain: chain}); err != nil {
		t.Fatal(err)
	}
	before := time.Now()
	first := e.run(t, agentFailed, func(j queue.Job) {
		e.call(t, j, 1, 200, "")                // work done before the outage
		e.call(t, j, 2, 502, gateway.Unreached) // then the vendor was away
		e.call(t, j, 3, 502, gateway.Unreached) // and stayed away
	})
	if first.State != queue.Failed || first.Reason != queue.ReasonContinued {
		t.Fatalf("the failed turn ended %s (%s), want failed (%s)", first.State, first.Reason, queue.ReasonContinued)
	}
	next := e.queued(t, first.Session)
	if len(next) != 1 {
		t.Fatalf("%d turns queued in the session, want 1 that continues it", len(next))
	}
	n := next[0]
	if r := n.Links.Retry; r == nil || r.Of != first.Turn || r.First != first.Turn || r.Try != 1 {
		t.Fatalf("the next turn's retry link: %+v", n.Links.Retry)
	}
	if n.Spec.Prompt != queue.ContinuePrompt || string(n.Spec.Session) != first.Session || n.Spec.Harness != "claude" {
		t.Fatalf("the next turn's spec: %+v", n.Spec)
	}
	if n.Links.ResultOf != nil || n.Links.Chain == nil || n.Links.Chain.Root != "s_root" || n.Links.Chain.By != "t_asker" {
		t.Fatalf("the next turn's links: %+v", n.Links)
	}
	if n.NotBefore == nil || n.NotBefore.Before(before.Add(queue.DefaultRetry.First)) {
		t.Fatalf("the next turn may start at %v, want after the first wait", n.NotBefore)
	}
	if _, _, ok, _, err := e.q.Take(e.r.ID, time.Minute, queue.LaneInteractive); err != nil || ok {
		t.Fatalf("the next turn was taken before its wait: %v %v", ok, err)
	}
	// turn.ended carries the reason, for a reader of the record.
	if ev, ok, err := e.st.EventByID("", first.Turn, endedID(first.ID)); err != nil || !ok || ev.Error != queue.ReasonContinued {
		t.Fatalf("turn.ended: %+v %v %v", ev, ok, err)
	}
}

// Only a failure whose newest call never reached the vendor is continued: a
// vendor's own error, a call that reached the vendor last, a timed-out or
// stopped turn, a turn with no calls.
func TestOnlyAnUnreachedVendorIsContinued(t *testing.T) {
	cases := []struct {
		name   string
		finish queue.Finish
		calls  [][2]any // status, error, oldest first
	}{
		{"vendor error", agentFailed, [][2]any{{502, "the vendor could not be reached (read)"}}},
		{"vendor 500", agentFailed, [][2]any{{500, ""}}},
		{"reached after an unreached call", agentFailed, [][2]any{{502, gateway.Unreached}, {200, ""}}},
		{"no calls", agentFailed, nil},
		{"timed out", queue.Finish{Status: queue.Failed, Reason: queue.ReasonTimeout}, [][2]any{{502, gateway.Unreached}}},
		{"stopped", queue.Finish{Status: queue.Cancelled}, [][2]any{{502, gateway.Unreached}}},
		{"finished", queue.Finish{Status: queue.Finished}, [][2]any{{502, gateway.Unreached}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := newRetryEnv(t)
			if _, _, err := e.q.Create(queue.DefaultTeam, queue.KindTurn, "", queue.Spec{Harness: "claude", Prompt: "x"}, queue.Links{}); err != nil {
				t.Fatal(err)
			}
			got := e.run(t, tc.finish, func(j queue.Job) {
				for i, c := range tc.calls {
					e.call(t, j, i, c[0].(int), c[1].(string))
				}
			})
			if got.Reason == queue.ReasonContinued || got.Reason == queue.ReasonUnreachable {
				t.Fatalf("ended with reason %s", got.Reason)
			}
			if q := e.queued(t, got.Session); len(q) != 0 {
				t.Fatalf("%d turns queued after it, want none", len(q))
			}
		})
	}
}

// Each try waits longer, and after the policy's tries the turn ends failed
// for good, saying so in the result its asker hears.
func TestUnreachedTriesEndAtTheLimit(t *testing.T) {
	e := newRetryEnv(t)
	e.q.SetRetry(queue.RetryPolicy{First: time.Nanosecond, Most: 4 * time.Nanosecond, Tries: 3})
	if _, _, err := e.q.Create(queue.DefaultTeam, queue.KindTurn, "", queue.Spec{Harness: "claude", Prompt: "x"}, queue.Links{}); err != nil {
		t.Fatal(err)
	}
	unreached := func(j queue.Job) { e.call(t, j, 1, 502, gateway.Unreached) }
	var first string
	for try := 0; try <= 3; try++ {
		got := e.run(t, agentFailed, unreached)
		if try == 0 {
			first = got.Turn
		} else if r := got.Links.Retry; r == nil || r.Try != try || r.First != first {
			t.Fatalf("try %d's link: %+v", try, got.Links.Retry)
		}
		want := queue.ReasonContinued
		if try == 3 {
			want = queue.ReasonUnreachable
		}
		if got.Reason != want {
			t.Fatalf("try %d ended %s, want %s", try, got.Reason, want)
		}
		if try == 3 {
			if q := e.queued(t, got.Session); len(q) != 0 {
				t.Fatalf("%d turns queued past the limit", len(q))
			}
			p := queue.ResultPrompt(got, nil, "", nil)
			if !strings.Contains(p, "could not be reached") || !strings.Contains(p, "continued this work 3 times") || !strings.Contains(p, first) {
				t.Fatalf("the result at the limit does not say so:\n%s", p)
			}
		}
	}
}

// Asked work is continued only within its tree's cost cap, read from the
// policy then (Codex review t_46bf58671145ab4b, P1: a tree that had spent $5
// against a $1 cap got a retry).
func TestUnreachedAskedWorkHeldToTheCostCap(t *testing.T) {
	for _, tc := range []struct {
		name  string
		cap   float64
		spent float64
		want  string
	}{
		{"under the cap", 1, 0.5, queue.ReasonContinued},
		{"cap reached", 1, 5, queue.ReasonUnreachable},
		{"cap off", 0, 5, queue.ReasonContinued},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newRetryEnv(t)
			e.q.ReadRetryLimitsWith(func() (queue.Limits, error) { return queue.Limits{MaxCostUSD: tc.cap}, nil })
			e.q.ReadCostWith(func([]string) (float64, error) { return tc.spent, nil })
			chain := &queue.Chain{Root: "s_root", Depth: 1, By: "t_asker", BySession: "s_root"}
			if _, _, err := e.q.Create(queue.DefaultTeam, queue.KindTurn, "", queue.Spec{Harness: "claude", Prompt: "x"},
				queue.Links{Chain: chain}); err != nil {
				t.Fatal(err)
			}
			got := e.run(t, agentFailed, func(j queue.Job) { e.call(t, j, 1, 502, gateway.Unreached) })
			if got.Reason != tc.want {
				t.Fatalf("ended %s, want %s", got.Reason, tc.want)
			}
		})
	}
}

// A retry of a delivered result keeps the result's lane: delegated work stays
// delegated (Codex review t_46bf58671145ab4b, P2: it became interactive work,
// which no concurrency cap binds).
func TestUnreachedRetryOfDeliveredResultStaysDelegated(t *testing.T) {
	e := newRetryEnv(t)
	// A session an agent started: its first turn is asked work, in another
	// tree than the session.
	chain := &queue.Chain{Root: "s_root", Depth: 1, By: "t_asker", BySession: "s_root"}
	first, _, err := e.q.Create(queue.DefaultTeam, queue.KindTurn, "", queue.Spec{Harness: "claude", Prompt: "x"}, queue.Links{Chain: chain})
	if err != nil {
		t.Fatal(err)
	}
	e.run(t, queue.Finish{Status: queue.Finished}, nil)
	// A result the main token's on delivers into it, in the session's own
	// tree (deliverResult): delegated, with no By.
	res, _, err := e.q.Create(queue.DefaultTeam, queue.KindTurn, "", queue.Spec{Harness: "claude", Prompt: "the result",
		Session: ids.SessionID(first.Session)}, queue.Links{Chain: &queue.Chain{Root: "s_root", Depth: 1},
		ResultOf: &queue.ResultOf{Job: "job_x", Kind: queue.KindTurn, Turn: "t_x"}})
	if err != nil {
		t.Fatal(err)
	}
	if d, err := e.q.JobDelegated(queue.DefaultTeam, res.ID); err != nil || !d {
		t.Fatalf("the delivered result is delegated: %v %v; want true", d, err)
	}
	got := e.run(t, agentFailed, func(j queue.Job) { e.call(t, j, 1, 502, gateway.Unreached) })
	if got.Reason != queue.ReasonContinued {
		t.Fatalf("ended %s", got.Reason)
	}
	next := e.queued(t, first.Session)
	if len(next) != 1 {
		t.Fatalf("%d queued", len(next))
	}
	if d, err := e.q.JobDelegated(queue.DefaultTeam, next[0].ID); err != nil || !d {
		t.Fatalf("the retry is delegated: %v %v; want true", d, err)
	}
}
