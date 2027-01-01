package queue

// Where a turn may run, by what its agent needs of a machine (package needs).
// An agent made from a package keeps the needs of the version it was made from
// (from.needs in its row), and may have needs of its own (needs in its row,
// 0.8.2): its turns are placed by both, joined into one list (needs.Join). An
// agent with neither has none.
//
// One rule, Runner.Has read by needs.Unmet, and PlaceTurn over the machines a
// turn may run on, decides five things, so none can say another thing than the
// rest: which runner takes the turn, whether the turn is refused as it is asked
// for, and a session as it is opened (PlaceRefusal), why one that waits does,
// whether the API shows a need as met (TestOneRulePlacesATurn), and which
// machines it says an agent cannot run on (MachineRefusals).
//
// Prior art: Nomad's version constraint and Kubernetes' node affinity place
// work by what a node says of itself, and leave it waiting when none fits. We
// take both, and differ in one thing: what no machine has is refused at once,
// since here a person asked and can be told.

import (
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"modernc.org/sqlite"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/harness"
	"github.com/staysup/agentbus/ids"
	"github.com/staysup/agentbus/needs"
)

// agentNeeds is, in SQL, the agent of job j when it has needs, its package's or
// its own, as an, by the index agents_needs. The index is named, since SQLite otherwise finds the
// agent by its id and reads its whole row, role and all, for each queued turn
// (2026-12-29: 50 us more a take, measured with a role of 15 KB).
const agentNeeds = `agents an INDEXED BY agents_needs WHERE an.id = json_extract(j.spec, '$.agent_id') AND (json_extract(an.data, '$.from.needs') IS NOT NULL OR json_extract(an.data, '$.needs') IS NOT NULL)`

// needsTake: a turn whose agent has needs goes only to a runner whose machine
// has them all, by the one rule (hasNeeds). A turn with none reads nothing but
// that its agent is not in the index (BenchmarkTake200).
var needsTake = `NOT EXISTS (SELECT 1 FROM ` + agentNeeds + ` AND NOT agentbus_needs(json_extract(an.data, '$.from.needs'), json_extract(an.data, '$.needs'), json_extract(j.spec, '$.agent'),
	json_extract(r.caps, '$.os'), json_extract(r.caps, '$.clis'), r.labels,
	(SELECT json_group_array(ml.label) FROM machine_labels ml WHERE ml.team = r.team AND ml.removed IS NULL AND ml.machine = ` + machineColOf("r") + `),
	r.reported, r.probe_ms, r.protocol_at, ` + nowParam + `))`

// SQL cannot compare versions, so the take calls the rule in Go. Every
// connection to SQLite in this program has the function: it is registered
// before any is opened.
func init() {
	sqlite.MustRegisterDeterministicScalarFunction("agentbus_needs", 11, func(_ *sqlite.FunctionContext, args []driver.Value) (driver.Value, error) {
		return hasNeeds(args), nil
	})
}

// hasNeeds says the runner of needsTake's arguments has what they need. The
// runner asks for work as it is called, so it is connected. A value that is not
// as this package wrote it meets nothing: the turn waits.
func hasNeeds(args []driver.Value) bool {
	text := func(i int) []byte { s, _ := args[i].(string); return []byte(s) }
	number := func(i int) int64 { n, _ := args[i].(int64); return n }
	var from, own []needs.RunnerNeed
	now := fromNanos(number(10))
	r := Runner{Seen: now, ProbeEvery: time.Duration(number(8)) * time.Millisecond, Caps: &Capabilities{OS: string(text(3))}}
	if args[0] != nil && json.Unmarshal(text(0), &from) != nil || args[1] != nil && json.Unmarshal(text(1), &own) != nil ||
		args[4] != nil && json.Unmarshal(text(4), &r.Caps.CLIs) != nil ||
		json.Unmarshal(text(5), &r.Labels) != nil || json.Unmarshal(text(6), &r.SetLabels) != nil {
		return false
	}
	if args[7] != nil {
		r.Reported = fromNanos(number(7))
	}
	if args[9] != nil {
		r.ProtocolAt = fromNanos(number(9))
	}
	missing, unknown := needs.Unmet(NeedsOf(needs.Join(from, own), string(text(2))), r.Has(now))
	return len(missing)+len(unknown) == 0
}

func isHarness(name string) bool {
	_, ok := harness.Get(name)
	return ok
}

// NeedsOf is what a turn on the harness named on needs of list, its agent's
// package's needs joined with its own (needs.Join): all but another harness, since a person changed the agent's
// or the package lists each it can take. The harness itself is one of them,
// listed or not, so an agent with needs is placed by them alone (harnessTake),
// also once a person changed it from the only harness its package lists.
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
	if len(list) > 0 && !own && isHarness(on) {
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
	if r.Never(now) {
		m.Unread = func(string) bool { return true } // it has said nothing yet
		return m
	}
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
	// Refuse: there are machines, and none has everything, by what each last
	// reported. With neither, the turn waits: for one that has everything and is away (away),
	// or for one that has not said (unsaid).
	Refuse bool

	list   []needs.RunnerNeed
	tied   bool
	on     *Runner            // the one machine it is tied to, nil when that has no row
	has    needs.Machine      // on's
	lacks  []needs.RunnerNeed // what on does not have, or no machine by itself has
	away   []Runner
	unsaid []needs.RunnerNeed
	// never is a machine that may have everything, and joined and never ran;
	// noMachine says no machine has joined. now is when it was placed.
	never     *Runner
	noMachine bool
	now       time.Time
	// others are the connected machines that have everything, beside the one it is
	// tied to.
	others []Runner
	// all is what it was placed over, and names, set by For, which machines its reader
	// may be told the name of: nil for each.
	all   []Runner
	names func(machine string) bool

	// Agent is whose needs they are, and Private says no list of packages shows them
	// all: they came in a package file of the person's own, or some are the agent's
	// own. Only who may read the agent is told them.
	Agent   ids.AgentID
	Private bool
	// own says some of list is the agent's own, which no list of packages shows:
	// a sentence with no room for what is needed sends the reader to the agent.
	own bool
}

// PlaceTurn places a turn that needs list over all, the team's runner rows. tied is
// the machine that alone may run it, "" for any.
func PlaceTurn(list []needs.RunnerNeed, tied string, all []Runner, now time.Time) Placement {
	p := Placement{list: list, tied: tied != "", now: now, all: all}
	if len(list) == 0 {
		p.Run = true
		return p
	}
	had := map[int]bool{} // the needs some machine has
	missed := false       // a machine it may run on lacks something
	machines := turnMachines(all)
	for _, r := range machines {
		has := r.Has(now)
		missing, unknown := needs.Unmet(list, has)
		if p.tied && r.MachineID() != tied {
			if len(missing)+len(unknown) == 0 && r.connected(now) {
				p.others = append(p.others, r)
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
			if p.never == nil && r.Never(now) {
				p.never = &r
			}
		case r.connected(now):
			p.Run = true
		default:
			p.away = append(p.away, r)
		}
		for i, n := range list {
			if m, _ := needs.Unmet([]needs.RunnerNeed{n}, has); len(m) == 0 {
				had[i] = true
			}
		}
	}
	p.noMachine = len(machines) == 0
	if p.tied && p.on == nil || p.noMachine {
		p.unsaid = list // its machine has not reported yet, or none has joined
	}
	p.Refuse = missed && !p.Run && len(p.away) == 0 && p.unsaid == nil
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
// words. A thing no runner looks for is there once a label says so, as is a
// version a runner cannot tell (label). One with no short words and no version may be no
// program at all, such as always-on: only its label is spoken of.
func getting(thing needs.RunnerNeed, place string, label bool) [3]string {
	plain := "Install " + thing.Name
	short := strings.TrimRight(thing.Short, ". ")
	if short == "" && thing.Version == "" && !isHarness(thing.Name) {
		say := "Set the label " + thing.Name + " " + place + " that should run it."
		if place == "there" {
			say = "Set the label " + thing.Name + " on that machine if it should run it."
		}
		return [3]string{say, say, say}
	}
	if short == "" {
		short = plain
	}
	set := ""
	if label || !isHarness(thing.Name) {
		set = ", then set the label " + thing.Name
		if thing.Version != "" {
			set += "@<version>"
		}
		set += " on that machine"
	}
	page := ""
	if thing.URL != "" {
		page = " (" + thing.URL + ")"
	}
	return [3]string{short + " " + place + page + set + ".", short + " " + place + set + ".", plain + " " + place + set + "."}
}

// For is p as a reader is told it, for whom has says which machines are there, and names
// which it may be told the name of. Whether the turn runs is p's own: a turn that is placed
// on a machine the reader is not told of waits for nothing. What is said of a turn that may
// go to any machine is of those there for the reader; one that is tied says what its own
// machine lacks, and names it to who may know it.
func (p Placement) For(has, names func(machine string) bool) Placement {
	if !p.tied && !p.Run {
		to := PlaceTurn(p.list, "", slices.DeleteFunc(slices.Clone(p.all), func(r Runner) bool { return !has(r.MachineID()) }), p.now)
		to.Agent, to.Private, to.own = p.Agent, p.Private, p.own
		p = to
	}
	p.names = names
	return p
}

// told says p's reader may be told r's name.
func (p Placement) told(r Runner) bool { return p.names == nil || p.names(r.MachineID()) }

// NoneWhy says that no machine has what p's turn needs, and how to get it.
// machine is what it says has none: machine, or connected machine. It names no
// machine.
func (p Placement) NoneWhy(machine string) string {
	return p.none("No "+machine+" has "+needs.What(p.lacks)+". ", "No "+machine+" has all that is needed. ")
}

// listed ends a sentence with no room for what is needed: a person reads it
// there in full.
const listed = "The list of packages says what, and how to get it."

// ownListed is listed for an agent with needs of its own, which the agent
// shows, and no list of packages.
const ownListed = "The agent's needs say what, and how to get it."

// listed is what ends a sentence of p with no room for what is needed.
func (p Placement) listed() string {
	if p.own {
		return ownListed
	}
	return listed
}

// whose is who needs what p's turn needs, as a short sentence says it: the
// agent's package, or the agent when it has needs of its own.
func (p Placement) whose(agent string) string {
	switch {
	case p.own:
		return agent
	case agent == "it":
		return "its package"
	}
	return agent + "'s package"
}

// private ends a sentence for one who may not be told what is needed (Placement.Private).
const private = "What it needs is shown to whoever may read the agent."

func (p Placement) none(head, short string) string {
	thing, _ := thingOf(p.lacks)
	_, goos := thingOf(p.list)
	place := "on a machine"
	if goos != "" {
		place = "on a " + needs.OSWord(goos) + " machine"
	}
	if thing.Name == "" {
		return fits(head+"Connect a "+needs.OSWord(goos)+" machine.", short+p.listed())
	}
	if goos != "" {
		thing = thing.On(goos)
	}
	get := getting(thing, place, false)
	return fits(head+get[0], head+get[1], head+get[2], short+p.listed())
}

// lack is what the machine a turn is tied to does not have, as the end of a
// sentence about its agent or package, and how to get it, at three lengths. It
// says nothing of the machine but what is missing when it is not named.
func (p Placement) lack(named bool) (needsWhat string, get [3]string) {
	name := "that machine"
	if named = named && p.told(*p.on); named {
		name = p.on.Name
	}
	thing, goos := thingOf(p.lacks)
	if goos != "" {
		on := "a " + needs.OSWord(goos) + " machine"
		get = [3]string{"Start a new session on " + on + ".", "Start a new session on " + on + ".", "Start a new session on " + on + "."}
		if named {
			if i := slices.IndexFunc(p.others, p.told); i >= 0 {
				get[0] = "Start a new session on " + on + ", such as " + p.others[i].Name + "."
			}
			return "needs " + needs.OSWord(goos) + ", and " + name + " runs " + needs.OSWord(p.has.OS) + ". ", get
		}
		return "needs " + needs.OSWord(goos) + ", which " + name + " does not run. ", get
	}
	if !named {
		// The words for one system would tell which the machine runs.
		_, want := thingOf(p.list)
		return "needs " + thing.What() + ", which " + name + " does not have. ", getting(thing.On(want), "there", false)
	}
	versions, there := p.has.Versions(thing.Name)
	get = getting(thing.On(p.has.OS), "there", there && len(versions) == 0)
	switch {
	case len(versions) > 0:
		return "needs " + thing.What() + ", and " + name + " has " + strings.Join(versions, " and ") + ". ", get
	case there:
		return "needs " + thing.What() + ", and " + name + " does not say which version it has. ", get
	}
	return "needs " + thing.What() + ", which " + name + " does not have. ", get
}

// WaitWhy is why a turn placed as p waits for its needs, "" when they do not
// hold it: a connected machine has them, or the one it is tied to does and is
// away, as any turn waits for. named says it may name machines and say what is
// on them, reads that the reader may read the agent.
func (p Placement) WaitWhy(named, reads bool) string {
	why := p.waitWhy(named)
	if why != "" && p.Private && !reads {
		return "Waits: no machine it may run on is known to have all that its agent needs now. " + private
	}
	return why
}

func (p Placement) waitWhy(named bool) string {
	what := needs.What(p.list)
	short := "Waits: no machine it may run on has all that " + p.whose("its agent") + " needs. "
	switch {
	case p.Run:
		return ""
	case p.tied && len(p.lacks) > 0:
		lack, get := p.lack(named)
		return fits("Waits: its agent "+lack+get[0], "Waits: its agent "+lack+get[1], "Waits: its agent "+lack+get[2], short+p.listed())
	case p.never != nil && len(p.away) == 0:
		why := p.never.neverWhy(p.now, named && p.told(*p.never))
		return fits("Waits: its agent needs "+needs.What(p.unsaid)+". "+why, "Waits. "+why, why)
	case p.noMachine && !p.tied:
		return fits("Waits: its agent needs "+needs.What(p.unsaid)+". "+NoMachine, "Waits. "+NoMachine)
	case p.tied && p.unsaid != nil:
		const end = ", and its machine has not said yet whether it has it."
		return fits("Waits: its agent needs "+needs.What(p.unsaid)+end, "Waits: its machine has not said yet what it has, and "+p.whose("its agent")+" needs something of it.")
	case p.tied:
		return ""
	case len(p.away) > 0:
		who, do := "Each machine that has it is", "start the runner of one."
		if i := slices.IndexFunc(p.away, p.told); !named || i < 0 {
		} else if first := p.away[i].Name; len(p.away) == 1 {
			who, do = first+" has it and is", "start its runner."
		} else {
			who = first + " and " + strconv.Itoa(len(p.away)-1) + " more have it and are"
		}
		return fits("Waits: its agent needs "+what+". "+who+" offline: "+do, "Waits: each machine that has what "+p.whose("its agent")+" needs is offline: start the runner of one.")
	case p.unsaid != nil:
		return fits("Waits: its agent needs "+needs.What(p.unsaid)+", and no machine has said yet that it has it.", "Waits: no machine has said yet that it has what "+p.whose("its agent")+" needs.")
	}
	return p.none("Waits: no machine has "+needs.What(p.lacks)+", which its agent needs. ", short)
}

// NeedsError: a turn somebody asks for, or a session they open, that no machine it may run on can run,
// by what its agent's package needs.
type NeedsError struct {
	name    string // the agent's
	pkg     string
	implied bool // what is missing is not of its package's list: its harness, or the agent's own
	own     bool // what is missing is the agent's own, and not of its package's list
	place   Placement
}

// Agent is the agent's id, for whether the caller may read it.
func (e *NeedsError) Agent() ids.AgentID { return e.place.Agent }

// For is e as a reader is told it (Placement.For).
func (e *NeedsError) For(has, names func(machine string) bool) *NeedsError {
	to := *e
	to.place = e.place.For(has, names)
	return &to
}

// Machine is the id of the one machine it is about, "" when it is about them all.
func (e *NeedsError) Machine() string {
	if e.place.on == nil {
		return ""
	}
	return e.place.on.MachineID()
}

// Error names no agent, no package and no machine, and says nothing of what a
// machine has but that the need is not met: it is for a caller who may not read
// them, and for the record, where others read it. It says nothing of what a
// package file, or the agent itself, needs either (Placement.Private).
func (e *NeedsError) Error() string {
	switch {
	case !e.place.Private:
		return e.Unnamed()
	case e.place.tied:
		return "This agent cannot run on its session's machine, which lacks something the agent needs. " + private
	}
	return "No machine has all that this agent needs. " + private
}

// Unnamed is Error for a caller who may read the agent but no machine: with what
// is needed, wherever the needs came from.
func (e *NeedsError) Unnamed() string {
	p := e.place
	all := "No machine has all that " + p.whose("this agent") + " needs. "
	if !p.tied {
		return p.none("No machine has "+needs.What(p.lacks)+", which this agent needs. ", all)
	}
	lack, get := p.lack(false)
	head := "This agent cannot run on its session's machine: it " + lack
	return fits(head+get[0], head+get[1], head+get[2], "This agent cannot run on its session's machine, which lacks something "+p.whose("it")+" needs. "+p.listed())
}

// Named is Error with the agent, its package and the machine named, and what
// the machine has.
func (e *NeedsError) Named() string {
	p := e.place
	of := " (package " + e.pkg + ")"
	if e.pkg == "" || e.own {
		of = ""
	}
	if !p.tied {
		return p.none("No machine has "+needs.What(p.lacks)+", which "+e.name+" needs"+of+". ", "No machine has all that "+e.name+" needs"+of+". ")
	}
	lack, get := p.lack(true)
	head := e.name + " cannot run on " + p.on.Name + ": its package " + e.pkg + " " + lack
	if e.implied {
		head = e.name + " cannot run on " + p.on.Name + ": it " + lack
	}
	nameless, _ := p.lack(false)
	head2 := e.name + " cannot run on its session's machine: it " + nameless
	last := e.name + " cannot run on its session's machine, which lacks something its package " + e.pkg + " needs. " + listed
	if p.own || e.pkg == "" {
		last = e.name + " cannot run on its session's machine, which lacks something it needs. " + p.listed()
	}
	return fits(head+get[0], head+get[1], head2+get[2], last)
}

// needy is a turn whose agent has needs: what they are for its harness, and
// what a sentence calls the agent and its package.
type needy struct {
	turn, agent, name, pkg string
	file                   bool // from a package file (Placement.Private)
	list                   []needs.RunnerNeed
	// from are its package's needs, as the agent keeps them, and own the
	// agent's own: list is not its package's alone when own has any.
	from, own []needs.RunnerNeed
}

// needyOfLists is n with its needs, its package's (from) and its own, for a
// turn on the harness named on.
func needyOfLists(n needy, from, own []needs.RunnerNeed, on string) needy {
	n.from, n.own = from, own
	n.list = NeedsOf(needs.Join(from, own), on)
	return n
}

// placed is PlaceTurn of n, with whose needs they are.
func (n needy) placed(tied string, all []Runner, now time.Time) Placement {
	p := PlaceTurn(n.list, tied, all, now)
	p.Agent, p.own = ids.AgentID(n.agent), len(n.own) > 0
	p.Private = n.file || p.own
	return p
}

// needyOf are those of turns whose agent has needs.
func needyOf(db reader, team string, turns []string) ([]needy, error) {
	arg, err := json.Marshal(turns)
	if err != nil {
		return nil, fmt.Errorf("queue: read needs: %w", err)
	}
	rows, err := db.Query(`SELECT j.turn, an.id, COALESCE(json_extract(an.data, '$.name'), an.id), COALESCE(json_extract(an.data, '$.from.package'), ''),
		COALESCE(json_extract(an.data, '$.from.source') = 'file', 0), json_extract(an.data, '$.from.needs'), json_extract(an.data, '$.needs'), COALESCE(json_extract(j.spec, '$.agent'), '')
		FROM json_each(?) t CROSS JOIN jobs j INDEXED BY jobs_turn ON j.turn = t.value AND j.team = ? CROSS JOIN `+agentNeeds, string(arg), team)
	if err != nil {
		return nil, fmt.Errorf("queue: read needs: %w", err)
	}
	defer rows.Close()
	var out []needy
	for rows.Next() {
		var n needy
		var fromText, ownText sql.NullString
		var on string
		if err := rows.Scan(&n.turn, &n.agent, &n.name, &n.pkg, &n.file, &fromText, &ownText, &on); err != nil {
			return nil, fmt.Errorf("queue: read needs: %w", err)
		}
		var from, own []needs.RunnerNeed
		if fromText.Valid && json.Unmarshal([]byte(fromText.String), &from) != nil || ownText.Valid && json.Unmarshal([]byte(ownText.String), &own) != nil {
			return nil, fmt.Errorf("queue: read the needs of agent %s", n.agent)
		}
		out = append(out, needyOfLists(n, from, own, on))
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("queue: read needs: %w", err)
	}
	return out, nil
}

// needsRefusal is the *NeedsError of turn, whose job is written in tx, when no
// machine it may run on has what its agent's package needs, nor may have it.
func (q *Queue) needsRefusal(tx reader, team, turn string) error {
	of, err := needyOf(tx, team, []string{turn})
	if err != nil || len(of) == 0 {
		return err
	}
	n := of[0]
	tied, err := fixedMachines(tx, team, []string{turn})
	if err != nil {
		return err
	}
	all, err := runnersOf(tx, team)
	if err != nil {
		return err
	}
	if no := n.refused(tied[turn], all, q.now()); no != nil {
		return no
	}
	return nil
}

// refused is why n's turn runs on none of the machines it may run on, nil when
// one can or may yet.
func (n needy) refused(tied string, all []Runner, now time.Time) *NeedsError {
	p := n.placed(tied, all, now)
	if !p.Refuse {
		return nil
	}
	// The sentence names the package only for a need the package lists: the
	// agent's harness, which it may not list, and the agent's own are its own.
	thing, goos := thingOf(p.lacks)
	said := thing
	if goos != "" {
		said = needs.RunnerNeed{OS: goos}
	}
	implied := !slices.ContainsFunc(n.from, said.Same)
	return &NeedsError{name: n.name, pkg: n.pkg, implied: implied, own: implied && slices.ContainsFunc(n.own, said.Same), place: p}
}

// AgentNeeds is what a saved agent needs of a machine: from, the package it was
// made from (nil for none), and own, its own needs.
type AgentNeeds struct {
	From *event.PackageRef
	Own  []needs.RunnerNeed
}

// needyAs is a turn that is no job: turn says its agent and its harness, and of
// what its agent needs. ok is false when it needs nothing.
func needyAs(turn Spec, of AgentNeeds) (n needy, ok bool) {
	var from []needs.RunnerNeed
	n = needy{agent: string(turn.AgentID), name: turn.AgentName}
	if of.From != nil {
		from, n.pkg, n.file = of.From.Needs, of.From.Package, of.From.Source == "file"
	}
	if len(from)+len(of.Own) == 0 {
		return needy{}, false
	}
	return needyOfLists(n, from, of.Own, turn.Harness), true
}

// PlaceRefusal is the *NeedsError that turn, of an agent that needs of, would be
// refused with where it names its place, before there is such a turn. It is nil for
// a place on no machine yet: the machine that takes its first turn has what it needs.
func (q *Queue) PlaceRefusal(team string, turn Spec, of AgentNeeds) error {
	n, ok := needyAs(turn, of)
	if !ok {
		return nil
	}
	var tied string
	if err := q.rd.QueryRow(`SELECT COALESCE(`+workMachine("?1", "?2", "?3")+`, '')`, team, string(turn.Workspace), turn.Machine).Scan(&tied); err != nil {
		return fmt.Errorf("queue: read a place's machine: %w", err)
	}
	if tied == "" {
		return nil
	}
	all, err := runnersOf(q.rd, team)
	if err != nil {
		return err
	}
	if no := n.refused(tied, all, q.now()); no != nil {
		return no
	}
	return nil
}

// MachineRefusals is why turn, of an agent that needs of, cannot run on each
// machine of all that it cannot run on: what it would be refused with there.
func MachineRefusals(turn Spec, of AgentNeeds, all []Runner, now time.Time) (out []*NeedsError) {
	n, ok := needyAs(turn, of)
	if !ok {
		return nil
	}
	for _, r := range machineRows(all) {
		if no := n.refused(r.MachineID(), all, now); no != nil {
			out = append(out, no)
		}
	}
	return out
}

// Placements is where each of turns whose agent has needs may run, by turn id,
// all placed over one read of the team's machines. The rest are not in it.
func (q *Queue) Placements(team string, turns []string) (map[string]Placement, error) {
	of, err := needyOf(q.rd, team, turns)
	if err != nil || len(of) == 0 {
		return nil, err
	}
	tied, err := fixedMachines(q.rd, team, turns)
	if err != nil {
		return nil, err
	}
	all, err := runnersOf(q.rd, team)
	if err != nil {
		return nil, err
	}
	out := map[string]Placement{}
	for _, n := range of {
		out[n.turn] = n.placed(tied[n.turn], all, q.now())
	}
	return out, nil
}
