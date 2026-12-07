package runner

import (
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
