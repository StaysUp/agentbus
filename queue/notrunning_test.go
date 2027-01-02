package queue

import (
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/staysup/agentbus/event"
)

// A machine that joined and never ran is told apart from one that ran and went
// away, in its row, in what a person reads and in the record: only the second is
// told gone.
func TestAMachineThatJoinedAndNeverRan(t *testing.T) {
	const machine, url = "con_00000000000000ab", "https://bus.example.invalid"
	q, c := open(t)
	m := &machineTold{t: t}
	rn, err := q.Join(DefaultTeam, Join{Name: "mac", TokenHash: "hash", Caps: Capabilities{Machine: machine, OS: "darwin"}, Server: url})
	if err != nil {
		t.Fatal(err)
	}
	says := func(when, want string, never bool) {
		t.Helper()
		r, err := q.Machine(DefaultTeam, machine)
		if err != nil {
			t.Fatal(err)
		}
		if got := r.NotRunning(c.now()); got != want || r.Never(c.now()) != never {
			t.Errorf("%s: never %v, %q\nwant %v, %q", when, r.Never(c.now()), got, never, want)
		}
		if seen, err := q.MachineSeen(DefaultTeam, machine); err != nil || seen != (want == "") {
			t.Errorf("%s: seen %v, %v", when, seen, err)
		}
	}
	const joined = "mac has joined, but its runner is not running. Run on it: `agentbus runner -server " + url + "`." + ownFolder
	says("just joined", joined, true)
	c.add(2 * time.Minute)
	if gone, err := q.MarkGone(); err != nil || len(gone) != 0 {
		t.Errorf("a machine that never ran went away: %v, %v", gone, err)
	}
	says("two minutes on", joined, true)
	if err := q.RunnerSeen(rn.ID); err != nil {
		t.Fatal(err)
	}
	says("it runs", "", false)
	c.add(2 * time.Minute)
	if _, err := q.MarkGone(); err != nil {
		t.Fatal(err)
	}
	says("it stopped", "mac was connected and went away: its runner has stopped, or cannot reach control. Run on it: `agentbus runner -server "+url+"`."+ownFolder, false)
	m.settle(q)
	if got, want := m.of(machine), []string{"enrolled " + machine, "gone " + machine}; !slices.Equal(got, want) {
		t.Errorf("the record: %q, want %q", got, want)
	}
}

// A machine that joined 0.8.0 and never ran has the time it joined in seen. It
// reads the same.
func TestAnOlderRowThatNeverRan(t *testing.T) {
	q, c := open(t)
	rn := joinAs(t, q, &Capabilities{Machine: macID})
	if _, err := q.db.Exec(`UPDATE runners SET seen = created WHERE id = ?`, rn.ID); err != nil {
		t.Fatal(err)
	}
	c.add(2 * time.Minute)
	r, err := q.Machine(DefaultTeam, macID)
	if want := "again has joined, but its runner is not running. Run agentbus runner on it, with -server and control's address." + ownFolder; err != nil || r.NotRunning(c.now()) != want {
		t.Errorf("%q, %v, want %q", r.NotRunning(c.now()), err, want)
	}
}

// A connected machine that joins again and then never runs is still told gone,
// once: it was there.
func TestAMachineThatJoinsAgainAndStopsIsToldGone(t *testing.T) {
	q, c := open(t)
	m := &machineTold{t: t}
	if _, err := q.RegisterRunner(DefaultTeam, "box", nil, "hash-old", &Capabilities{Machine: macID}); err != nil {
		t.Fatal(err)
	}
	joinAs(t, q, &Capabilities{Machine: macID})
	c.add(2 * time.Minute)
	for range 2 {
		if _, err := q.MarkGone(); err != nil {
			t.Fatal(err)
		}
		m.settle(q)
	}
	if got, want := m.of(macID), []string{"enrolled " + macID, "gone " + macID}; !slices.Equal(got, want) {
		t.Errorf("the record: %q, want %q", got, want)
	}
}

// The address goes into a command a person copies to a shell.
func TestServerOK(t *testing.T) {
	for s, want := range map[string]bool{
		"https://bus.example.invalid": true, "http://10.0.0.2:8787": true, "http://[::1]:8787": true, "https://bus.example.invalid/a": true,
		"": false, "bus.example.invalid": false, "ftp://bus": false, "https://u:p@bus": false, "https://bus?x=1": false,
		"https://bus/`id`": false, "https://bus/$(id)": false, "https://bus;id": false, "https://bus id": false, "https://bus\nid": false, "https://:80": false,
	} {
		if ServerOK(s) != want {
			t.Errorf("%q: %v", s, !want)
		}
	}
}

// What a person is told to run is the command alone in backticks, which a screen copies,
// and after it what to do where the runner folder was chosen by hand. That holds for a
// long name and address too, in fewer words of why, and no sentence is over its length.
func TestTheCommandToRunStandsAloneAndSaysWhatItLeavesOut(t *testing.T) {
	t.Parallel()
	command := regexp.MustCompile("`[^`]*`")
	const url = "https://bus.example.invalid"
	if !strings.Contains(ownFolder, " AGENTBUS_RUNNER_HOME set, ") {
		t.Errorf("what the command leaves out: %q", ownFolder)
	}
	for name, c := range map[string]struct {
		name, server string
		command      bool
	}{
		"as most are":         {"mac", url, true},
		"a longer one":        {strings.Repeat("m", 40), url + "/" + strings.Repeat("p", 50), true},
		"too long for it all": {strings.Repeat("m", 128), "https://" + strings.Repeat("h", serverMax-8), false},
		"no address kept":     {"mac", "", false},
	} {
		for what, r := range map[string]Runner{
			"never ran": never(machineOf(c.name, macID, "darwin"), c.server),
			"went away": away(machineOf(c.name, macID, "darwin")),
		} {
			r.Server = c.server
			got := r.NotRunning(needClock)
			if len(got) > event.ErrorLineMax || !strings.HasPrefix(got, c.name+" ") {
				t.Errorf("%s, %s: %d bytes: %q", name, what, len(got), got)
			}
			run := command.FindAllString(got, -1)
			if c.command && (len(run) != 1 || run[0] != "`agentbus runner -server "+c.server+"`" || !strings.HasSuffix(got, run[0]+"."+ownFolder)) || !c.command && len(run) != 0 {
				t.Errorf("%s, %s: %q", name, what, got)
			}
			if strings.Contains(got, "agentbus runner") && !strings.HasSuffix(got, ownFolder) {
				t.Errorf("%s, %s: a command that does not say what it leaves out: %q", name, what, got)
			}
		}
	}
}

// The brackets of an IPv6 address are a pattern to zsh, so the command has it in quotes.
func TestNotRunningQuotesAnIPv6Address(t *testing.T) {
	t.Parallel()
	now := time.Now()
	for server, want := range map[string]string{
		"https://[2001:db8::1]:8443": "`agentbus runner -server 'https://[2001:db8::1]:8443'`",
		"https://ctl.test":           "`agentbus runner -server https://ctl.test`",
	} {
		r := Runner{Name: "mac", Server: server, Created: now.Add(-time.Hour)}
		if got := r.NotRunning(now); !strings.Contains(got, want) {
			t.Errorf("%s: %q", server, got)
		}
	}
}
