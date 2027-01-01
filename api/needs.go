package api

// Whether what a package needs is met (packages.Needs), for all that shows it
// or acts on it: an integration, a saved agent and the package lists. It reads
// what control has already, the secret store and the runners' last reports, and
// asks no service and no machine. No package is known here by its name.

import (
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/staysup/agentbus/agents"
	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/harness"
	"github.com/staysup/agentbus/ids"
	"github.com/staysup/agentbus/integration"
	"github.com/staysup/agentbus/needs"
	"github.com/staysup/agentbus/packages"
	"github.com/staysup/agentbus/policy"
	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/store"
)

// PackageNeeds is what a package needs, each with whether it is met now.
type PackageNeeds struct {
	Secret *SecretNeedNow  `json:"secret,omitempty" doc:"For an integration whose service takes a secret: how to get it. The secret is integration/<package>. Absent: the service takes none."`
	Runner []RunnerNeedNow `json:"runner,omitempty" doc:"What a runner's machine must have, all of it on one machine. AgentBus never installs it."`
	// RunnerWhy names no machine: whoever may read the packages reads it.
	RunnerWhy string       `json:"runner_why,omitempty" doc:"When no machine seen in the last minute has all of runner, but for a harness the package's agents do not run on: what is missing and how to get it, in a sentence of at most 300 bytes for a person. It can say so while each need alone is met, each on another machine. Absent when one machine has it all, and for an agent package that lets you choose the harness."`
	Policy    *policy.Spec `json:"policy,omitempty" doc:"For an agent: the policy lines its role needs, whole, so you see what an agent made from it may do before you make one. Absent: the agent keeps every line of the key that makes it."`
}

// SecretNeedNow is a package's secret need as it stands.
type SecretNeedNow struct {
	How   string `json:"how" doc:"How a person gets the secret, in the package's own words."`
	Short string `json:"short,omitempty" doc:"What the person does, in a few words, such as Create a fine-grained token: a screen shows it in place of how. Plain text, at most 80 characters. Absent: the package has none."`
	URL   string `json:"url,omitempty" doc:"The page where the person does it, https, in plain ASCII, at most 512 bytes, with no name or password in it. Absent: the package names none."`
	Met   *bool  `json:"met,omitempty" doc:"The integration is added and has a secret its calls can use. Absent for a caller who may not know which secrets are set, one whose key forbids permissions, as a general package's agent's does."`
}

// RunnerNeedNow is one runner need of a package as it stands.
type RunnerNeedNow struct {
	needs.RunnerNeed
	Met bool `json:"met" doc:"A machine seen in the last minute has it: its runner found it or runs that system, or a label on the machine names it, with a version in the range when the need has one. Any version known counts, the runner's or a label's. Each need by itself: runner_why says when no one machine has them all."`
}

// needsNow is what p needs, as c may see it, and why it is not ready: the first
// need that is not met, with the package's own how, or "" when all are. rec is
// the integration kept of an integration package, or nil. why may tell whether
// a secret is set, so who shows it checks seesSecrets. found is onRunners.
func (a *API) needsNow(c *caller, p packages.Package, rec *integration.Record, found func() (machinesNow, error)) (now *PackageNeeds, why string) {
	n := p.Needs
	if n == nil {
		n = &packages.Needs{}
	}
	now = &PackageNeeds{Policy: n.Policy}
	if rec != nil {
		if err := a.edge(c).Usable(*rec); err != nil {
			why = err.Error() // a *integration.Refused: fixed words
			var ref *integration.Refused
			if errors.As(err, &ref) && ref.NoSecret && n.Secret != nil {
				why += ". " + n.Secret.How
			}
		}
	}
	if n.Secret != nil {
		now.Secret = &SecretNeedNow{How: n.Secret.How, Short: n.Secret.Short, URL: n.Secret.URL}
		if seesSecrets(c) {
			now.Secret.Met = shown(rec != nil && why == "")
		}
	}
	if len(n.Runner) > 0 {
		on, err := found()
		met := func(list ...needs.RunnerNeed) bool { return on.place(list).Run }
		for _, r := range n.Runner {
			now.Runner = append(now.Runner, RunnerNeedNow{RunnerNeed: r, Met: met(r)})
		}
		all := on.place(n.Runner)
		if turns, known := turnNeeds(p); err == nil && known {
			if at := on.place(turns); !at.Run {
				now.RunnerWhy = firstNonEmpty(queue.NotRunning(turns, on.all, on.now, false), at.NoneWhy("connected machine"))
			}
		}
		switch first := slices.IndexFunc(n.Runner, func(r needs.RunnerNeed) bool { return !met(r) }); {
		case why != "" || all.Run:
		case err != nil:
			why = "the runners' reports could not be read, so whether one has " + n.Runner[0].What() + " is not known; try again"
		case first < 0:
			if why = queue.NotRunning(n.Runner, on.all, on.now, listsMachines(c)); why == "" {
				why = "no connected machine has all of " + needs.What(n.Runner) + "; one machine must"
			}
		default:
			why = on.lacks(n.Runner[first], listsMachines(c))
		}
	}
	if p.Needs == nil {
		now = nil
	}
	return now, why
}

// heldTo is all a saved agent's turns are held to, its package's needs as it
// keeps them and its own, in the one list the queue places them by
// (needs.Join), before its harness is added (queue.NeedsOf).
func heldTo(ag agents.Agent) []needs.RunnerNeed {
	var from []needs.RunnerNeed
	if ag.From != nil {
		from = ag.From.Needs
	}
	return needs.Join(from, ag.Needs)
}

// agentNeeds is what the queue places ag's turns by.
func agentNeeds(ag agents.Agent) queue.AgentNeeds {
	return queue.AgentNeeds{From: ag.From, Own: ag.Needs}
}

// needsOfAgent is what a saved agent needs of a machine, by what it keeps of
// its package as it was made, and its own needs. One that keeps nothing is held
// to nothing: it shows whether the names its package in this release needs are
// there, as before, and note says what else the package has come to need.
func (a *API) needsOfAgent(ag agents.Agent) (list []needs.RunnerNeed, note string) {
	if held := heldTo(ag); len(held) > 0 {
		return queue.NeedsOf(held, ag.Harness), ""
	}
	if ag.From == nil {
		return nil, ""
	}
	p := a.cfg.Packages.MadeFrom(ag.From)
	if p.Needs == nil {
		return nil, ""
	}
	var more []needs.RunnerNeed
	for _, n := range p.Needs.Runner {
		_, isHarness := harness.Get(n.Name)
		switch {
		case isHarness && n.Name != ag.Harness:
		case n.OS != "" || n.Version != "":
			more = append(more, n)
		default:
			list = append(list, n)
		}
	}
	if len(more) > 0 && p.Version != ag.From.Version {
		say := func(what string) string {
			return fmt.Sprintf("Package %s is now version %d and needs %s. This agent, made from version %d, is not held to it; make it again from the package to be.",
				p.Package, p.Version, what, ag.From.Version)
		}
		if note = say(needs.What(more)); len(note) > event.ErrorLineMax {
			note = say("more of a machine")
		}
	}
	return list, note
}

// needsWhy is why no machine there for c can run the turn c asked for, or the session c
// opens, when that is what err says: with what is needed when c may read the agent, and
// with the agent and the machine named when c may list that machine too. "" for err's own
// words, which are for anybody. An answer
// that goes into the record has those: others read it there.
func (a *API) needsWhy(c *caller, err error) string {
	var unmet *queue.NeedsError
	if !errors.As(err, &unmet) || c.saved {
		return ""
	}
	v, failed := a.machinesFor(c, "listRunners")
	if failed != nil {
		return ""
	}
	unmet = unmet.For(v.has, v.names)
	if !a.seesAgent(c, unmet.Agent()) {
		return unmet.Error()
	}
	if on := unmet.Machine(); on != "" && !v.names(on) || !listsMachines(c) {
		return unmet.Unnamed()
	}
	return unmet.Named()
}

// MachineRefusal is a machine an agent cannot run on, and why.
type MachineRefusal struct {
	Machine string `json:"machine" doc:"The machine's id, as GET /api/v0/runners lists it."`
	Why     string `json:"why" doc:"What the machine lacks and what to do, in the words a turn or a new session there is refused with: one or two sentences of at most 300 bytes for a person."`
}

// cannotRunOn is each machine ag cannot run on, for c to read, who may read ag. A
// key that may not list the machines is told none.
func cannotRunOn(c *caller, ag agents.Agent, found func() (machinesNow, error)) (out []MachineRefusal) {
	if len(heldTo(ag)) == 0 || !listsMachines(c) {
		return nil
	}
	on, err := found()
	if err != nil {
		return nil // why says that they could not be read (needsNow)
	}
	for _, no := range queue.MachineRefusals(AgentSpec(ag), agentNeeds(ag), on.all, on.now) {
		if on.names(no.Machine()) {
			out = append(out, MachineRefusal{Machine: no.Machine(), Why: no.For(on.has, on.names).Named()})
		}
	}
	return out
}

// mayOpenOn asks queue.PlaceRefusal of a session of ag in the place w, or in the
// scratch of owner: a session opens on no machine that its turns would be refused
// on. false once it has answered why not, as a turn there is (answerQueued).
func (a *API) mayOpenOn(w http.ResponseWriter, c *caller, ag agents.Agent, at store.Workspace, owner ids.SessionID) bool {
	if a.cfg.Queue == nil {
		return true
	}
	spec := AgentSpec(ag)
	placeOn(&spec, at, owner)
	err := a.cfg.Queue.PlaceRefusal(queue.DefaultTeam, spec, agentNeeds(ag))
	if err == nil {
		return true
	}
	if why, code := a.whyRefused(c, err); why != "" {
		writeError(w, code, firstNonEmpty(a.needsWhy(c, err), why))
	} else {
		a.internal(w)
	}
	return false
}

// seesAgent says c may read the saved agent id, by either read, so an answer about
// something else may say what it needs. Not one that goes into the record (saved):
// others read it there. Every such answer asks this.
func (a *API) seesAgent(c *caller, id ids.AgentID) bool {
	if a.cfg.Agents == nil || c.saved {
		return false
	}
	_, err := a.cfg.Agents.Get(id)
	return err == nil && (c.keeps("getAgent", c.agent(id)) || c.keeps("listAgents", c.agent(id)))
}

// turnNeeds is what all the turns of an agent made from p need, on the harness
// p gives it. known is false while its maker picks the harness, so which of those
// p lists it needs is not known yet. A package of another kind needs all it lists.
func turnNeeds(p packages.Package) (list []needs.RunnerNeed, known bool) {
	name, _ := p.Spec["harness"].(string)
	switch {
	case strings.Contains(name, "$inputs"):
		return nil, false
	case p.Kind != packages.KindAgent || name == "":
		return p.Needs.Runner, true
	}
	return queue.NeedsOf(p.Needs.Runner, name), true
}

// machinesNow are the runners seen within queue.RunnerFresh of now, and all of them: those
// there for the caller it was read for.
type machinesNow struct {
	*machineView
	near, all []queue.Runner
	now       time.Time
}

func (m machinesNow) place(list []needs.RunnerNeed) queue.Placement {
	return queue.PlaceTurn(list, "", m.near, m.now)
}

// lacks says that no machine of m has n, and how to get it, in the package's own
// words: those for the one system m's machines run, when they run one and named
// says the reader may know it. While none is connected, or one that may have it
// has joined and never ran, it says that instead (queue.NotRunning).
func (m machinesNow) lacks(n needs.RunnerNeed, named bool) string {
	goos := ""
	for i, r := range m.near {
		if !named {
			break
		}
		if r.Caps == nil || i > 0 && r.Caps.OS != goos {
			goos = ""
			break
		}
		goos = r.Caps.OS
	}
	why := "no connected runner reports " + n.Name
	switch {
	case n.OS != "":
		why = "no connected machine runs " + n.What()
	case n.Version != "":
		why = "no connected machine has " + n.What()
	}
	if off := queue.NotRunning([]needs.RunnerNeed{n}, m.all, m.now, named); off != "" {
		if len(m.near) == 0 {
			return off
		}
		return why + ". " + off
	}
	how := n.On(goos).How
	if h, ok := harness.Get(n.Name); ok && how == "" {
		how = "Install " + h.Info().InstallHint()
	}
	if how != "" {
		why += ". " + how
	}
	return why
}

// onRunners reads the runners there for c, and those seen within queue.RunnerFresh: once,
// when first asked for, and it waits for no report.
func (a *API) onRunners(c *caller) func() (machinesNow, error) {
	return sync.OnceValues(func() (machinesNow, error) {
		m := machinesNow{now: a.cfg.Now()}
		if a.cfg.Queue == nil {
			return m, nil
		}
		all, err := a.cfg.Queue.Runners(queue.DefaultTeam)
		if err != nil {
			return m, err
		}
		if m.machineView, err = a.machinesFor(c, "listRunners"); err != nil {
			return m, err
		}
		m.all = m.rows(all)
		m.near = queue.Connected(m.all, m.now)
		return m, c.failed()
	})
}

// integrationNeeds is needsNow of rec, kept, by the package that makes it.
func (a *API) integrationNeeds(c *caller, rec integration.Record) string {
	p, _ := a.cfg.Packages.Get(packages.KindIntegration, rec.Name)
	_, why := a.needsNow(c, p, &rec, a.onRunners(c))
	return why
}
