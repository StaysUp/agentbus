package queue

import (
	"encoding/json"
	"slices"
	"testing"
	"time"

	"github.com/staysup/agentbus/agentrow"
	"github.com/staysup/agentbus/harness"
	"github.com/staysup/agentbus/policy"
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

// The homes to make ahead are those of saved agents with login home whose key is
// live: none for one on a key or on the machine's login, one saved before 0.7.8,
// one removed, or one whose key ended with the key above it.
func TestWantedHomes(t *testing.T) {
	q := keysQueue(t)
	maker := madeKey(t, q, "maker", "", policy.Spec{})
	add := func(id, login string, c agentrow.Change) {
		t.Helper()
		c.Keys = []string{id}
		if _, err := q.AddAgent(id, json.RawMessage(`{"id":"`+id+`","harness":"codex","home":"agent","login":"`+login+`"}`), policy.Spec{}, c); err != nil {
			t.Fatal(err)
		}
	}
	add("a_home", "home", agentrow.Change{})
	add("a_key", "none", agentrow.Change{})
	add("a_machine", "machine", agentrow.Change{})
	add("a_before", "", agentrow.Change{})
	add("a_removed", "home", agentrow.Change{})
	add("a_ended", "home", agentrow.Change{Asker: byRef(maker.ID)})
	wanted := func() (int64, []string) {
		t.Helper()
		mark, homes, err := q.WantedHomes(DefaultTeam, 0)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, h := range homes {
			out = append(out, string(h.Agent))
		}
		return mark, out
	}
	before, got := wanted()
	if !slices.Equal(got, []string{"a_home", "a_removed", "a_ended"}) {
		t.Fatalf("wanted %q", got)
	}
	if err := q.RemoveAgent("a_removed", agentrow.Change{Keys: []string{"a_removed"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := q.RevokeKey(DefaultTeam, maker.ID); err != nil {
		t.Fatal(err)
	}
	mark, got := wanted()
	if !slices.Equal(got, []string{"a_home"}) || mark == before {
		t.Errorf("wanted %q at %d (was %d), want a_home alone at a new mark", got, mark, before)
	}
	if _, homes, err := q.WantedHomes(DefaultTeam, mark); err != nil || homes != nil {
		t.Errorf("with nothing changed: %v %v", homes, err)
	}
}
