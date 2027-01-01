package api

// Which machines a caller is told of. Every answer that names, counts or looks for machines
// or their folders starts here, and none from the reports themselves:
// TestEveryReadOfMachinesIsLookedAt finds a reader that does not.

import (
	"net/http"
	"slices"

	"github.com/staysup/agentbus/ids"
	"github.com/staysup/agentbus/policy"
	"github.com/staysup/agentbus/queue"
)

// machineView is the machines there are for a caller: those its own list holds
// (readMachine), and the one its turn runs on. Any other is answered as one that is not
// there. A caller who may list none at all has no list that could leave one out: it may use
// any it can name, as it always could, and is told the name of none.
type machineView struct {
	c      *caller
	action string // the read that lists them: listRunners, or listFolders for their folders
	list   bool
	own    string
	read   map[string]bool
}

// machinesFor is c's view by action.
func (a *API) machinesFor(c *caller, action string) (*machineView, error) {
	v := &machineView{c: c, action: action, list: c.keeps(action, every(policy.Machine)), read: map[string]bool{}}
	if v.list && c.Turn != "" && c.namesTree() && a.cfg.Queue != nil {
		own, _, err := a.cfg.Queue.TurnMachine(queue.DefaultTeam, c.Turn)
		if err != nil {
			return nil, err
		}
		v.own = own
	}
	return v, c.failed()
}

// has says machine is there for the caller.
func (v *machineView) has(machine string) bool {
	return !v.list || machine != "" && machine == v.own || v.reads(machine)
}

// names says the caller may be told machine's name and what is on it. An answer that goes
// into the record, where others read it, names none.
func (v *machineView) names(machine string) bool { return v.list && !v.c.saved && v.reads(machine) }

func (v *machineView) reads(machine string) bool {
	ok, asked := v.read[machine]
	if !asked {
		ok = v.c.keeps(v.action, v.c.readMachine(ids.MachineID(machine)))
		v.read[machine] = ok
	}
	return ok
}

// rows are those of all that are there for the caller.
func (v *machineView) rows(all []queue.Runner) []queue.Runner {
	return slices.DeleteFunc(slices.Clone(all), func(r queue.Runner) bool { return !v.has(r.MachineID()) })
}

// folders are those of all on a machine that is there for the caller.
func (v *machineView) folders(all []queue.RunnerFolder) []queue.RunnerFolder {
	return slices.DeleteFunc(slices.Clone(all), func(f queue.RunnerFolder) bool { return !v.has(f.Machine) })
}

// listsMachines says c may list machines, some or all: which, machinesFor says.
func listsMachines(c *caller) bool { return !c.saved && c.keeps("listRunners", every(policy.Machine)) }

// noSuchMachine is the answer to a request that names a machine which is not there, by its id.
const noSuchMachine = "no machine has that id; GET /api/v0/runners lists them"

// mayName says why c's request may not name machine, by its id, "" when it may. One that
// control never heard of is refused alike only where a line on a tree could hide one: to
// any other caller it is a machine that has not reported yet, as ever.
func (a *API) mayName(c *caller, machine string) (why string, err error) {
	if machine == "" || a.cfg.Queue == nil || !c.namesTree() {
		return "", nil
	}
	v, err := a.machinesFor(c, "listRunners")
	if err != nil || !v.list {
		return "", err
	}
	all, err := a.cfg.Queue.MachineRows(queue.DefaultTeam)
	if err == nil {
		err = c.failed()
	}
	if err != nil || slices.ContainsFunc(v.rows(all), func(r queue.Runner) bool { return r.MachineID() == machine }) {
		return "", err
	}
	return noSuchMachine, nil
}

// namesMachine is mayName for a request: false once it has answered why not.
func (a *API) namesMachine(w http.ResponseWriter, c *caller, machine string) bool {
	switch why, err := a.mayName(c, machine); {
	case err != nil:
		a.internal(w)
	case why != "":
		writeError(w, http.StatusBadRequest, why)
	default:
		return true
	}
	return false
}
