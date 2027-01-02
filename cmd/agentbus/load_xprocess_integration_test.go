//go:build integration

package main

import (
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/store"
)

// A separate runner process measures its machine, and GET
// /api/v0/runners/{id} says so. Its later loads take the first one's place,
// each in a newer report, and the record gains nothing of them: one
// runner.reported, for the runner's first report.
func TestXProcRunnerLoad(t *testing.T) {
	t.Parallel()
	x := startServerEnv(t, []string{"AGENTBUS_TEST_PROBE_MS=1000"})
	x.setAgentEnv("ABTEST_FAKE_AUTH_EXIT=0")
	x.startRunner(x.base, "loaded")
	var id string
	waitFor(t, "the runner's report", func() bool {
		r, ok := x.runnerNamed("loaded")
		id = r.ID
		return ok && r.ReportedAt != nil
	})
	type loaded struct {
		Generation int64             `json:"generation"`
		Load       *queue.LoadReport `json:"load"`
	}
	read := func() (v loaded) {
		t.Helper()
		if code, b := x.get("/api/v0/runners/" + id); code != 200 || json.Unmarshal(b, &v) != nil {
			t.Fatalf("GET the runner: %d %s", code, b)
		}
		return v
	}
	// The first report may have no CPU share: macOS moves its counter about once a
	// second, and two readings with no tick between them give none.
	var first loaded
	waitFor(t, "a report with a CPU share", func() bool {
		first = read()
		return first.Load != nil && first.Load.CPUUtilization != nil
	})
	l := first.Load
	if l == nil || l.Scope == "" || l.MemoryLimit == nil || l.MemoryAvailable == nil || *l.MemoryAvailable > *l.MemoryLimit {
		t.Fatalf("the machine's load: %+v, want its memory", l)
	}
	// Two later reports, each with another load.
	last := first
	for range 2 {
		was := last
		waitFor(t, "a report with another load", func() bool {
			last = read()
			return last.Generation > was.Generation && last.Load != nil && (*last.Load.MemoryAvailable != *was.Load.MemoryAvailable ||
				last.Load.CPUUtilization != nil && *last.Load.CPUUtilization != *was.Load.CPUUtilization)
		})
	}
	x.whileStopped(func() {
		st, err := store.Open(filepath.Join(x.serverHome, "events.db"))
		if err != nil {
			t.Fatal(err)
		}
		defer st.Close()
		recs, err := st.After(0, store.Filter{}, 1000)
		if err != nil {
			t.Fatal(err)
		}
		kinds := map[event.Kind]int{}
		for _, rec := range recs {
			var e event.Event
			if json.Unmarshal(rec.Data, &e) == nil && e.Runner == id {
				kinds[e.Kind]++
			}
		}
		if kinds[event.RunnerReported] != 1 {
			t.Errorf("the record of %s: %v, want one runner.reported", id, kinds)
		}
		delete(kinds, event.RunnerReported)
		delete(kinds, event.RunnerEnrolled)
		if len(kinds) != 0 {
			t.Errorf("the record of %s holds more than its joining and its first report: %v", id, kinds)
		}
	})
}
