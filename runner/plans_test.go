package runner

import (
	"strings"
	"testing"
	"time"

	"github.com/staysup/agentbus/harness"
)

// A plan reading keeps its ReadAt while it says the same and is less than
// harness.PlanRefresh old, so the report does not change; it gets a new one
// when it changes or that time passes.
func TestStampPlans(t *testing.T) {
	t0 := time.Date(2026, 12, 7, 9, 0, 0, 0, time.UTC)
	probe := func(used float64) []harness.Report {
		return []harness.Report{{Name: "agy", Installed: true, Login: harness.LoginYes, Plan: []harness.PlanReading{{Window: "gemini-weekly", UsedPercent: used}}}}
	}
	hs := probe(5)
	last := stampPlans(hs, nil, t0)
	if !hs[0].Plan[0].ReadAt.Equal(t0) {
		t.Fatalf("first: %+v", hs[0].Plan[0])
	}
	hs = probe(5)
	last = stampPlans(hs, last, t0.Add(time.Minute))
	if !hs[0].Plan[0].ReadAt.Equal(t0) {
		t.Fatalf("same within the refresh: %+v", hs[0].Plan[0])
	}
	hs = probe(6)
	last = stampPlans(hs, last, t0.Add(2*time.Minute))
	if !hs[0].Plan[0].ReadAt.Equal(t0.Add(2 * time.Minute)) {
		t.Fatalf("changed: %+v", hs[0].Plan[0])
	}
	hs = probe(6)
	stampPlans(hs, last, t0.Add(2*time.Minute+harness.PlanRefresh))
	if !hs[0].Plan[0].ReadAt.Equal(t0.Add(2*time.Minute + harness.PlanRefresh)) {
		t.Fatalf("refreshed: %+v", hs[0].Plan[0])
	}

	// A probe that read no plan forgets nothing.
	hs = probe(7)
	last = stampPlans(hs, nil, t0)
	last = stampPlans([]harness.Report{{Name: "agy", Installed: true}}, last, t0.Add(time.Minute))
	hs = probe(7)
	stampPlans(hs, last, t0.Add(2*time.Minute))
	if !hs[0].Plan[0].ReadAt.Equal(t0) {
		t.Fatalf("after an empty probe: %+v", hs[0].Plan[0])
	}
}

// A reading of another account on the same harness and window gets a ReadAt
// of its own, even when it says the same as the last account's: across a
// probe that read no plan (logged out, then in as the other account), and
// with no such probe between. Found in review of #308 (2026-12-08).
func TestStampPlansAccountSwitch(t *testing.T) {
	t0 := time.Date(2026, 12, 7, 9, 0, 0, 0, time.UTC)
	a, b := strings.Repeat("a", 64), strings.Repeat("b", 64)
	probe := func(account string) []harness.Report {
		return []harness.Report{{Name: "agy", Installed: true, Login: harness.LoginYes, Account: account,
			Plan: []harness.PlanReading{{Window: "gemini-weekly", UsedPercent: 0}}}}
	}

	// Account a reads at 09:00, a probe at 09:01 reads no plan (logged
	// out), account b reads the same at 09:02.
	last := stampPlans(probe(a), nil, t0)
	last = stampPlans([]harness.Report{{Name: "agy", Installed: true}}, last, t0.Add(time.Minute))
	hs := probe(b)
	last = stampPlans(hs, last, t0.Add(2*time.Minute))
	if !hs[0].Plan[0].ReadAt.Equal(t0.Add(2 * time.Minute)) {
		t.Fatalf("b after an empty probe: %+v", hs[0].Plan[0])
	}
	// Each account keeps its own: b's next same reading keeps b's ReadAt.
	hs = probe(b)
	stampPlans(hs, last, t0.Add(3*time.Minute))
	if !hs[0].Plan[0].ReadAt.Equal(t0.Add(2 * time.Minute)) {
		t.Fatalf("b again: %+v", hs[0].Plan[0])
	}

	// Account a reads at 09:00, account b the same at 09:01, with no probe
	// between.
	last = stampPlans(probe(a), nil, t0)
	hs = probe(b)
	stampPlans(hs, last, t0.Add(time.Minute))
	if !hs[0].Plan[0].ReadAt.Equal(t0.Add(time.Minute)) {
		t.Fatalf("b right after a: %+v", hs[0].Plan[0])
	}
}
