package queue

// Where a turn may run, by what its agent's package needs of a machine (package
// needs). An agent made from a package keeps the needs of the version it was
// made from (from.needs in its row); every other agent has none.
//
// One rule, Runner.Has read by needs.Unmet, and PlaceTurn over the machines a
// turn may run on, decides four things, so none can say another thing than the
// rest: which runner takes the turn, whether the turn is refused as it is asked
// for, why one that waits does, and whether the API shows a need as met
// (TestOneRulePlacesATurn).
//
// Prior art: Nomad's version constraint and Kubernetes' node affinity place
// work by what a node says of itself, and leave it waiting when none fits. We
// take both, and differ in one thing: what no machine has is refused at once,
// since here a person asked and can be told.

import (
	"slices"
	"strings"
	"time"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/harness"
	"github.com/staysup/agentbus/needs"
)

func isHarness(name string) bool {
	_, ok := harness.Get(name)
	return ok
}

// NeedsOf is what a turn on the harness named on needs of list, its agent's
// package's needs: all but another harness, since a person changed the agent's
// or the package lists each it can take. The harness itself is one of them,
// listed or not, so an agent with needs is placed by them alone (harnessTake).
// Nothing listed needs nothing.
func NeedsOf(list []needs.RunnerNeed, on string) []needs.RunnerNeed {
	var out []needs.RunnerNeed
	own := false
	for _, n := range list {
		if n.Name == on || !isHarness(n.Name) {
			out = append(out, n)
			own = own || n.Name == on
		}
	}
	if len(out) > 0 && !own && isHarness(on) {
		out = append(out, needs.RunnerNeed{Name: on})
	}
	return out
}

// Has is what control knows of r's machine at now: its system and what its
// runner found, by its last report, and every label. What a connected runner
// found counts while its report holds (ReportState); until it reports again it
// is not known. A runner that left can report nothing new, so its last word
// stands. A machine's system does not change, so its last report always says it.
func (r Runner) Has(now time.Time) needs.Machine {
	m := needs.Machine{Labels: slices.Concat(r.Labels, r.SetLabels), Unread: isHarness}
	if r.Caps == nil {
		return m
	}
	m.OS = r.Caps.OS
	reason, _ := r.ReportState(now)
	if len(r.Caps.CLIs) == 0 || r.connected(now) && (reason == ReasonStale || reason == ReasonOlderAgentBus) {
		return m
	}
	m.Unread, m.Found = nil, map[string]string{}
	for _, row := range r.Caps.CLIs {
		if row.Installed {
			m.Found[row.Name] = row.Version
		}
	}
	return m
}

// connected says r's runner asked control for work within RunnerFresh of now.
func (r Runner) connected(now time.Time) bool { return now.Sub(r.Seen) <= RunnerFresh }

// Placement is where a turn that needs something may run, of the machines it
// was placed over.
type Placement struct {
	// Run: a connected machine has everything.
	Run bool
	// Refuse: no machine has everything, by what each last reported. With
	// neither, the turn waits: for one that has everything and is away (away),
	// or for one that has not said (unsaid).
	Refuse bool

	list   []needs.RunnerNeed
	tied   bool
	on     *Runner            // the one machine it is tied to, nil when that has no row
	has    needs.Machine      // on's
	lacks  []needs.RunnerNeed // what on does not have, or no machine by itself has
	away   []string
	unsaid []needs.RunnerNeed
	// other is a connected machine that has everything, beside the one it is
	// tied to.
	other string
}

// PlaceTurn places a turn that needs list over all, the team's runner rows. tied is
// the machine that alone may run it, "" for any.
func PlaceTurn(list []needs.RunnerNeed, tied string, all []Runner, now time.Time) Placement {
	p := Placement{list: list, tied: tied != ""}
	if len(list) == 0 {
		p.Run = true
		return p
	}
	had := map[int]bool{} // the needs some machine has
	missed := false       // a machine it may run on lacks something
	for _, r := range turnMachines(all) {
		has := r.Has(now)
		missing, unknown := needs.Unmet(list, has)
		if p.tied && r.MachineID() != tied {
			if len(missing)+len(unknown) == 0 && r.connected(now) && p.other == "" {
				p.other = r.Name
			}
			continue
		}
		if p.tied {
			p.on, p.has, p.lacks = &r, has, missing
		}
		switch {
		case len(missing) > 0:
			missed = true
		case len(unknown) > 0:
			if p.unsaid == nil {
				p.unsaid = unknown
			}
		case r.connected(now):
			p.Run = true
		default:
			p.away = append(p.away, r.Name)
		}
		for i, n := range list {
			if m, _ := needs.Unmet([]needs.RunnerNeed{n}, has); len(m) == 0 {
				had[i] = true
			}
		}
	}
	if p.tied && p.on == nil {
		p.unsaid = list // its machine has not reported yet
	}
	p.Refuse = !p.Run && len(p.away) == 0 && p.unsaid == nil && (missed || !p.tied)
	if !p.tied {
		for i, n := range list {
			if !had[i] {
				p.lacks = append(p.lacks, n)
			}
		}
		if p.lacks == nil {
			p.lacks = list // each is somewhere, and nowhere together
		}
	}
	return p
}

// turnMachines are the rows of all whose runner may take a turn: one for each
// machine, and each that has not named its machine yet.
func turnMachines(all []Runner) []Runner {
	out := machineRows(all)
	for _, r := range all {
		if r.MachineID() == "" {
			out = append(out, r)
		}
	}
	return slices.DeleteFunc(out, func(r Runner) bool { return r.Caps != nil && r.Caps.Role != "" })
}

// Connected are the rows of all whose runner is connected at now: what the API
// shows as met is met by one of them.
func Connected(all []Runner, now time.Time) []Runner {
	return slices.DeleteFunc(slices.Clone(all), func(r Runner) bool { return !r.connected(now) })
}

// fits is the first of say, each shorter than the one before, that a screen
// shows whole. The last always is.
func fits(say ...string) string {
	for _, s := range say {
		if len(s) <= event.ErrorLineMax {
			return s
		}
	}
	return say[len(say)-1]
}

// thingOf is the first of list that is no operating system, and the system
// list names, each empty for none.
func thingOf(list []needs.RunnerNeed) (thing needs.RunnerNeed, goos string) {
	for _, n := range list {
		if n.OS != "" {
			goos = n.OS
		} else if thing.Name == "" {
			thing = n
		}
	}
	return thing, goos
}

// getting is how a person gets thing at a place such as there, in the
// package's short words, at three lengths: with its page, without, and in plain
// words. A thing no runner looks for is there once a label says so.
func getting(thing needs.RunnerNeed, place string) [3]string {
	plain := "Install " + thing.Name
	short := strings.TrimRight(thing.Short, ". ")
	if short == "" {
		short = plain
	}
	label := ""
	if !isHarness(thing.Name) {
		label = ", then set the label " + thing.Name
		if thing.Version != "" {
			label += "@<version>"
		}
		label += " on that machine"
	}
	page := ""
	if thing.URL != "" {
		page = " (" + thing.URL + ")"
	}
	return [3]string{short + " " + place + page + label, short + " " + place + label, plain + " " + place + label}
}

// NoneWhy says that no machine has what p's turn needs, and how to get it.
// machine is what it says has none: machine, or connected machine.
func (p Placement) NoneWhy(machine, who string) string {
	head := "No " + machine + " has " + needs.What(p.lacks) + who + ". "
	thing, _ := thingOf(p.lacks)
	_, goos := thingOf(p.list)
	place := "on a machine"
	if goos != "" {
		place = "on a " + needs.OSWord(goos) + " machine"
	}
	const last = ". GET /api/v0/packages lists what each package needs, and how to get it."
	if thing.Name == "" {
		return fits(head+"Connect a "+needs.OSWord(goos)+" machine.", "No "+machine+" has all that is needed"+last)
	}
	if goos != "" {
		thing = thing.On(goos)
	}
	get := getting(thing, place)
	return fits(head+get[0]+".", head+get[1]+".", head+get[2]+".", "No "+machine+" has all that is needed"+last)
}
