package jobs

import (
	"encoding/json"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/harness"
	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/store"
)

// The plan usage a runner's probe read from agy usage, on its report, is
// recorded by control as a plan.usage of the runner: under the vendor the
// gateway records agy's calls under, with no session, turn or account. The
// same reading sent again (a resent report, or one every ReportEvery
// intervals) adds nothing; a new ReadAt adds one. A row that may not carry
// readings refuses the report, and records nothing.
func TestReportPlanRecorded(t *testing.T) {
	q, err := queue.Open(filepath.Join(t.TempDir(), "jobs.db"), nil, "own_0123456789abcdef")
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(filepath.Join(t.TempDir(), "events.db"))
	if err != nil {
		t.Fatal(err)
	}
	s, err := New(Config{Queue: q, TurnKeys: TurnKeysOf(mainTok), EnrollToken: enrollTok, MaxWait: 200 * time.Millisecond, Record: st})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(s)
	t.Cleanup(func() { srv.Close(); q.Close(); st.Close() })
	e := enroll(t, srv, 1)

	t0 := time.Date(2026, 12, 7, 9, 0, 0, 0, time.UTC)
	reset := time.Date(2026, 12, 13, 22, 51, 26, 0, time.UTC)
	beat := func(gen int64, login harness.LoginState, at time.Time) int {
		row := harness.Report{Name: "agy", Installed: true, Login: login,
			Plan: []harness.PlanReading{{Window: "gemini-weekly", WindowMinutes: 10080, UsedPercent: 5, ResetsAt: &reset, ReadAt: at}}}
		body, _ := json.Marshal(RunnerBeat{Protocol: ProtocolVersion, Capacity: 1, Probed: true, Generation: gen,
			Capabilities: &queue.Capabilities{OS: "linux", Connector: testConnector, CLIs: []harness.Report{row}}})
		code, _ := raw(t, srv.URL, e.Token, "/api/v0/runner/heartbeat", string(body))
		return code
	}
	count := func() int {
		recs, err := st.After(0, store.Filter{Session: "", Only: true, Kinds: []string{string(event.PlanUsage)}}, 100)
		if err != nil {
			t.Fatal(err)
		}
		return len(recs)
	}
	if code := beat(1, harness.LoginNo, t0); code != 400 || count() != 0 {
		t.Fatalf("readings on a row not logged in: %d, %d recorded", code, count())
	}
	if code := beat(1, harness.LoginYes, t0); code != 200 {
		t.Fatalf("report: %d", code)
	}
	if code := beat(2, harness.LoginYes, t0); code != 200 || count() != 1 {
		t.Fatalf("the same reading again: %d, %d recorded", code, count())
	}
	plans, err := st.PlanUsage()
	if err != nil || len(plans) != 1 {
		t.Fatalf("plan usage: %+v %v", plans, err)
	}
	got := plans[0]
	p := got.Plan
	if got.Vendor != "gemini" || got.Session != "" || got.Turn != "" || !got.Time.Equal(t0) || p.Subscription != "agy" || p.Runner != e.Runner.ID ||
		p.Account != "" || p.Window != "gemini-weekly" || p.WindowMinutes != 10080 || p.UsedPercent != 5 || p.ResetsAt == nil || !p.ResetsAt.Equal(reset) {
		t.Fatalf("recorded: %+v %+v", got, p)
	}
	if code := beat(3, harness.LoginYes, t0.Add(harness.PlanRefresh)); code != 200 || count() != 2 {
		t.Fatalf("a new stamp: %d, %d recorded", code, count())
	}
}

// orderRecord is the record, noting for each plan.usage whether the queue
// already held the runner's report as reported when it was written.
type orderRecord struct {
	*store.Store
	q      *queue.Queue
	runner string
	late   int
}

func (o *orderRecord) AppendOnce(e event.Event) (bool, error) {
	if e.Kind == event.PlanUsage {
		if rn, err := o.q.GetRunner(queue.DefaultTeam, o.runner); err == nil && !rn.Reported.IsZero() {
			o.late++
		}
	}
	return o.Store.AppendOnce(e)
}

// A report's plan readings are in the record before the report is readable
// (reported_at): a client that reads the report then reads its plan usage
// (the 0.6.14 gate read none). A stale report records nothing.
func TestReportPlanRecordedFirst(t *testing.T) {
	q, err := queue.Open(filepath.Join(t.TempDir(), "jobs.db"), nil, "own_0123456789abcdef")
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(filepath.Join(t.TempDir(), "events.db"))
	if err != nil {
		t.Fatal(err)
	}
	rec := &orderRecord{Store: st, q: q}
	s, err := New(Config{Queue: q, TurnKeys: TurnKeysOf(mainTok), EnrollToken: enrollTok, MaxWait: 200 * time.Millisecond, Record: rec})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(s)
	t.Cleanup(func() { srv.Close(); q.Close(); st.Close() })
	e := enroll(t, srv, 1)
	rec.runner = e.Runner.ID

	t0 := time.Date(2026, 12, 7, 9, 0, 0, 0, time.UTC)
	beat := func(gen int64, at time.Time) int {
		row := harness.Report{Name: "agy", Installed: true, Login: harness.LoginYes,
			Plan: []harness.PlanReading{{Window: "gemini-weekly", WindowMinutes: 10080, UsedPercent: 5, ReadAt: at}}}
		body, _ := json.Marshal(RunnerBeat{Protocol: ProtocolVersion, Probed: true, Generation: gen,
			Capabilities: &queue.Capabilities{OS: "linux", Connector: testConnector, CLIs: []harness.Report{row}}})
		code, _ := raw(t, srv.URL, e.Token, "/api/v0/runner/heartbeat", string(body))
		return code
	}
	if code := beat(1, t0); code != 200 {
		t.Fatalf("report: %d", code)
	}
	if rec.late != 0 {
		t.Fatal("the plan reading was recorded after the report was readable")
	}
	plans, err := st.PlanUsage()
	if err != nil || len(plans) != 1 {
		t.Fatalf("plan usage: %+v %v", plans, err)
	}
	// A report older than the one held: 409, and its reading not recorded.
	if code := beat(1, t0.Add(harness.PlanRefresh)); code != 409 {
		t.Fatalf("a stale report: %d", code)
	}
	if plans, _ := st.PlanUsage(); len(plans) != 1 || !plans[0].Time.Equal(t0) {
		t.Fatalf("a stale report's reading was recorded: %+v", plans)
	}
}
