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

// never is r as its machine joined, at server, long ago: its runner has not run.
func never(r Runner, server string) Runner {
	return Runner{ID: r.ID, Name: r.Name, Server: server, Created: needClock.Add(-time.Hour), Seen: time.Unix(0, 0),
		Caps: &Capabilities{Machine: r.Caps.Machine, OS: r.Caps.OS}}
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
		{"no machine at all", list{needLinux}, "", nil, "wait"},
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
		{"a connector of an old build is no machine", list{needLinux}, "", []Runner{connector}, "wait"},
		{"nor beside one", list{needLinux}, "", []Runner{connector, mac}, "refuse"},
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
		{[]needs.RunnerNeed{codex}, "claude", "claude"}, // its agent was changed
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
		{[]needs.RunnerNeed{needLinux}, nil, "No machine has Linux. Connect a Linux machine."},
		{[]needs.RunnerNeed{page}, nil, "No machine has browseros. Install BrowserOS on a machine (https://browseros.example.invalid/), then set the label browseros on that machine."},
		{[]needs.RunnerNeed{needClaude}, nil, "No machine has claude >=2.1.358. Install claude on a machine."},
		{[]needs.RunnerNeed{needLinux, platform}, []Runner{machineOf("box", boxID, "linux", "claude 1")}, "No machine has claude >=2.1.358. Run the install script on a Linux machine."},
	} {
		if got := PlaceTurn(c.list, "", c.all, needClock).NoneWhy("machine"); got != c.want {
			t.Errorf("%s:\n got %q\nwant %q", needs.What(c.list), got, c.want)
		}
	}
	for _, list := range [][]needs.RunnerNeed{{longNeed("")}, {needLinux, longNeed("linux")}, {longNeed(""), longNeed(""), longNeed("")}} {
		got := PlaceTurn(list, "", nil, needClock).NoneWhy("connected machine")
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

// Every sentence of a refusal and of a wait, for a caller who may read the
// machine's name and for one who may not, who also learns nothing of what is on
// it. No case is named twice.
func TestWhatAPersonReadsOfNeeds(t *testing.T) {
	t.Parallel()
	claude := needClaude
	claude.Short, claude.URL = "Install or update Claude Code", "https://code.example.invalid/setup"
	claude.Platforms = map[string]needs.Platform{"darwin": {Short: "Run brew upgrade"}}
	browser := needBrowser
	browser.Short, browser.URL = "Install BrowserOS", "https://browseros.example.invalid/"
	mac, box := machineOf("secret-mac", macID, "darwin", "claude 2.1.353"), machineOf("secret-box", boxID, "linux", "claude 2.1.400")
	type list = []needs.RunnerNeed
	for _, c := range []struct {
		name              string
		list              list
		tied              string
		all               []Runner
		refused, unnamed  string // "": not refused
		waits, waitsNamed string // as one who may not list machines reads it, and one who may
	}{
		{"another system, and one that will do", list{needLinux, claude}, macID, []Runner{mac, box},
			"Role cannot run on secret-mac: its package role needs Linux, and secret-mac runs macOS. Start a new session on a Linux machine, such as secret-box.",
			"This agent cannot run on its session's machine: it needs Linux, which that machine does not run. Start a new session on a Linux machine.",
			"Waits: its agent needs Linux, which that machine does not run. Start a new session on a Linux machine.",
			"Waits: its agent needs Linux, and secret-mac runs macOS. Start a new session on a Linux machine, such as secret-box."},
		{"an old version", list{claude}, macID, []Runner{mac},
			"Role cannot run on secret-mac: its package role needs claude >=2.1.358, and secret-mac has 2.1.353. Run brew upgrade there (https://code.example.invalid/setup).",
			"This agent cannot run on its session's machine: it needs claude >=2.1.358, which that machine does not have. Install or update Claude Code there (https://code.example.invalid/setup).",
			"Waits: its agent needs claude >=2.1.358, which that machine does not have. Install or update Claude Code there (https://code.example.invalid/setup).",
			"Waits: its agent needs claude >=2.1.358, and secret-mac has 2.1.353. Run brew upgrade there (https://code.example.invalid/setup)."},
		{"an old version and an old label", list{needClaude}, macID, []Runner{labelled(mac, "claude@2.1.300")},
			"Role cannot run on secret-mac: its package role needs claude >=2.1.358, and secret-mac has 2.1.353 and 2.1.300. Install claude there.",
			"This agent cannot run on its session's machine: it needs claude >=2.1.358, which that machine does not have. Install claude there.",
			"Waits: its agent needs claude >=2.1.358, which that machine does not have. Install claude there.",
			"Waits: its agent needs claude >=2.1.358, and secret-mac has 2.1.353 and 2.1.300. Install claude there."},
		{"a version not known", list{needClaude}, macID, []Runner{machineOf("secret-mac", macID, "darwin", "claude")},
			"Role cannot run on secret-mac: its package role needs claude >=2.1.358, and secret-mac does not say which version it has. Install claude there, then set the label claude@<version> on that machine.",
			"This agent cannot run on its session's machine: it needs claude >=2.1.358, which that machine does not have. Install claude there.",
			"Waits: its agent needs claude >=2.1.358, which that machine does not have. Install claude there.",
			"Waits: its agent needs claude >=2.1.358, and secret-mac does not say which version it has. Install claude there, then set the label claude@<version> on that machine."},
		{"not there", list{browser}, macID, []Runner{mac},
			"Role cannot run on secret-mac: its package role needs browseros, which secret-mac does not have. Install BrowserOS there (https://browseros.example.invalid/), then set the label browseros on that machine.",
			"This agent cannot run on its session's machine: it needs browseros, which that machine does not have. Install BrowserOS there (https://browseros.example.invalid/), then set the label browseros on that machine.",
			"Waits: its agent needs browseros, which that machine does not have. Install BrowserOS there (https://browseros.example.invalid/), then set the label browseros on that machine.",
			"Waits: its agent needs browseros, which secret-mac does not have. Install BrowserOS there (https://browseros.example.invalid/), then set the label browseros on that machine."},
		{"nowhere", list{browser}, "", []Runner{mac, box},
			"No machine has browseros, which Role needs (package role). Install BrowserOS on a machine (https://browseros.example.invalid/), then set the label browseros on that machine.",
			"No machine has browseros, which this agent needs. Install BrowserOS on a machine (https://browseros.example.invalid/), then set the label browseros on that machine.",
			"Waits: no machine has browseros, which its agent needs. Install BrowserOS on a machine (https://browseros.example.invalid/), then set the label browseros on that machine.", "same"},
		{"no such system", list{needLinux}, "", []Runner{mac},
			"No machine has Linux, which Role needs (package role). Connect a Linux machine.",
			"No machine has Linux, which this agent needs. Connect a Linux machine.",
			"Waits: no machine has Linux, which its agent needs. Connect a Linux machine.", "same"},
		{"one is away", list{needLinux}, "", []Runner{mac, away(box)}, "", "",
			"Waits: its agent needs Linux. Each machine that has it is offline: start the runner of one.",
			"Waits: its agent needs Linux. secret-box has it and is offline: start its runner."},
		{"several are away", list{needLinux}, "", []Runner{away(box), away(machineOf("secret-third", thirdID, "linux")), mac}, "", "",
			"Waits: its agent needs Linux. Each machine that has it is offline: start the runner of one.",
			"Waits: its agent needs Linux. secret-box and 1 more have it and are offline: start the runner of one."},
		{"no machine yet", list{needLinux}, "", nil, "", "", "Waits: its agent needs Linux. " + NoMachine, "same"},
		{"one joined and never ran", list{needClaude}, "", []Runner{mac, never(box, "https://bus.example.invalid")}, "", "",
			"Waits: its agent needs claude >=2.1.358. A machine has joined, but its runner is not running. Start agentbus runner on it.",
			"Waits: its agent needs claude >=2.1.358. secret-box has joined, but its runner is not running. Run on it: `agentbus runner -server https://bus.example.invalid`." + ownFolder},
		{"a label's thing, on one that never ran", list{browser}, "", []Runner{never(box, "")}, "", "",
			"Waits: its agent needs browseros. A machine has joined, but its runner is not running. Start agentbus runner on it.",
			"Waits: its agent needs browseros. secret-box has joined, but its runner is not running. Run agentbus runner on it, with -server and control's address." + ownFolder},
		{"tied to one that never ran", list{needClaude}, boxID, []Runner{mac, never(box, "")}, "", "",
			"Waits: its agent needs claude >=2.1.358. A machine has joined, but its runner is not running. Start agentbus runner on it.",
			"Waits: its agent needs claude >=2.1.358. secret-box has joined, but its runner is not running. Run agentbus runner on it, with -server and control's address." + ownFolder},
		{"another system, on one that never ran", list{needLinux}, "", []Runner{never(mac, "")},
			"No machine has Linux, which Role needs (package role). Connect a Linux machine.",
			"No machine has Linux, which this agent needs. Connect a Linux machine.",
			"Waits: no machine has Linux, which its agent needs. Connect a Linux machine.", "same"},
		{"tied to one not heard yet", list{needLinux}, boxID, []Runner{mac}, "", "", "Waits: its agent needs Linux, and its machine has not said yet whether it has it.", "same"},
		{"tied, and away with it", list{needLinux}, boxID, []Runner{away(box)}, "", "", "", ""},
		{"there", list{needLinux}, "", []Runner{box}, "", "", "", ""},
	} {
		p := PlaceTurn(c.list, c.tied, c.all, needClock)
		if p.Refuse != (c.refused != "") {
			t.Errorf("%s: refused %v", c.name, p.Refuse)
		}
		if c.refused != "" {
			e := &NeedsError{name: "Role", pkg: "role", place: p}
			if got := e.Named(); got != c.refused {
				t.Errorf("%s, refused:\n got %q\nwant %q", c.name, got, c.refused)
			}
			if got := e.Error(); got != c.unnamed {
				t.Errorf("%s, refused with no name:\n got %q\nwant %q", c.name, got, c.unnamed)
			}
		}
		if c.waitsNamed == "same" {
			c.waitsNamed = c.waits
		}
		if got := p.WaitWhy(false, true); got != c.waits {
			t.Errorf("%s, waits with no name:\n got %q\nwant %q", c.name, got, c.waits)
		}
		if got := p.WaitWhy(true, true); got != c.waitsNamed {
			t.Errorf("%s, waits:\n got %q\nwant %q", c.name, got, c.waitsNamed)
		}
	}
	// Its own harness, which its package does not list.
	p := PlaceTurn(NeedsOf(list{needLinux}, "codex"), boxID, []Runner{box}, needClock)
	if got, want := (&NeedsError{name: "Role", pkg: "role", implied: true, place: p}).Named(), "Role cannot run on secret-box: it needs codex, which secret-box does not have. Install codex there."; got != want {
		t.Errorf("its own harness:\n got %q\nwant %q", got, want)
	}
}

// A reader who is not told of some machines reads of the rest: a turn that may go to any is
// placed over those, and no sentence names, or counts, one of the others. Whether the turn
// runs is still said of them all.
func TestAPlacementAsItsReaderIsTold(t *testing.T) {
	t.Parallel()
	type list = []needs.RunnerNeed
	box, mac := machineOf("secret-box", boxID, "linux"), machineOf("my-mac", macID, "darwin")
	spare := machineOf("spare-linux", thirdID, "linux")
	mine := func(ids ...string) func(string) bool { return func(m string) bool { return slices.Contains(ids, m) } }
	for name, c := range map[string]struct {
		tied   string
		all    []Runner
		told   func(string) bool
		waits  string
		refuse string // of a tied one
	}{
		"a hidden one has it, away":         {"", []Runner{mac, away(box)}, mine(macID), "Waits: no machine has Linux, which its agent needs. Connect a Linux machine.", ""},
		"a hidden one has it, connected":    {"", []Runner{mac, box}, mine(macID), "", ""},
		"of two away, one is hidden":        {"", []Runner{away(box), away(spare)}, mine(thirdID), "Waits: its agent needs Linux. spare-linux has it and is offline: start its runner.", ""},
		"every machine is hidden":           {"", []Runner{away(box)}, mine(), "Waits: its agent needs Linux. " + NoMachine, ""},
		"another that could is hidden":      {macID, []Runner{mac, box}, mine(macID), "Waits: its agent needs Linux, and my-mac runs macOS. Start a new session on a Linux machine.", "Role cannot run on my-mac: its package role needs Linux, and my-mac runs macOS. Start a new session on a Linux machine."},
		"of two that could, one is hidden":  {macID, []Runner{mac, box, spare}, mine(macID, thirdID), "Waits: its agent needs Linux, and my-mac runs macOS. Start a new session on a Linux machine, such as spare-linux.", "Role cannot run on my-mac: its package role needs Linux, and my-mac runs macOS. Start a new session on a Linux machine, such as spare-linux."},
		"the one it is tied to is unlisted": {macID, []Runner{mac}, mine(), "Waits: its agent needs Linux, which that machine does not run. Start a new session on a Linux machine.", ""},
	} {
		p := PlaceTurn(list{needLinux}, c.tied, c.all, needClock)
		if got := p.For(c.told, c.told).WaitWhy(true, true); got != c.waits {
			t.Errorf("%s:\n got %q\nwant %q", name, got, c.waits)
		}
		if c.refuse != "" {
			if got := (&NeedsError{name: "Role", pkg: "role", place: p}).For(c.told, c.told).Named(); got != c.refuse {
				t.Errorf("%s, refused:\n got %q\nwant %q", name, got, c.refuse)
			}
		}
	}
}

// Every sentence is whole and short at the largest names, versions, words and
// pages there may be.
func TestWhatAPersonReadsOfNeedsFits(t *testing.T) {
	t.Parallel()
	name := strings.Repeat("M", 128)
	mac := machineOf(name, macID, "darwin", strings.Repeat("n", 64)+" "+strings.Repeat("1", 64))
	mac.Labels = []string{strings.Repeat("n", 64) + "@" + strings.Repeat("2", 60)}
	linux := machineOf(strings.Repeat("L", 128), boxID, "linux")
	seen := 0
	for _, list := range [][]needs.RunnerNeed{{longNeed("")}, {longNeed("darwin")}, {needLinux}, {needLinux, longNeed("linux"), longNeed("")}} {
		for _, all := range [][]Runner{nil, {mac}, {mac, linux}, {away(mac), away(linux)}, {stale(mac)}, {never(mac, "https://"+strings.Repeat("h", serverMax-8))}, {never(mac, ""), linux}} {
			for _, tied := range []string{"", macID, thirdID} {
				p := PlaceTurn(list, tied, all, needClock)
				says := []string{p.WaitWhy(true, true), p.WaitWhy(false, true), p.NoneWhy("connected machine"), NotRunning(list, all, needClock, true), NotRunning(list, all, needClock, false)}
				if p.Refuse {
					e := &NeedsError{name: strings.Repeat("A", 100), pkg: strings.Repeat("p", 64), place: p}
					says = append(says, e.Error(), e.Named())
				}
				for _, s := range says {
					if len(s) > event.ErrorLineMax || s != "" && !strings.HasSuffix(s, ".") {
						t.Errorf("%d bytes: %q", len(s), s)
					}
					if s != "" {
						seen++
					}
				}
			}
		}
	}
	if seen < 60 {
		t.Errorf("only %d sentences were read", seen)
	}
}
