package queue

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/harness"
	"github.com/staysup/agentbus/needs"
)

// needClock is the now of these tests.
var needClock = time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)

// machineOf is the row of a machine that runs goos, whose runner reported just
// now that it found each of clis: "claude 2.1.353", or "claude" for one that
// gave no version. With none, its first probe has not ended.
func machineOf(name, id, goos string, clis ...string) Runner {
	r := Runner{ID: "run_" + name, Name: name, Seen: needClock, Reported: needClock, Caps: &Capabilities{Machine: id, OS: goos}}
	for _, c := range clis {
		n, v, _ := strings.Cut(c, " ")
		r.Caps.CLIs = append(r.Caps.CLIs, harness.Report{Name: n, Installed: true, Version: v})
	}
	return r
}

func labelled(r Runner, labels ...string) Runner { r.SetLabels = labels; return r }

// away is r, whose runner was last heard long ago.
func away(r Runner) Runner {
	r.Seen, r.Reported = r.Seen.Add(-time.Hour), r.Reported.Add(-time.Hour)
	return r
}

// stale is r, still connected, whose report was last confirmed long ago.
func stale(r Runner) Runner { r.Reported = r.Reported.Add(-24 * time.Hour); return r }

const macID, boxID, thirdID = "con_00000000000000aa", "con_00000000000000bb", "con_00000000000000cc"

var (
	needLinux   = needs.RunnerNeed{OS: "linux", How: "Use Linux."}
	needClaude  = needs.RunnerNeed{Name: "claude", Version: ">=2.1.358", How: "Update it."}
	needBrowser = needs.RunnerNeed{Name: "browseros", How: "Install BrowserOS."}
)

// Where a turn may run: run is a connected machine it runs on now, refuse is
// that none has what it needs, and wait is neither.
func TestPlaceTurn(t *testing.T) {
	t.Parallel()
	mac, box := machineOf("mac", macID, "darwin", "claude 2.1.358"), machineOf("box", boxID, "linux", "claude 2.1.353")
	type list = []needs.RunnerNeed
	connector := machineOf("old", thirdID, "linux", "claude 9")
	connector.Caps.Role = RoleConnector
	for _, c := range []struct {
		name string
		list list
		tied string
		all  []Runner
		want string
	}{
		{"nothing needed, no machine", nil, "", nil, "run"},
		{"nothing needed, tied to one never seen", nil, macID, nil, "run"},
		{"no machine at all", list{needLinux}, "", nil, "refuse"},
		{"another system", list{needLinux}, "", []Runner{mac}, "refuse"},
		{"one of two", list{needLinux}, "", []Runner{mac, box}, "run"},
		{"tied to the one without", list{needLinux}, macID, []Runner{mac, box}, "refuse"},
		{"tied to the one with", list{needLinux}, boxID, []Runner{mac, box}, "run"},
		{"tied to one never seen", list{needLinux}, thirdID, []Runner{mac, box}, "wait"},
		{"each on another machine", list{needLinux, needClaude}, "", []Runner{mac, box}, "refuse"},
		{"an old version", list{needClaude}, boxID, []Runner{mac, box}, "refuse"},
		{"a label's version, past an old finding", list{needClaude}, boxID, []Runner{mac, labelled(box, "claude@2.1.400")}, "run"},
		{"a finding, past an old label", list{needClaude}, macID, []Runner{labelled(mac, "claude@2.1.300"), box}, "run"},
		{"a name no runner looks for", list{needBrowser}, "", []Runner{mac, box}, "refuse"},
		{"that name on a label", list{needBrowser}, "", []Runner{mac, labelled(box, "browseros@1.2")}, "run"},
		{"the one with it is away", list{needLinux}, "", []Runner{mac, away(box)}, "wait"},
		{"tied, away, and had it", list{needLinux}, boxID, []Runner{mac, away(box)}, "wait"},
		{"tied, away, and never had it", list{needClaude}, boxID, []Runner{mac, away(box)}, "refuse"},
		{"not looked yet", list{needClaude}, "", []Runner{machineOf("new", thirdID, "linux")}, "wait"},
		{"not looked yet, and another system", list{needLinux, needClaude}, "", []Runner{machineOf("new", thirdID, "darwin")}, "refuse"},
		{"not looked yet, for a name no runner looks for", list{needBrowser}, "", []Runner{machineOf("new", thirdID, "linux")}, "refuse"},
		{"a stale report", list{needClaude}, "", []Runner{stale(mac)}, "wait"},
		{"a stale report of the system", list{needLinux}, "", []Runner{stale(box)}, "run"},
		{"a connector of an old build", list{needLinux}, "", []Runner{connector}, "refuse"},
	} {
		p := PlaceTurn(c.list, c.tied, c.all, needClock)
		got := "wait"
		switch {
		case p.Run && p.Refuse:
			got = "run and refuse"
		case p.Run:
			got = "run"
		case p.Refuse:
			got = "refuse"
		}
		if got != c.want {
			t.Errorf("%s: %s, want %s (%+v)", c.name, got, c.want, p)
		}
	}
}

// What a turn on a harness needs: no other harness, and its own whether the
// package lists it or not, so its needs alone place it. Nothing needs nothing.
func TestNeedsOfATurnsHarness(t *testing.T) {
	t.Parallel()
	codex := needs.RunnerNeed{Name: "codex", How: "Install codex."}
	for _, c := range []struct {
		list []needs.RunnerNeed
		on   string
		want string
	}{
		{nil, "claude", ""},
		{[]needs.RunnerNeed{codex}, "claude", ""},
		{[]needs.RunnerNeed{codex, needClaude}, "claude", "claude >=2.1.358"},
		{[]needs.RunnerNeed{needLinux}, "claude", "Linux and claude"},
		{[]needs.RunnerNeed{needLinux, codex}, "codex", "Linux and codex"},
		{[]needs.RunnerNeed{needBrowser}, "CUSTOM_MINE", "browseros"},
	} {
		if got := needs.What(NeedsOf(c.list, c.on)); got != c.want {
			t.Errorf("%s of %s: %q, want %q", c.on, needs.What(c.list), got, c.want)
		}
	}
}

// longNeed is a need as large as a package may name one.
func longNeed(goos string) needs.RunnerNeed {
	n := needs.RunnerNeed{Name: strings.Repeat("n", 64), Version: strings.Repeat("v", 64), How: "h",
		Short: strings.Repeat("s", 80), URL: "https://" + strings.Repeat("u", 504)}
	if goos != "" {
		n.Platforms = map[string]needs.Platform{goos: {Short: strings.Repeat("p", 80)}}
	}
	return n
}

// Why no machine will do, whole on a screen at any size.
func TestNoneWhy(t *testing.T) {
	t.Parallel()
	page := needBrowser
	page.Short, page.URL = "Install BrowserOS", "https://browseros.example.invalid/"
	platform := needClaude
	platform.Short, platform.Platforms = "Install Claude Code", map[string]needs.Platform{"linux": {Short: "Run the install script"}}
	for _, c := range []struct {
		list []needs.RunnerNeed
		all  []Runner
		want string
	}{
		{[]needs.RunnerNeed{needLinux}, nil, "No machine has Linux, which it needs. Connect a Linux machine."},
		{[]needs.RunnerNeed{page}, nil, "No machine has browseros, which it needs. Install BrowserOS on a machine (https://browseros.example.invalid/), then set the label browseros on that machine."},
		{[]needs.RunnerNeed{needClaude}, nil, "No machine has claude >=2.1.358, which it needs. Install claude on a machine."},
		{[]needs.RunnerNeed{needLinux, platform}, []Runner{machineOf("box", boxID, "linux", "claude 1")}, "No machine has claude >=2.1.358, which it needs. Run the install script on a Linux machine."},
	} {
		if got := PlaceTurn(c.list, "", c.all, needClock).NoneWhy("machine", ", which it needs"); got != c.want {
			t.Errorf("%s:\n got %q\nwant %q", needs.What(c.list), got, c.want)
		}
	}
	for _, list := range [][]needs.RunnerNeed{{longNeed("")}, {needLinux, longNeed("linux")}, {longNeed(""), longNeed(""), longNeed("")}} {
		got := PlaceTurn(list, "", nil, needClock).NoneWhy("connected machine", "")
		if len(got) > event.ErrorLineMax || !strings.HasSuffix(got, ".") {
			t.Errorf("%d bytes: %q", len(got), got)
		}
	}
}

// Two rows of one machine are one machine: the row seen last.
func TestPlaceTurnReadsAMachineOnce(t *testing.T) {
	t.Parallel()
	all := []Runner{machineOf("now", boxID, "linux", "claude 2.1.353"), away(machineOf("before", boxID, "linux", "claude 2.1.358"))}
	if p := PlaceTurn([]needs.RunnerNeed{needClaude}, boxID, all, needClock); !p.Refuse {
		t.Errorf("%+v, want what the machine has now", p)
	}
	if got := Connected(all, needClock); len(got) != 1 || !slices.ContainsFunc(got, func(r Runner) bool { return r.Name == "now" }) {
		t.Errorf("connected: %+v", got)
	}
}
