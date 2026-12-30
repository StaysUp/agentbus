package api

// Who made a thing, for policy.Decide (policy/sight.go). Every question a caller asks
// goes through caller.Decide, which fills in the maker of the agent, the session or
// the automation it is about. So no route says it, and one that names a new kind of
// thing with no maker shows nothing.
//
// It is read from the record and the keys once per request, and in one read for a
// list (sight.know), never once per row. A root is asked nothing and reads nothing.

import (
	"cmp"
	"encoding/json"
	"maps"
	"net/http"
	"slices"
	"strings"

	"github.com/staysup/agentbus/agentrow"
	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/harness"
	"github.com/staysup/agentbus/ids"
	"github.com/staysup/agentbus/policy"
	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/store"
)

// Why a route is open: decided by lines alone, whoever made what it is of.
const (
	// openShared: a machine, a folder, a setting, a tool, a package, a model, a secret or
	// an integration. No key is recorded as its maker, or nothing acts on it yet.
	openShared = "one for the whole control"
	// openKey: a key. Its change and end follow the tree in the queue (queue.Rules).
	openKey = "a key, which lines name"
	// openCarries: a transport, whose calls are routes or name an integration.
	openCarries = "each call it carries is decided on its own"
	// openNothing: it holds nothing any key made.
	openNothing = "it names nothing a key made"
)

// What the routes' descriptions say of sight and of a share.
const (
	sightDoc = "A key sees what it and the keys below it made, and nothing else: another key's is left out here, and by its id it is answered as one that is not there (404). The key that made a thing shares it with the keys below by an allow line with an on that names it. The root key sees everything."
	shareDoc = "An allow line with an on, on the key that made an agent, a session or an automation, also shares it with every key below, for the action it names: read on Agent::Codex shows Codex, and startTurn on Agent::Codex lets it be asked. A line with no on shares nothing, and on any other key a line with an on only narrows. "
)

// checkOpen says why rt is refused, or "": a route of an agent, a session or an
// automation is held by its maker and is never open, and any other says why it is.
func checkOpen(rt route) string {
	held := policy.Held(policy.Named(rt.res, "x")) || rt.in != inNone
	switch {
	case held && rt.open != "":
		return "is held by who made its thing, and says it is open"
	case !held && rt.open == "":
		return "must say why it is open: it names no agent, session or automation"
	}
	return ""
}

// own is a thing no key is asked about: the caller is making it.
var own = &policy.Made{Own: true}

// sight is what one request has read of who made things. A thing that is not there is
// never kept, so one made meanwhile is found.
type sight struct {
	a        *API
	tree     *queue.KeyTree
	agents   map[string]*policy.Made // by name, a saved one's over a removed one's
	agentIDs map[string]*policy.Made
	sessions map[string]*policy.Made
	runs     map[string]*policy.Made
	// Every automation ever added, by its id, and by its name in the order they were
	// added. A name is used again, so what the record holds is asked by an id, and a
	// name alone only of what a request names now (automation) or of the name itself
	// (caller.readsName).
	autos     map[string]*addedAutomation
	autoNames map[string][]*addedAutomation
	// The same of agents, a removed one too.
	agentNames map[string][]*policy.Made
	// err is the first read that failed. What it was for is refused, and the door
	// and the lists answer that something went wrong (caller.failed).
	err error
}

func (a *API) newSight() *sight {
	return &sight{a: a, sessions: map[string]*policy.Made{}, runs: map[string]*policy.Made{}}
}

// addedAutomation is an automation as its add recorded it: its name, and who added it.
type addedAutomation struct {
	name string
	made *policy.Made
}

// Decide is policy.Decide for c, told who made what ask is about.
func (c *caller) Decide(ask policy.Ask) policy.Decision {
	if ask.Made == nil && policy.Held(ask.On) && !policy.SeesAll(c.Chain) {
		ask.Made = c.made(ask)
	}
	return c.Grant.Decide(ask)
}

// made is who made what ask is about, nil when nothing of that name is there.
func (c *caller) made(ask policy.Ask) *policy.Made {
	typ, name, _ := strings.Cut(ask.On, "::")
	switch {
	case typ == policy.Session && c.Session != "" && name == c.Session:
		return own // a turn's own
	case typ == policy.Agent && name == harness.Shell:
		return own // a command is no key's
	case c.sight == nil:
		return nil
	case c.sight.a.cfg.Queue == nil:
		return c.rootMade()
	}
	switch typ {
	case policy.Session:
		return c.sight.session(name)
	case policy.Agent:
		_, id, _ := strings.Cut(ask.Also, "::") // of a removed one, whose name another may have
		return c.sight.agent(name, id)
	case policy.Automation:
		return c.sight.automation(name)
	}
	return nil
}

// rootMade is who made what a service with no queue holds: there is no key tree to
// read, so it is the root's, and only the root's lines share it.
func (c *caller) rootMade() *policy.Made {
	if len(c.Chain) == 0 {
		return nil
	}
	return &policy.Made{By: c.Chain[0].Key}
}

// decideNamed is Decide of a thing a text names that may not be there, such as an agent
// a line or an automation's step names: one c does not see is decided as one that is not
// there, by the lines alone.
func (c *caller) decideNamed(ask policy.Ask) policy.Decision {
	d := c.Decide(ask)
	if d.Hidden {
		ask.Made = own
		d = c.Decide(ask)
	}
	return d
}

// madeRun is who run id belongs to.
func (c *caller) madeRun(id string) *policy.Made {
	if c.sight == nil || c.sight.a.cfg.Queue == nil || policy.SeesAll(c.Chain) {
		return nil
	}
	return c.sight.run(id)
}

// madeAgent is who made agent id, a removed one too, whatever has its name now.
func (c *caller) madeAgent(id ids.AgentID) *policy.Made {
	if id == harness.Shell || c.sight == nil || c.sight.a.cfg.Queue == nil || policy.SeesAll(c.Chain) {
		return nil
	}
	return c.sight.agent("", string(id))
}

// madeBy is who an event of an automation, or of a run of it, belongs to.
func (c *caller) madeBy(of *event.Automation) *policy.Made {
	if of.Run != "" || c.sight == nil || c.sight.a.cfg.Queue == nil || policy.SeesAll(c.Chain) {
		return c.madeRun(of.Run)
	}
	if m := c.sight.automationID(of.ID); m != nil {
		return m.made
	}
	return nil
}

// decidesIn says c may do action, start a turn or a session of its own, in one of sessions,
// or has answered why not: with a refusal when it sees one, which is shared for something
// else, and else with missing. Its lines decide the act by another object, such as a
// turn by its agent, so of the session they are asked as policy.DecideIn says.
func (c *caller) decidesIn(a *API, w http.ResponseWriter, action, missing string, sessions ...string) bool {
	var no policy.Ask
	var d policy.Decision
	if err := c.know(sessions); err != nil {
		a.internal(w)
		return false
	}
	for i, s := range sessions {
		ask := policy.Ask{Action: action, On: inSessionOn(s)}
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

func (c *caller) decideInSession(ask policy.Ask) policy.Decision {
	if ask.Made == nil && policy.Held(ask.On) && !policy.SeesAll(c.Chain) {
		ask.Made = c.made(ask)
	}
	return policy.DecideIn(c.Chain, ask)
}

// readsName says c may be told name, that of an automation or an agent the record names:
// it reads one that has it or had it. It decides nothing but the name, which is then one
// c knows: what goes with it is asked by an id.
func (c *caller) readsName(action, typ, name string) bool {
	ask := policy.Ask{Action: action, On: policy.Named(typ, name)}
	return slices.ContainsFunc(c.everOf(typ, name), func(m *policy.Made) bool {
		ask.Made = m
		return c.Decide(ask).Allow
	}) || c.Decide(ask).Allow
}

// readsEvery is readsName of a text that holds more than the name and no id to ask it by,
// so c must read each that ever had the name.
func (c *caller) readsEvery(action, typ, name string) bool {
	ask := policy.Ask{Action: action, On: policy.Named(typ, name)}
	return c.Decide(ask).Allow && !slices.ContainsFunc(c.everOf(typ, name), func(m *policy.Made) bool {
		ask.Made = m
		return !c.Decide(ask).Allow
	})
}

// everOf is who made each thing of typ that ever had name.
func (c *caller) everOf(typ, name string) (out []*policy.Made) {
	if c.sight == nil || c.sight.a.cfg.Queue == nil || policy.SeesAll(c.Chain) {
		return nil
	}
	if typ == policy.Agent {
		c.sight.agent(name, "")
		return c.sight.agentNames[name]
	}
	c.sight.automation(name)
	for _, m := range c.sight.autoNames[name] {
		out = append(out, m.made)
	}
	return out
}

// readsAdded says c reads automation id, there or removed, by the name it was added with.
func (c *caller) readsAdded(id string) bool {
	if c.sight == nil {
		return policy.SeesAll(c.Chain)
	}
	m := c.sight.automationID(id)
	return m != nil && c.Decide(policy.Ask{Action: "getAutomation", On: policy.Named(policy.Automation, m.name), Made: m.made}).Allow
}

// ownsKey says key is c's own or one below it: whose thing of no other maker is c's to
// see, such as a timer that names no session.
func (c *caller) ownsKey(key string) bool {
	if policy.SeesAll(c.Chain) {
		return true
	}
	if key == "" || len(c.Chain) == 0 {
		return false
	}
	mine := c.Chain[len(c.Chain)-1].Key
	if key == mine {
		return true
	}
	if c.sight == nil || c.sight.a.cfg.Queue == nil {
		return false
	}
	m, err := c.sight.byKey(key)
	if err != nil {
		c.sight.fail(err)
		return false
	}
	return slices.Contains(m.Of, mine)
}

// keepsRun says a list keeps the run whose start is of.
func (c *caller) keepsRun(of *event.Automation) bool {
	ask := policy.Ask{Action: "getRun", On: policy.Named(policy.Automation, of.Name)}
	if c.sight != nil && c.sight.a.cfg.Queue != nil && !policy.SeesAll(c.Chain) {
		ask.Made = c.sight.runOf(of)
	}
	return c.Decide(ask).Allow
}

// seesAgentID says c sees agent id, a removed one too, whatever its lines let it do
// with it. A command is no key's.
func (a *API) seesAgentID(c *caller, id ids.AgentID) bool {
	if policy.SeesAll(c.Chain) || id == "" || id == harness.Shell {
		return true
	}
	if c.sight == nil {
		return false
	}
	name := string(id)
	if a.cfg.Agents != nil {
		name = cmp.Or(a.cfg.Agents.Name(id), name)
	}
	if a.cfg.Queue == nil {
		return c.sees(policy.Named(policy.Agent, name))
	}
	ask := policy.Ask{Action: "read", On: policy.Named(policy.Agent, name), Made: c.sight.agent("", string(id))}
	return !c.Decide(ask).Hidden
}

// sees says c sees the thing on names, whatever its lines let it do with it.
func (c *caller) sees(on string) bool {
	if policy.SeesAll(c.Chain) {
		return true
	}
	return !c.Decide(policy.Ask{Action: "read", On: on}).Hidden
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
	if c.sight == nil || c.sight.a.cfg.Queue == nil || policy.SeesAll(c.Chain) {
		return nil
	}
	return c.sight.know(sessions)
}

// knowRows is know of sessions as a list read them, which says who made each.
func (c *caller) knowRows(rows []store.Session) error {
	if c.sight == nil || c.sight.a.cfg.Queue == nil || policy.SeesAll(c.Chain) {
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

// of is a thing by made, and seen by each of owners too. An owner made since the tree
// was read, on a stream, has it read again.
func (s *sight) of(by string, owners ...string) (*policy.Made, error) {
	t, err := s.keys()
	if err != nil {
		return nil, err
	}
	m := &policy.Made{By: by}
	for _, k := range owners {
		up := t.Up(k)
		if len(up) == 0 && k != "" {
			s.tree = nil
			if t, err = s.keys(); err != nil {
				return nil, err
			}
			up = t.Up(k)
		}
		for _, id := range up {
			if !slices.Contains(m.Of, id) {
				m.Of = append(m.Of, id)
			}
		}
	}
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
// 0.8.0 recorded names its keys and not which opened it: openers says, and when the record
// cannot, each of its keys sees it and nobody's line shares it.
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
		if s.sessions[id], err = s.of(by, owners...); err != nil {
			return err
		}
	}
	return nil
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

// agent is who made the agent of this id, else of this name, else the one whose id
// name is. An agent sees itself: it is below its own key.
func (s *sight) agent(name, id string) *policy.Made {
	find := func() *policy.Made {
		if id != "" {
			return s.agentIDs[id]
		}
		return cmp.Or(s.agentIDs[name], s.agents[name]) // an id wins, as in namedAgentID
	}
	if find() == nil {
		if err := s.readAgents(); err != nil {
			s.fail(err)
			return nil
		}
	}
	return find()
}

func (s *sight) readAgents() error {
	rows, err := s.a.cfg.Queue.Agents()
	if err != nil {
		return err
	}
	s.agents, s.agentIDs, s.agentNames = map[string]*policy.Made{}, map[string]*policy.Made{}, map[string][]*policy.Made{}
	for _, r := range rows {
		m, err := s.of("", r.Key)
		if err != nil {
			return err
		}
		m.By = s.tree.By(r.Key)
		s.agentIDs[r.ID] = m
		var d struct {
			Name string `json:"name"`
		}
		_ = json.Unmarshal(r.Data, &d) // one that cannot be read is known by its id
		s.agentNames[d.Name] = append(s.agentNames[d.Name], m)
		if d.Name != "" && (r.State != agentrow.Removed || s.agents[d.Name] == nil) {
			s.agents[d.Name] = m
		}
	}
	return nil
}

// automation is who added the automation of this name: of those that had it, the last,
// which is the one that is there.
func (s *sight) automation(name string) *policy.Made {
	if len(s.autoNames[name]) == 0 && !s.readAutomations() {
		return nil
	}
	if had := s.autoNames[name]; len(had) > 0 {
		return had[len(had)-1].made
	}
	return nil
}

// automationID is the automation of this id, there or removed.
func (s *sight) automationID(id string) *addedAutomation {
	if s.autos[id] == nil && !s.readAutomations() {
		return nil
	}
	return s.autos[id]
}

// readAutomations reads every add, in one read; false when it failed.
func (s *sight) readAutomations() bool {
	added, err := s.a.cfg.Store.WholeEvents(event.AutomationAdded, 0, -1)
	if err != nil {
		s.fail(err)
		return false
	}
	s.autos, s.autoNames = map[string]*addedAutomation{}, map[string][]*addedAutomation{}
	for _, e := range added {
		m, err := s.byKey(e.Automation.KeyID)
		if err != nil {
			s.fail(err)
			return false
		}
		of := &addedAutomation{name: e.Automation.Name, made: m}
		s.autos[e.Automation.ID], s.autoNames[of.name] = of, append(s.autoNames[of.name], of)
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

// run is who a run belongs to: the key it acts with, and the one that added its
// automation. It holds what its steps answered, so the lines of the first alone share it.
func (s *sight) run(id string) *policy.Made {
	if s.runs[id] == nil {
		evs, err := s.a.cfg.Store.EventsByID(runStartedID(id))
		if err != nil {
			s.fail(err)
			return nil
		}
		if len(evs) > 0 {
			s.runs[id] = s.runOf(evs[0].Automation)
		}
	}
	return s.runs[id]
}

// runOf is run, by the event of its start.
func (s *sight) runOf(of *event.Automation) *policy.Made {
	m, err := s.byKey(of.KeyID)
	if err != nil {
		s.fail(err)
		return nil
	}
	if by := s.automationID(of.ID); by != nil {
		for _, k := range by.made.Of {
			if !slices.Contains(m.Of, k) {
				m.Of = append(m.Of, k)
			}
		}
	}
	return m
}

// know reads who made the sessions of recs, in one read, before each is asked. A name
// may be another's too since recs, so who had each is read again (caller.everOf).
func (r *eventReader) know(recs []store.Record) error {
	if r.all {
		return nil
	}
	var in []string
	for _, rec := range recs {
		if s := r.c.sight; s != nil && (rec.Kind == event.AutomationAdded || rec.Kind == event.SettingsChanged) {
			s.autoNames, s.agentNames, s.agents = nil, nil, nil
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
