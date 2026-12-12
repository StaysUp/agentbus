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

// A harness that names no account (agy, codex) keys every account the same,
// so only the logged-out probe between two logins tells them apart.
func TestStampPlansLogoutNoAccount(t *testing.T) {
	t0 := time.Date(2026, 12, 7, 9, 0, 0, 0, time.UTC)
	for _, name := range []string{"agy", "codex"} {
		probe := func() []harness.Report {
			return []harness.Report{{Name: name, Installed: true, Login: harness.LoginYes,
				Plan: []harness.PlanReading{{Window: "weekly", UsedPercent: 0}}}}
		}
		// One account reads at 09:00, a probe at 09:01 says logged out,
		// another account reads the same at 09:02.
		last := stampPlans(probe(), nil, t0)
		last = stampPlans([]harness.Report{{Name: name, Installed: true, Login: harness.LoginNo}}, last, t0.Add(time.Minute))
		if len(last) != 0 {
			t.Fatalf("%s: a logged-out probe kept %+v", name, last)
		}
		hs := probe()
		stampPlans(hs, last, t0.Add(2*time.Minute))
		if !hs[0].Plan[0].ReadAt.Equal(t0.Add(2 * time.Minute)) {
			t.Fatalf("%s: second account after a logout: %+v", name, hs[0].Plan[0])
		}
	}

	// A logout of one harness forgets nothing of another.
	both := []harness.Report{
		{Name: "agy", Installed: true, Login: harness.LoginYes, Plan: []harness.PlanReading{{Window: "weekly"}}},
		{Name: "codex", Installed: true, Login: harness.LoginYes, Plan: []harness.PlanReading{{Window: "weekly"}}},
	}
	last := stampPlans(both, nil, t0)
	last = stampPlans([]harness.Report{
		{Name: "agy", Installed: true, Login: harness.LoginNo},
		{Name: "codex", Installed: true, Login: harness.LoginYes},
	}, last, t0.Add(time.Minute))
	if _, ok := last[planKey{Harness: "codex", Window: "weekly"}]; !ok || len(last) != 1 {
		t.Fatalf("agy logged out, codex kept: %+v", last)
	}
}

// A status read that failed or timed out says unknown, not logged out: the
// fix for #305 holds, and the readings are carried over it.
func TestStampPlansUnknownKeeps(t *testing.T) {
	t0 := time.Date(2026, 12, 7, 9, 0, 0, 0, time.UTC)
	probe := func() []harness.Report {
		return []harness.Report{{Name: "agy", Installed: true, Login: harness.LoginYes,
			Plan: []harness.PlanReading{{Window: "weekly", UsedPercent: 12}}}}
	}
	last := stampPlans(probe(), nil, t0)
	last = stampPlans([]harness.Report{{Name: "agy", Installed: true, Login: harness.LoginUnknown}}, last, t0.Add(time.Minute))
	hs := probe()
	stampPlans(hs, last, t0.Add(2*time.Minute))
	if !hs[0].Plan[0].ReadAt.Equal(t0) {
		t.Fatalf("after an unknown probe: %+v", hs[0].Plan[0])
	}
}
