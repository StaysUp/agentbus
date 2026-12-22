package queue

import (
	"testing"
	"time"

	"github.com/staysup/agentbus/harness"
)

// P3 (2026-12-21): an agent home's login row has its own age: the last beat
// that carried a probe of the runner's homes (Beat.HomesProbed), by control's
// clock. A CLI probe's beat never makes it fresh: with CLI probes coming
// every interval and no probe of homes, the row reads unknown, not reported
// at first and stale once StaleAfter intervals pass after the last.
func TestHomeLoginHasItsOwnAge(t *testing.T) {
	q, c := open(t)
	r := capsRunner(t, q, nil, nil)
	every := 10 * time.Second
	logins := []HomeLogin{{Agent: "a_0123456789abcdef", Harness: "claude", Login: harness.LoginYes, Own: true}}
	beat := func(gen int64, rep *Capabilities, homes bool) {
		t.Helper()
		if _, err := q.RunnerBeat(r.ID, Beat{Generation: gen, ProbeEvery: every, Probed: true, HomesProbed: homes, Report: rep}); err != nil {
			t.Fatal(err)
		}
	}
	read := func() (HomeLogin, string) {
		t.Helper()
		got, err := q.GetRunner(DefaultTeam, r.ID)
		if err != nil {
			t.Fatal(err)
		}
		row, ok := got.HomeLogin("a_0123456789abcdef", "claude", c.now())
		if !ok {
			t.Fatal("the report names no such row")
		}
		reason, _ := got.HomesState(c.now())
		return row, reason
	}
	// A report with the row, carried by a CLI probe's beat only.
	beat(1, &Capabilities{OS: "linux", CLIs: []harness.Report{row("claude", harness.LoginNo)}, Logins: logins}, false)
	if got, why := read(); got.Login != harness.LoginUnknown || why != ReasonNotReported || !got.Own {
		t.Fatalf("with no probe of homes: %+v %s", got, why)
	}
	// The probe of homes arrives: fresh.
	beat(1, nil, true)
	if got, why := read(); got.Login != harness.LoginYes || why != "" {
		t.Fatalf("after a probe of homes: %+v %s", got, why)
	}
	// CLI probes keep coming every interval, homes probes stop: stale after
	// StaleAfter intervals, though the CLI rows stay fresh.
	for range StaleAfter + 1 {
		c.add(every)
		beat(1, nil, false)
	}
	got, why := read()
	if got.Login != harness.LoginUnknown || why != ReasonStale {
		t.Fatalf("CLI probes only, for %d intervals: %+v %s", StaleAfter+1, got, why)
	}
	rn, _ := q.GetRunner(DefaultTeam, r.ID)
	if rd := rn.ReadCLI("claude", c.now()); rd.Reason != "" {
		t.Fatalf("the CLI rows went stale too: %+v", rd)
	}
	// A refused (older protocol) runner reads unknown whatever it said.
	beat(1, nil, true)
	if err := q.RunnerRefused(r.ID, 16); err != nil {
		t.Fatal(err)
	}
	if got, why := read(); got.Login != harness.LoginUnknown || why != ReasonOlderAgentBus {
		t.Fatalf("a refused runner: %+v %s", got, why)
	}
}
