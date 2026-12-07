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
	q, err := queue.Open(filepath.Join(t.TempDir(), "jobs.db"), nil)
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(filepath.Join(t.TempDir(), "events.db"))
	if err != nil {
		t.Fatal(err)
	}
	s, err := New(Config{Queue: q, Token: mainTok, EnrollToken: enrollTok, MaxWait: 200 * time.Millisecond, Record: st})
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
