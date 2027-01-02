package api

// What a decision is asked of, and who made it (policy/sight.go).
//
// An object is made here alone, and of an agent, an automation or a session only from
// its typed id: who made a thing is found by that id and by nothing else. A name is used
// again, and one agent may be named as another's id reads. So a name typed in a request
// is read as one id once, at the way in (agentOf, liveAutomation), and a name the record
// holds with no id is read as every id that had it (agentsCalled, automationsCalled).
// Nothing takes a name and answers a maker: the compiler refuses it, and
// TestOnlySightSaysWhatAnObjectIs keeps the making of objects in this file. Kubernetes
// does so too: an ownerReference holds the owner's UID, since its name may come back.
//
// A policy's line names an agent or an automation by its name (Agent::Codex). That name
// is the object's words. It is for the lines alone, and says nothing of who made it. The
// object of a thing its reader does not see holds the id the reader sent and no name
// (caller.told): whatever is then decided, answered or recorded of it is as of a thing
// that is not there.
//
// A thing is asked about once, in every form a line may name it by, and its constructor
// finds them all: a caller gives an id and no name. So what a line skips or forbids in one
// form is skipped and forbidden however it was asked for.
//
// Who made a thing is read from the record and the keys once per request, and in one
// read for a list (sight.know), never once per row. A root is asked nothing and reads
// nothing.

import (
	"cmp"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"slices"
	"strings"

	"github.com/staysup/agentbus/agents"
	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/ids"
	"github.com/staysup/agentbus/policy"
	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/store"
)

// Why a route is open: decided by lines alone, whoever made what it is of.
const (
	// openShared: a folder, a setting, a tool, a package, a model, a secret or an
	// integration, which record no maker, and the read of a machine, which every key has.
	openShared = "one for the whole control"
	// openCarries: a transport, whose calls are routes or name an integration.
	openCarries = "each call it carries is decided on its own"
	// openNothing: it holds nothing any key made.
	openNothing = "it names nothing a key made"
)

// What the routes' descriptions say of sight and of a share.
const (
	machineDoc = "A machine belongs to the key it joined with (key_id) and to every key above that one. Only those, and a key with an allow line for the act on a tree the machine is in (on Tree::key_...), may change it: another key gets 403, and 404 for a machine that is not in its list. "
	sightDoc   = "A key sees what it and the keys below it made, and nothing else: another key's, and that key itself, is left out here, and by its id it is answered as one that is not there (404). An agent also sees what the key that made it made itself, so the agents of one key see each other. The key that made a thing shares it with the keys below by an allow line with an on that names it, and a line on a key's tree (on Tree::key_...) shows its holder all that this key and the keys below it made. The root key sees everything."
	shareDoc   = "An allow line with an on, on the key that made an agent, a session, an automation or a key, also shares it with every key below, for the action it names: read on Agent::Codex shows Codex, and startTurn on Agent::Codex lets it be asked. A line with no on shares nothing, and on any other key a line with an on only narrows. " +
		"A line on Tree::<a key's id> is the other way round: it gives the key that holds it, and no key below it, that action on all that the named key and every key below it made or will make. It counts only while the key above its holder sees that whole tree too, and the named key is live. "
)

// checkOpen says why rt is refused, or "": a route of an agent, a session, an automation,
// a key or a change of a machine is held by its maker and is never open, and any other says why it is.
func checkOpen(rt route) string {
	held := policy.Held(policy.Named(rt.res, "x")) || rt.in != inNone
	switch {
	case held && rt.open != "":
		return "is held by who made its thing, and says it is open"
	case !held && rt.open == "":
		return "must say why it is open: it names no agent, session, automation, key or machine"
	}
	return ""
}

// own is a thing no key is asked about, and no key's: a command, or one that is not there.
// What is the caller's, or is being made by it, is mine.
var own = &policy.Made{Own: true}

// mine is who made what is c's own, or what it is making, which belongs to its key.
func (c *caller) mine() *policy.Made {
	m := &policy.Made{Own: true}
	for _, k := range c.Chain {
		m.Of = append(m.Of, k.Key)
	}
	return m
}

// opened is m, of a thing c reads whoever made it, whose lines are asked all the same.
func opened(m *policy.Made) *policy.Made {
	if m == nil {
		return own
	}
	return &policy.Made{Own: true, Of: m.Of}
}

// namesTree says a line c acts under names a key's whole tree, so who made a thing is asked
// even where it else is not.
func (c *caller) namesTree() bool { return policy.NamesTree(c.Chain) }

// asksNone says no line and no sight asks c who made a thing: a root with no line on a tree.
func (c *caller) asksNone() bool { return policy.SeesAll(c.Chain) && !c.namesTree() }

// object is what a question is of: the words a line may call it by, and who made it, by
// its id. The zero object is no typed one, such as the settings.
type object struct {
	words, also string
	made        *policy.Made
}

// question is one act on one object, as c.Decide takes it.
type question struct {
	do    string
	level policy.Level // of a use alone
	of    object
}

// ask is q as policy takes it, with the key tree when a line of c names a tree.
func (c *caller) ask(q question) policy.Ask {
	ask := policy.Ask{Action: q.do, Level: q.level, On: q.of.words, Also: q.of.also, Made: q.of.made}
	if c.kept() && c.namesTree() {
		if t, err := c.sight.keys(); err != nil {
			c.sight.fail(err)
		} else {
			ask.Keys = t
		}
	}
	return ask
}

// every is each thing of typ, as a list asks before it asks of each.
func every(typ string) object { return object{words: policy.Every(typ)} }

// fresh is a thing of typ being made that has no name yet, and making one that has.
func fresh(typ string) object { return object{words: policy.New(typ)} }
func (c *caller) making(typ, name string) object {
	return object{words: policy.Named(typ, name), made: c.mine()}
}

// absent is a thing of typ no id is known for. Only a root is told so by its lines: any
// other is answered that it is not there.
func absent(typ, name string) object { return object{words: policy.Named(typ, name)} }

// open is a thing whose maker is not asked (openShared), with its other name: an
// integration. One of a type that is held is as one that is absent.
func open(typ, name, also string) object {
	o := object{words: policy.Named(typ, name)}
	if also != "" {
		o.also = policy.Named(typ, also)
	}
	return o
}

// told is o, or, when c does not see it, what it is to c: its id alone, and nobody's. Its
// name is not one c sent, and c's own lines, asked about it, would tell it. That it is
// hidden was decided by all its forms, so no line is asked of the id alone to show it.
func (c *caller) told(o object, typ, id string) object {
	if c.sees(o) {
		return o
	}
	return object{words: policy.Named(typ, id), made: &policy.Made{}}
}

// session is session id, or no typed object for "": a thing of a session is asked as it.
func (c *caller) session(id string) object {
	if id == "" {
		return object{}
	}
	o := object{words: policy.Named(policy.Session, id)}
	switch {
	case c.asksNone():
	case c.Session != "" && id == c.Session:
		return c.ownSession(id)
	case c.kept():
		o.made = c.sight.session(id)
	default:
		o.made = c.rootMade()
	}
	return o
}

// ownSession is session id, one c reads whoever made it: its own, or that of the turn that
// asked for its turn.
func (c *caller) ownSession(id string) object {
	o := object{words: policy.Named(policy.Session, id), made: own}
	if c.kept() && c.namesTree() {
		o.made = opened(c.sight.session(id))
	}
	return o
}

// ofKey is a thing of no session that key made, such as a timer. With shown, something else
// says c may be told of it, and only its lines are asked.
func (c *caller) ofKey(key string, shown bool) object {
	switch {
	case c.asksNone() || shown && !c.namesTree() || !c.kept() && shown:
		return object{}
	case key != "" && len(c.Chain) > 0 && key == c.Chain[len(c.Chain)-1].Key:
		return object{made: c.mine()}
	case key == "" || !c.kept():
		return object{made: &policy.Made{}}
	}
	m, err := c.sight.byKey(key)
	if err != nil {
		c.sight.fail(err)
		return object{made: &policy.Made{}}
	}
	if shown {
		m = opened(m)
	}
	return object{made: m}
}

// agent is agent id, a removed one too: by the name it has or had, and, once it is
// removed, by its id as well, since another may have its name. A command is no key's.
func (c *caller) agent(id ids.AgentID) object {
	o := object{words: policy.Named(policy.Agent, string(id))}
	if c.sight != nil && c.sight.a.cfg.Agents != nil {
		if name := c.sight.a.cfg.Agents.Name(id); name != "" {
			o.words = policy.Named(policy.Agent, name)
			if _, err := c.sight.a.cfg.Agents.Get(id); err != nil {
				o.also = policy.Named(policy.Agent, string(id))
			}
		}
	}
	switch {
	case c.asksNone():
	case agents.IsCommand(string(id)):
		o.made = own
	case c.kept():
		o.made = c.sight.agent(id)
	default:
		o.made = c.rootMade()
	}
	return c.told(o, policy.Agent, string(id))
}

// key is key id, one that has ended too: by its id to a line, and by its name. A key
// belongs to itself and to every key above it.
func (c *caller) key(id string) object {
	o := object{words: policy.Named(policy.KeyType, id)}
	if name := c.keyName(id); name != "" {
		o.also = policy.Named(policy.KeyType, name)
	}
	switch {
	case c.asksNone():
	case id != "" && id == ownKey(c):
		o.made = c.mine()
	case c.kept():
		o.made = c.sight.key(id)
	default:
		o.made = c.rootMade()
	}
	return c.told(o, policy.KeyType, id)
}

// keyName is the name of key id, for lines: a caller none of whose lines could name a key
// has none read.
func (c *caller) keyName(id string) string {
	if c.sight == nil || id == "" || policy.SeesAll(c.Chain) && policy.Everything(c.Chain) {
		return ""
	}
	if !c.kept() {
		name, err := c.sight.a.keyName(id)
		if err != nil {
			c.sight.fail(err)
		}
		return name
	}
	t, err := c.sight.keysWith(id)
	if err != nil {
		c.sight.fail(err)
	}
	return t.Name(id)
}

// machine is machine id, a removed one too: whose it is, queue says (MachineMade). It is
// by its id to a refusal, and no line names it. Every key that may list the machines sees
// it there while it is joined, so a refusal then says it is another key's, and hides only
// one that is in no list.
func (c *caller) machine(id ids.MachineID) object {
	o := object{words: policy.Named(policy.Machine, string(id))}
	switch {
	case c.asksNone():
	case !c.kept():
		o.made = c.rootMade()
	default:
		o.made = c.sight.machine(id)
		if o.made != nil && !c.saved && c.keeps("listRunners", c.readMachine(id)) {
			_, err := c.sight.a.cfg.Queue.Machine(queue.DefaultTeam, string(id))
			if err != nil && !errors.Is(err, queue.ErrNotFound) {
				c.sight.fail(err)
			}
			o.made.Shown = err == nil
		}
	}
	return o
}

// readMachine is machine id to a read of it, which asks nobody who added it: its lines alone
// decide, and one on a tree takes the machines of that tree.
func (c *caller) readMachine(id ids.MachineID) object {
	o := object{words: policy.Named(policy.Machine, string(id)), made: own}
	if id != "" && c.kept() && c.namesTree() {
		o.made = opened(c.sight.machine(id))
	}
	return o
}

// automation is the automation of, as the record or a request's name gave it, there or
// removed: its name is for the lines, and who added it is found by its id.
func (c *caller) automation(of *event.Automation) object {
	o := object{words: policy.Named(policy.Automation, of.Name)}
	switch {
	case c.asksNone():
	case !c.kept():
		o.made = c.rootMade()
	default:
		if m := c.sight.automation(of.ID); m != nil {
			o.words, o.made = policy.Named(policy.Automation, m.name), m.made
		}
	}
	return c.told(o, policy.Automation, string(of.ID))
}

// run is the run whose start is of: its automation to a line, and who it belongs to.
func (c *caller) run(of *event.Automation) object {
	o := object{words: policy.Named(policy.Automation, of.Name)}
	switch {
	case c.asksNone():
	case !c.kept():
		o.made = c.rootMade()
	default:
		o.made = c.sight.run(of)
	}
	return c.told(o, policy.Automation, of.Run)
}

// kept says there is a key tree to ask who made a thing.
func (c *caller) kept() bool { return c.sight != nil && c.sight.a.cfg.Queue != nil }

// rootMade is who made what a service with no queue holds: there is no key tree to
// read, so it is the root's, and only the root's lines share it.
func (c *caller) rootMade() *policy.Made {
	if c.sight == nil || len(c.Chain) == 0 {
		return nil
	}
	return &policy.Made{By: c.Chain[0].Key}
}

// sight is what one request has read of who made things, each by its id. A thing that
// is not there is never kept, so one made meanwhile is found.
type sight struct {
	a        *API
	tree     *queue.KeyTree
	noKey    map[string]bool // the keys asked for that are not there
	agents   map[ids.AgentID]*policy.Made
	sessions map[string]*policy.Made
	runs     map[string]*policy.Made
	autos    map[ids.AutomationID]*addedAutomation
	// had are the ids of the agents and the automations that have or had each name.
	hadAgent map[string][]ids.AgentID
	hadAuto  map[string][]*event.Automation
	// err is the first read that failed. What it was for is refused, and the door
	// and the lists answer that something went wrong (caller.failed).
	err error
}

func (a *API) newSight() *sight {
	return &sight{a: a, noKey: map[string]bool{}, sessions: map[string]*policy.Made{}, runs: map[string]*policy.Made{}}
}

// addedAutomation is an automation as its add recorded it: its name, and who added it.
type addedAutomation struct {
	name string
	made *policy.Made
}

// Decide is policy.Decide for c. Every question a caller asks goes through it or, for an
// act in a session that its lines decide by something else, decideInSession.
func (c *caller) Decide(q question) policy.Decision { return c.Grant.Decide(c.ask(q)) }

// decideNamed is Decide of a thing a text names that may not be there, such as an agent
// a line or an automation's step names: one c does not see is decided as one that is not
// there, by the lines alone.
func (c *caller) decideNamed(q question) policy.Decision {
	d := c.Decide(q)
	if d.Hidden {
		q.of.made = own
		d = c.Decide(q)
	}
	return d
}

// decidesIn says c may do action, start a turn or a session of its own, in one of sessions,
// or has answered why not: with a refusal when it sees one, which is shared for something
// else, and else with missing. Its lines decide the act by another object, such as a
// turn by its agent, so of the session they are asked as policy.DecideIn says.
func (c *caller) decidesIn(a *API, w http.ResponseWriter, action, missing string, sessions ...string) bool {
	var no question
	var d policy.Decision
	if err := c.know(sessions); err != nil {
		a.internal(w)
		return false
	}
	for i, s := range sessions {
		ask := question{do: action, of: c.session(s)}
		got := c.decideInSession(ask)
		if c.failed() != nil {
			a.internal(w)
			return false
		}
		if got.Allow {
			return true
		}
		if i == 0 || d.Hidden && !got.Hidden {
			no, d = ask, got
		}
	}
	a.refuseOr(w, c, no, d, missing)
	return false
}

func (c *caller) decideInSession(q question) policy.Decision {
	return policy.DecideIn(c.Chain, c.ask(q))
}

// readsAgentName says c may be told text, which the record holds for an agent: its id, or
// a name with no id. It is the one reading of such a text, as agentOf is of a request's.
// One that is an agent's id is that agent, and never a name, which another agent may have
// been given to be taken for it. A name is told to who reads one that has it or had it. It
// decides nothing but the name, which is then one c knows. With whole, more hangs on it
// than the text, so c must read each it may mean.
func (c *caller) readsAgentName(name string, whole bool) bool {
	if id := ids.AgentID(name); c.sight != nil && c.sight.a.cfg.Agents != nil && c.sight.a.isAgentID(id) {
		if !c.keeps("getAgent", c.agent(id)) {
			return false
		}
		if !whole || c.asksNone() || !c.kept() || len(c.sight.agentsCalled(name)) == 0 {
			return true
		}
	}
	if c.asksNone() || !c.kept() {
		return c.keeps("getAgent", absent(policy.Agent, name))
	}
	var had []object
	for _, id := range c.sight.agentsCalled(name) {
		had = append(had, c.agent(id))
	}
	return c.readsNamed("getAgent", had, whole)
}

// readsAutomationName is readsAgentName of an automation's name.
func (c *caller) readsAutomationName(name string, whole bool) bool {
	if c.asksNone() || !c.kept() {
		return c.keeps("getAutomation", absent(policy.Automation, name))
	}
	var had []object
	for _, of := range c.sight.automationsCalled(name) {
		had = append(had, c.automation(of))
	}
	return c.readsNamed("getAutomation", had, whole)
}

func (c *caller) readsNamed(action string, had []object, whole bool) bool {
	reads := func(o object) bool { return c.keeps(action, o) }
	if whole {
		return len(had) > 0 && !slices.ContainsFunc(had, func(o object) bool { return !reads(o) })
	}
	return slices.ContainsFunc(had, reads)
}

// readsAdded says c reads automation id, there or removed, by the name it was added with.
func (c *caller) readsAdded(id ids.AutomationID) bool {
	return c.keeps("getAutomation", c.automation(&event.Automation{ID: id, Name: c.addedAs(id)}))
}

// addedAs is the name automation id was added with, for a root's lines: c.automation
// reads it itself for any other. A root that no line narrows is not asked.
func (c *caller) addedAs(id ids.AutomationID) string {
	if c.sight == nil || !c.asksNone() || policy.Everything(c.Chain) {
		return ""
	}
	if m := c.sight.automation(id); m != nil {
		return m.name
	}
	return ""
}

// keepsRun says a list keeps the run whose start is of.
func (c *caller) keepsRun(of *event.Automation) bool { return c.keeps("getRun", c.run(of)) }

// sees says c sees the thing o is, whatever its lines let it do with it.
func (c *caller) sees(o object) bool {
	return policy.SeesAll(c.Chain) || !c.Decide(question{do: "read", of: o}).Hidden
}

// fail keeps the first read that failed for c, as failed answers it.
func (c *caller) fail(err error) {
	if c.sight != nil {
		c.sight.fail(err)
	}
}

// failed is the read of who made something that failed, if one did.
func (c *caller) failed() error {
	if c.sight == nil {
		return nil
	}
	return c.sight.err
}

// know reads who made each of sessions, in one read, before a list asks about each.
func (c *caller) know(sessions []string) error {
	if c.sight == nil || c.sight.a.cfg.Queue == nil || c.asksNone() {
		return nil
	}
	return c.sight.know(sessions)
}

// knowRows is know of sessions as a list read them, which says who made each.
func (c *caller) knowRows(rows []store.Session) error {
	if c.sight == nil || c.sight.a.cfg.Queue == nil || c.asksNone() {
		return nil
	}
	made := make(map[string]store.SessionMade, len(rows))
	for _, s := range rows {
		if c.sight.sessions[s.ID] == nil {
			made[s.ID] = store.SessionMade{Opener: s.OpenerKey, Owners: s.OwnerKeys, Origin: s.Opening}
		}
	}
	return c.sight.keep(made)
}

func (s *sight) fail(err error) {
	if s.err == nil {
		s.err = err
	}
}

// keys is the key tree, read once.
func (s *sight) keys() (queue.KeyTree, error) {
	if s.tree == nil {
		t, err := s.a.cfg.Queue.KeyTree(queue.DefaultTeam)
		if err != nil {
			return t, err
		}
		s.tree = &t
	}
	return *s.tree, nil
}

// keysWith is keys, read again when key id was made since, on a stream. One that is not
// there is asked for once, by itself, and never has the tree read again.
func (s *sight) keysWith(id string) (queue.KeyTree, error) {
	t, err := s.keys()
	if err != nil || id == "" || s.noKey[id] || len(t.Up(id)) > 0 {
		return t, err
	}
	switch _, err := s.a.cfg.Queue.KeyName(queue.DefaultTeam, id); {
	case errors.Is(err, queue.ErrNotFound):
		s.noKey[id] = true
		return t, nil
	case err != nil:
		return t, err
	}
	s.tree = nil
	return s.keys()
}

// of is a thing by made, and seen by each of owners too (keysWith). The agents that by made
// see it too: an agent sees what the key that made it made itself. queue.agentMade says the
// same of an agent.
func (s *sight) of(by string, owners ...string) (*policy.Made, error) {
	t, err := s.keys()
	if err != nil {
		return nil, err
	}
	m := &policy.Made{By: by}
	for _, k := range owners {
		if t, err = s.keysWith(k); err != nil {
			return nil, err
		}
		for _, id := range t.Up(k) {
			if !slices.Contains(m.Of, id) {
				m.Of = append(m.Of, id)
			}
		}
	}
	m.Agents = t.Agents(by)
	return m, nil
}

func (s *sight) session(id string) *policy.Made {
	if s.sessions[id] == nil {
		if err := s.know([]string{id}); err != nil {
			s.fail(err)
			return nil
		}
	}
	return s.sessions[id]
}

func (s *sight) know(sessions []string) error {
	var ask []string
	for _, id := range sessions {
		if id != "" && s.sessions[id] == nil {
			ask = append(ask, id)
		}
	}
	if len(ask) == 0 {
		return nil
	}
	slices.Sort(ask)
	ask = slices.Compact(ask)
	made, err := s.a.cfg.Store.SessionsMade(ask)
	if err != nil {
		return err
	}
	// One of a job whose first event is still to come is there too.
	for _, id := range ask {
		if _, ok := made[id]; !ok {
			made[id] = store.SessionMade{Opener: unrecorded}
		}
	}
	return s.keep(made)
}

// unrecorded stands for the opener of a session the record does not hold.
const unrecorded = "?"

// keep keeps who made each session: the keys on its session.created; for one from
// before they were recorded, the key that asked for its first turn; for one from
// before there were keys, the first key. The same order as withMine. One that 0.7.6 to
// 0.7.8, or a trial build of 0.8, recorded names its keys and not which opened it: openers
// says, and when the record cannot, each of its keys sees it and nobody's line shares it.
func (s *sight) keep(made map[string]store.SessionMade) error {
	var older []string
	for id, m := range made {
		if len(m.Owners) == 0 {
			older = append(older, id)
		}
	}
	firsts, err := s.a.cfg.Queue.FirstTurnKeys(queue.DefaultTeam, older)
	if err != nil {
		return err
	}
	opened, err := s.openers(made)
	if err != nil {
		return err
	}
	for id, m := range made {
		by, owners := m.Opener, m.Owners
		if len(owners) == 0 {
			key, asked := firsts[id]
			if m.Opener == unrecorded && !asked {
				continue
			}
			t, err := s.keys()
			if err != nil {
				return err
			}
			owners = []string{cmp.Or(key, t.First)}
			by = ""
		}
		if by == "" && len(owners) == 1 {
			by = owners[0]
		}
		if by == "" && slices.Contains(owners, opened[id]) {
			by = opened[id]
		}
		if by == "" && m.Origin == nil {
			// A key's own hand opens one that is that key's alone. So this is of a timer
			// a key registered for one below it, which is the key it asked with.
			if by, err = s.lowest(owners); err != nil {
				return err
			}
		}
		if s.sessions[id], err = s.of(by, owners...); err != nil {
			return err
		}
	}
	return nil
}

// lowest is the one of keys that is below all the others, "" when none is.
func (s *sight) lowest(keys []string) (string, error) {
	t, err := s.keys()
	if err != nil {
		return "", err
	}
	for _, k := range keys {
		up := t.Up(k)
		if !slices.ContainsFunc(keys, func(o string) bool { return !slices.Contains(up, o) }) {
			return k, nil
		}
	}
	return "", nil
}

// openers is the key that opened each session of made that has several and does not say:
// by its origin, the agent's of the turn that asked for it, the run's whose step did, or
// the timer's. Each kind is one read. One whose origin the record holds no more has none.
func (s *sight) openers(made map[string]store.SessionMade) (map[string]string, error) {
	turns, runs, timers := map[string][]string{}, map[string][]string{}, map[string][]string{}
	for id, m := range made {
		if m.Opener != "" || len(m.Owners) < 2 || m.Origin == nil {
			continue
		}
		switch o := m.Origin; o.Kind {
		case event.OriginAutomation:
			runs[o.Run] = append(runs[o.Run], id)
		case event.OriginOn:
			timers[o.On] = append(timers[o.On], id)
		default:
			turns[o.Turn] = append(turns[o.Turn], id)
		}
	}
	out := map[string]string{}
	for _, by := range []struct {
		of   map[string][]string
		read func(string, []string) (map[string]string, error)
	}{{turns, s.a.cfg.Queue.KeysOfTurns}, {timers, s.a.cfg.Queue.KeysOfTimers}, {runs, func(_ string, runs []string) (map[string]string, error) { return s.keysOfRuns(runs) }}} {
		if len(by.of) == 0 {
			continue
		}
		keys, err := by.read(queue.DefaultTeam, slices.Collect(maps.Keys(by.of)))
		if err != nil {
			return nil, err
		}
		for name, key := range keys {
			for _, id := range by.of[name] {
				out[id] = key
			}
		}
	}
	return out, nil
}

// keysOfRuns are the keys the steps of runs were asked with, by run.
func (s *sight) keysOfRuns(runs []string) (map[string]string, error) {
	out := map[string]string{}
	for some := range slices.Chunk(runs, 500) {
		ids := make([]string, len(some))
		for i, run := range some {
			ids[i] = runStartedID(run)
		}
		evs, err := s.a.cfg.Store.EventsByID(ids...)
		if err != nil {
			return nil, err
		}
		for _, e := range evs {
			out[e.Automation.Run] = e.Automation.KeyID
		}
	}
	return out, nil
}

// key is who made key id, an ended one too: it belongs to itself, and the key that made it
// shares it. One that is not there is nobody's.
func (s *sight) key(id string) *policy.Made {
	m, err := s.of("", id)
	if err != nil {
		s.fail(err)
		return nil
	}
	m.By = s.tree.By(id)
	m.Agents = s.tree.Agents(m.By)
	return m
}

// machine is whose machine id is, nil for one control never knew.
func (s *sight) machine(id ids.MachineID) *policy.Made {
	m, err := s.a.cfg.Queue.MachineMade(queue.DefaultTeam, id)
	if err != nil {
		s.fail(err)
		return nil
	}
	return m
}

// agent is who made agent id, a removed one too. An agent sees itself, as it is below its
// own key, and the other agents of its maker.
func (s *sight) agent(id ids.AgentID) *policy.Made {
	if s.agents[id] == nil && !s.readAgents() {
		return nil
	}
	return s.agents[id]
}

// agentsCalled are the agents that have name, in any letters, or had it when they were
// removed.
func (s *sight) agentsCalled(name string) []ids.AgentID {
	name = strings.ToLower(name)
	if len(s.hadAgent[name]) == 0 && !s.readAgents() {
		return nil
	}
	return s.hadAgent[name]
}

// readAgents reads every agent, in one read; false when it failed.
func (s *sight) readAgents() bool {
	rows, err := s.a.cfg.Queue.Agents()
	if err != nil {
		s.fail(err)
		return false
	}
	s.agents, s.hadAgent = map[ids.AgentID]*policy.Made{}, map[string][]ids.AgentID{}
	for _, r := range rows {
		m := s.key(r.Key) // an agent is seen as its key is
		if m == nil {
			return false
		}
		id := ids.AgentID(r.ID)
		s.agents[id] = m
		var d struct {
			Name string `json:"name"`
		}
		if json.Unmarshal(r.Data, &d) == nil && d.Name != "" { // one that cannot be read is known by its id
			name := strings.ToLower(d.Name)
			s.hadAgent[name] = append(s.hadAgent[name], id)
		}
	}
	return true
}

// automation is the automation of this id, there or removed.
func (s *sight) automation(id ids.AutomationID) *addedAutomation {
	if s.autos[id] == nil && !s.readAutomations() {
		return nil
	}
	return s.autos[id]
}

// automationsCalled are the automations that have or had name.
func (s *sight) automationsCalled(name string) []*event.Automation {
	if len(s.hadAuto[name]) == 0 && !s.readAutomations() {
		return nil
	}
	return s.hadAuto[name]
}

// readAutomations reads every add, in one read; false when it failed.
func (s *sight) readAutomations() bool {
	added, err := s.a.cfg.Store.WholeEvents(event.AutomationAdded, 0, -1)
	if err != nil {
		s.fail(err)
		return false
	}
	s.autos, s.hadAuto = map[ids.AutomationID]*addedAutomation{}, map[string][]*event.Automation{}
	for _, e := range added {
		m, err := s.byKey(e.Automation.KeyID)
		if err != nil {
			s.fail(err)
			return false
		}
		of := e.Automation
		s.autos[of.ID], s.hadAuto[of.Name] = &addedAutomation{name: of.Name, made: m}, append(s.hadAuto[of.Name], of)
	}
	return true
}

// byKey is a thing key alone made, the first key's when none is recorded.
func (s *sight) byKey(key string) (*policy.Made, error) {
	t, err := s.keys()
	if err != nil {
		return nil, err
	}
	key = cmp.Or(key, t.First)
	return s.of(key, key)
}

// run is who the run whose start is of belongs to: the key it acts with, and the one
// that added its automation. It holds what its steps answered, so the lines of the first
// alone share it, and the agents of the first alone see it.
func (s *sight) run(of *event.Automation) *policy.Made {
	if s.runs[of.Run] != nil {
		return s.runs[of.Run]
	}
	m, err := s.byKey(of.KeyID)
	if err != nil {
		s.fail(err)
		return nil
	}
	if by := s.automation(of.ID); by != nil {
		for _, k := range by.made.Of {
			if !slices.Contains(m.Of, k) {
				m.Of = append(m.Of, k)
			}
		}
	}
	s.runs[of.Run] = m
	return m
}

// know reads who made the sessions of recs, in one read, before each is asked. A name
// may be another's too since recs, so who had each is read again.
func (r *eventReader) know(recs []store.Record) error {
	if r.all {
		return nil
	}
	var in []string
	for _, rec := range recs {
		if s := r.c.sight; s != nil && (rec.Kind == event.AutomationAdded || rec.Kind == event.SettingsChanged) {
			s.hadAuto, s.hadAgent = nil, nil
		}
		var of struct {
			Session    string `json:"session"`
			JobSession string `json:"job_session"`
		}
		if json.Unmarshal(rec.Data, &of) == nil {
			in = append(in, of.Session, of.JobSession)
		}
	}
	return r.c.know(in)
}
