package queue

// A machine whose runner does not run, and what a person reads of it. There is
// one rule (Runner.Never, Runner.NotRunning, NotRunning), and every answer that
// would say that no connected machine has a thing asks it first: with no machine
// connected, nothing is known to be missing, and what helps is to start one.
//
// Joining and running are two facts. A join lets a machine in, and its row is
// seen only once its runner asks for work. So a machine that joined and never
// ran reads otherwise than one that ran and went away.

import (
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/staysup/agentbus/needs"
)

// serverShape is an address a sentence may hold in a command a person copies
// to a shell: no quote, space or other character a shell reads, but the brackets of an
// IPv6 address, a pattern to zsh, for which NotRunning puts it in quotes.
var serverShape = regexp.MustCompile(`^https?://[A-Za-z0-9.:\[\]-]+(/[A-Za-z0-9._~/-]*)?$`)

// serverMax bounds it, so a sentence with it fits (fits).
const serverMax = 200

// ServerOK says s may be kept as the address a machine reaches control at.
func ServerOK(s string) bool {
	if len(s) > serverMax || !serverShape.MatchString(s) {
		return false
	}
	u, err := url.Parse(s)
	return err == nil && u.Hostname() != ""
}

// Never says r's machine joined and its runner has not run since: it is not
// connected, it has not asked for work since it joined, and control holds no
// report of it and no call it refused. (Before 0.8.1 a join wrote its own time
// in Seen.)
func (r Runner) Never(now time.Time) bool {
	return !r.connected(now) && !r.Seen.After(r.Created) && r.Reported.IsZero() && r.ProtocolAt.IsZero() && (r.Caps == nil || r.Caps.Role == "")
}

// LastSeen is when r's runner last asked for work, or when its machine joined
// when it never has.
func (r Runner) LastSeen() time.Time {
	if r.Seen.Before(r.Created) {
		return r.Created
	}
	return r.Seen
}

// ownFolder is what the command of a sentence leaves out. Control does not know the
// runner folder a person chose for a machine, and is not told it: a path of their machine
// is theirs. Without it the runner looks in its own folders, and finds no join there. It
// stands after the command, which a screen offers to copy as it is.
const ownFolder = " If it joined with AGENTBUS_RUNNER_HOME set, set that first."

// NotRunning says that r's machine is not running and what to run on it, "" when
// it is connected. It names the machine.
func (r Runner) NotRunning(now time.Time) string {
	if r.connected(now) {
		return ""
	}
	is, start := r.Name+" was connected and went away: its runner has stopped, or cannot reach control. ", "Start its runner."
	if r.Never(now) {
		is, start = r.Name+" has joined, but its runner is not running. ", "Run agentbus runner on it, with -server and control's address."+ownFolder
	}
	if r.Server != "" {
		server := r.Server
		if strings.Contains(server, "[") {
			server = "'" + server + "'"
		}
		run := "Run on it: `agentbus runner -server " + server + "`."
		return fits(is+run+ownFolder, r.Name+" is not running. "+run+ownFolder, is+start)
	}
	return is + start
}

// NoMachine is what a person reads while no machine has joined.
const NoMachine = "No machine has joined yet. To add one, open Machines in the cockpit and press Add machine, or see agentbus join --help."

// neverWhy is NotRunning of a machine that never ran, for a reader who may not
// know which it is too.
func (r Runner) neverWhy(now time.Time, named bool) string {
	if named {
		return r.NotRunning(now)
	}
	return "A machine has joined, but its runner is not running. Start agentbus runner on it."
}

// OfflineWhy is why work that r's machine alone may run waits for that machine, "" while
// it is connected: NotRunning, or to a reader who may not know a machine (named false)
// the same with no name.
func (r Runner) OfflineWhy(now time.Time, named bool) string {
	switch {
	case r.connected(now):
		return ""
	case named || r.Never(now):
		return r.neverWhy(now, named)
	}
	return "The machine that must run this was connected and went away. Start its runner."
}

// NotRunning is what to say of the machines of all in place of what no connected
// one has of list: one that may have it joined and never ran, or none is
// connected. "" when neither is so. named says the reader may know a machine.
func NotRunning(list []needs.RunnerNeed, all []Runner, now time.Time, named bool) string {
	machines := turnMachines(all)
	if len(machines) == 0 {
		return NoMachine
	}
	var ran []Runner
	for _, r := range machines {
		if !r.Never(now) {
			ran = append(ran, r)
		} else if missing, _ := needs.Unmet(list, r.Has(now)); len(missing) == 0 {
			return r.neverWhy(now, named)
		}
	}
	switch {
	case len(ran) == 0 || len(Connected(ran, now)) > 0:
		return ""
	case named && len(ran) == 1:
		return ran[0].NotRunning(now)
	}
	return "No machine is connected now. Start the runner of one."
}
