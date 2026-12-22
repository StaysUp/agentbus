//go:build integration

package main

// One report of a runner's CLIs, one runner.reported on control's record,
// across two processes: a real agentbus server and a real agentbus runner.

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/store"
)

// A probe's rows reach control once, and the record says so once, whichever
// of the runner's beats carries them. Found 2026-12-20 in review: a wall
// beat that came after a probe's rows were the runner's own, and before the
// probe loop's beat, sent the rows unprobed (one runner.reported, reported_at
// still absent), and the probe loop's beat then stamped the same generation
// reported (a second runner.reported). The hold (AGENTBUS_TEST_PROBE_HOLD)
// opens that moment, and the short interval makes the wall loop beat in it.
func TestXProcOneReportOneEvent(t *testing.T) {
	t.Parallel()
	x := startServerEnv(t, []string{"AGENTBUS_TEST_PROBE_MS=1000"})
	hold := filepath.Join(t.TempDir(), "release")
	x.setAgentEnv("ABTEST_FAKE_AUTH_EXIT=0", "AGENTBUS_TEST_PROBE_HOLD="+hold)
	x.startRunner(x.base, "once")

	// The first probe's rows reach control while its beat is held: another
	// beat carried them.
	var r xRunner
	waitFor(t, "the probe's rows on control while its beat is held", func() bool {
		var ok bool
		r, ok = x.runnerNamed("once")
		return ok && len(r.Harnesses) > 0
	})
	if r.ReportedAt == nil {
		t.Errorf("control holds the probe's rows with no reported_at: %+v", r)
	}

	// Let the probe loop go on. Once a later probe has stamped the report,
	// the held beat's answer came before it.
	if err := os.WriteFile(hold, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	var first time.Time
	waitFor(t, "the report stamped after the hold", func() bool {
		r, _ = x.runnerNamed("once")
		return r.ReportedAt != nil
	})
	first = *r.ReportedAt
	waitFor(t, "a later probe's stamp", func() bool {
		r, _ = x.runnerNamed("once")
		return r.ReportedAt.After(first)
	})

	// Every probe read the same rows, so the record holds the one report.
	x.whileStopped(func() {
		st, err := store.Open(filepath.Join(x.serverHome, "events.db"))
		if err != nil {
			t.Fatal(err)
		}
		defer st.Close()
		recs, err := st.After(0, store.Filter{Only: true, Kinds: []string{string(event.RunnerReported)}}, 100)
		if err != nil {
			t.Fatal(err)
		}
		n := 0
		for _, rec := range recs {
			var e event.Event
			if json.Unmarshal(rec.Data, &e) == nil && e.Runner == r.ID {
				n++
			}
		}
		if n != 1 {
			t.Errorf("control recorded runner.reported %d times for one report of %s, want once", n, r.ID)
		}
	})
}
