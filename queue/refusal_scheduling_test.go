package queue

import "testing"

// Scheduling must never enter the reporter, even when both checks run in one
// tick. This regression compiles on the prior synchronous publisher as well.
func TestSchedulingNeverPublishesRefusalNotices(t *testing.T) {
	for _, mode := range []string{"once", OnReportEvery, OnReportDone} {
		t.Run(mode, func(t *testing.T) {
			x, schedule := refusalRig(t, mode)
			calls := 0
			x.q.ReportRefusedWith(func(Refusal) error { calls++; return nil })
			for range 2 {
				if n, err := schedule(func(Spec) (Spec, string) { return Spec{}, "agent removed" }); n != 0 || err != nil {
					t.Fatalf("schedule: %d %v", n, err)
				}
				if _, err := x.q.FireOns(DefaultTeam, nil, nil, nil, nil); err != nil {
					t.Fatal(err)
				}
				if _, err := x.q.FireWatchOns(DefaultTeam, nil, nil, nil, nil); err != nil {
					t.Fatal(err)
				}
			}
			if calls != 0 {
				t.Fatalf("scheduling called the notice publisher %d times", calls)
			}
			var pending int
			if err := x.q.db.QueryRow(`SELECT COUNT(*) FROM on_fires WHERE refusal IS NOT NULL`).Scan(&pending); err != nil {
				t.Fatal(err)
			}
			if pending != 1 || len(x.heard()) != 0 {
				t.Fatalf("pending=%d delivered=%d, want one notice and no delivery", pending, len(x.heard()))
			}
		})
	}
}
