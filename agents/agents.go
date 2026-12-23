// Package agents keeps the saved agents: a harness, how it reaches its model,
// the model and a name. An agent says nothing about where it runs. They are
// kept in control's settings database (settings.DB): the default agents, one
// per harness on its own subscription, are in code, and the database holds
// only the agents the person added, changed or removed.
//
// An OpenRouter agent names the environment variable that holds its key,
// never the key. The runner reads the variable when a turn starts.
package agents

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/harness"
	"github.com/staysup/agentbus/ids"
	"github.com/staysup/agentbus/run"
	"github.com/staysup/agentbus/settings"
)

// Access kinds (harness.Subscription and the rest).
const (
	Subscription = harness.Subscription // the harness's own sign-in
	OpenRouter   = harness.OpenRouter   // an OpenRouter key, the secret model/openrouter
	API          = harness.API          // the vendor's API key, the secret model/<name>
)

// DefaultKeyEnv is the variable an OpenRouter agent reads when none is named.
const DefaultKeyEnv = "OPENROUTER_API_KEY"

// MaxName bounds an agent's name, in bytes.
const MaxName = 100

// MaxDescription bounds an agent's description, in bytes: 16 KiB. The
// description is the agent's role: a first line that says what it is for, a
// blank line, then the role text. A turn is told it whole (run's agentText);
// lists show its first line.
const MaxDescription = 16 << 10

// MaxAgents bounds how many agents are kept.
const MaxAgents = 200

// Agent is one saved agent.
type Agent struct {
	ID          ids.AgentID `json:"id" doc:"The agent's id. A turn names it in agent."`
	Name        string      `json:"name" doc:"What the person calls it, such as Claude Code · sonnet. Unique, ignoring case."`
	Description string      `json:"description,omitempty" doc:"The agent's role: a first line that says what it is for, then, after a blank line, the role text. A claude or codex turn is told it whole, in the instructions it gets; opencode and agy turns get no instructions."`
	// Owner is whose authority and subscription the agent uses. An agent
	// stored before 0.6.14 has none stored and reads as the store's owner.
	Owner   event.Owner `json:"owner"`
	Harness string      `json:"harness" doc:"The program that runs the agent's loop."`
	Access  string      `json:"access" doc:"How the harness reaches its model: subscription (the tool's own login on the machine that runs the turn), openrouter (the OpenRouter key, the secret model/openrouter), api (the vendor's API key, the secret model/<name>), or a provider: xai (the xAI API key, the secret model/xai). Each key is set with PUT /api/v0/secrets/model/<name>."`
	Model   string      `json:"model,omitempty" doc:"The model, passed as --model. Absent: the harness's own default. Required for openrouter, in OpenRouter's naming, such as deepseek/deepseek-v4.1-flash."`
	KeyEnv  string      `json:"key_env,omitempty" doc:"For openrouter: the name of the variable the agent's CLI reads its key from. It holds only a placeholder: control's relay adds the key, the secret model/openrouter. Control reads no key from its environment. Never the key."`
	// Mode is what the agent may do, and its sessions take it: never whoever
	// opens one.
	Mode string `json:"mode" doc:"What the agent may do: direct (acts as you: works in your folder as it is when pointed there, and may apply), copy (works in its own copy; you apply) or sandbox (its own copy, under the permission rules, which decide what it may run and reach). Its sessions take it. A copy or sandbox agent always works in a copy, and a sandbox agent in a sandbox workspace: its turn in a workspace that gives more room than its mode (a direct one, or a copy one for a sandbox agent) is refused with 409. A direct agent works where it is pointed, in the workspace's mode."`
	// Home is whose config the agent's harness reads: HomePerson or
	// HomeAgent. Set when the agent is created, never changed after (design
	// 16.11). An agent stored without one reads HomePerson.
	Home string `json:"home,omitempty" doc:"Whose setup the agent's harness reads: person (the person's own config folder on the machine, as before) or agent (a config folder of the agent's own on each machine that runs it, kept across its sessions, which may hold a login of its own: GET /api/v0/runners lists each home's sign-in line under logins: run it on that machine to sign the home in; until then a claude or codex agent uses your own login there, and an agy agent does not run)."`
	// From is the package the agent was made from, kept as made. Nothing
	// reads it when a turn runs: the agent's own fields are the whole agent.
	From    *event.PackageRef `json:"from,omitempty"`
	Created time.Time         `json:"created"`
	Updated time.Time         `json:"updated"`
	// Version is the settings version the agent's last change made
	// (settings.AgentRow.Version), kept in its row, not in its data. It
	// moves up with every change and never repeats, so a write that names
	// it (UpdateIf, RemoveIf) is refused once another changed the agent. 0
	// for a default the person never changed and an agent stored before
	// agents had versions, until its next change.
	Version int64 `json:"-"`
}

// Tag is a's version as a write names it (If-Match): its Version in decimal.
func (a Agent) Tag() settings.Version { return settings.Version(strconv.FormatInt(a.Version, 10)) }

// Home values (Agent.Home).
const (
	// HomePerson: the harness reads the person's own config folder.
	HomePerson = "person"
	// HomeAgent: the harness reads a config folder of the agent's own, one
	// per agent on each machine that runs it (run.Request.AgentHome).
	HomeAgent = "agent"
)

// BadHome is why a home is refused: a word that names none.
const BadHome = "home must be person or agent"

// HomeFixed is why an update that changes an agent's home is refused.
const HomeFixed = "home is set when the agent is created and cannot be changed: create a new agent with the home you want"

// Fields are what a person sets on an agent: everything but its id and times.
type Fields struct {
	Name string `json:"name" doc:"1 to 100 bytes, unique among the agents, ignoring case."`
	// Description is a pointer so an update that leaves it out keeps it.
	Description *string `json:"description,omitempty" doc:"The agent's role, at most 16384 bytes (16 KiB) of text: a first line that says what it is for, a blank line, then the role text. A claude or codex turn is told it whole; lists show the first line. Optional. On an update, absent keeps the agent's description and an empty string clears it."`
	Harness     string  `json:"harness" doc:"The program that runs the agent's loop. A harness that is only planned is refused as not available yet."`
	Access      string  `json:"access" doc:"subscription, openrouter or api. api uses the vendor's API key, the secret model/<name> (claude: anthropic, codex: openai, agy: gemini). opencode runs on openrouter, or on a provider: xai (the secret model/xai)."`
	Model       string  `json:"model,omitempty" doc:"Optional for subscription and api. Required for openrouter and a provider."`
	KeyEnv      string  `json:"key_env,omitempty" doc:"For openrouter only: a variable name ending in _KEY, such as OPENROUTER_API_KEY, which is used when this is absent."`
	Mode        string  `json:"mode,omitempty" doc:"direct, copy or sandbox. Required on a create: absent, or another word, is refused with 400 (mode must be direct, copy or sandbox) and nothing is saved. On an update, absent keeps the agent's mode."`
	Home        string  `json:"home,omitempty" doc:"person or agent: whose setup the agent's harness reads. person, the default, is the person's own config folder (rules, MCP servers, plugins, skills). agent is a config folder of the agent's own on each machine that runs it, empty at first and kept across its sessions, which may hold the tool's own login for that agent: GET /api/v0/runners lists each home's sign-in line under logins: run it on that machine to sign the home in with the vendor's own command, and the tool renews it there. A turn runs on that login when the machine's runner reads it signed in (GET /api/v0/runners, logins), and otherwise on the local login, the person's login at its default place on that machine (claude's default Keychain login; codex's ~/.codex/auth.json, never a CODEX_HOME of the person's own). An agy agent never runs on the person's login. Set on a create only: an update that sends another value than the agent's is refused with 400, and absent keeps it."`
}

// DefaultMode is the mode of an agent stored with none: a default agent with
// no stored row (withMode). Copy works in its own copy, so its work reaches the folder only
// when it is applied. A new agent never takes it: Create needs a mode.
const DefaultMode = settings.ModeCopy

// BadMode is why a mode is refused: absent on a create, or a word that names
// no mode. The cockpit matches this text, so keep it fixed.
const BadMode = "mode must be direct, copy or sandbox"

// validMode says m names a mode.
func validMode(m string) bool {
	return m == settings.ModeDirect || m == settings.ModeCopy || m == settings.ModeSandbox
}

// keyEnvShape is a variable name an OpenRouter agent may read. It must end in
// _KEY, so an agent cannot be pointed at any variable of the service.
var keyEnvShape = regexp.MustCompile(`^[A-Z][A-Z0-9_]{0,123}_KEY$`)

// KeyEnvShape is the shape of Fields.KeyEnv, for the API's description.
func KeyEnvShape() string { return keyEnvShape.String() }

// idShape is the shape of an agent id: the API's path id shape.
var idShape = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// Errors.
var (
	ErrNotFound = errors.New("agents: no such agent")
	ErrFull     = errors.New("agents: too many agents")
	// ErrChanged is a write that names a version the agent is no longer at.
	ErrChanged = errors.New("agents: changed since read")
)

// Invalid says why fields were refused, in words fit for the person.
type Invalid struct{ Why string }

func (e *Invalid) Error() string { return e.Why }

// Check says what is wrong with f, or "". It fills KeyEnv for openrouter and
// trims the name.
func Check(f *Fields) string {
	_, why := CheckField(f)
	return why
}

// CheckField is Check, with the field the refusal is about: name,
// description, harness, access, model, key_env or mode. Both "" when f is
// fine.
func CheckField(f *Fields) (field, why string) {
	f.Name = strings.TrimSpace(f.Name)
	switch {
	case f.Mode != "" && !validMode(f.Mode):
		return "mode", BadMode
	case f.Home != "" && f.Home != HomePerson && f.Home != HomeAgent:
		return "home", BadHome
	case NameWhy(f.Name) != "":
		return "name", NameWhy(f.Name)
	case planned(f.Harness):
		return "harness", "harness " + f.Harness + " is not available yet (planned: " + harness.PlannedList() + "); use " + harness.NameList()
	case !known(f.Harness):
		return "harness", "harness must be " + harness.NameList()
	case f.Access != Subscription && f.Access != OpenRouter && f.Access != API && !isProvider(f.Access):
		return "access", "access must be subscription, openrouter, api or a provider (xai)"
	case !offers(f.Harness, f.Access):
		return "access", "harness " + f.Harness + " cannot use access " + f.Access + " yet"
	case f.Model != "" && !run.ModelShape.MatchString(f.Model):
		return "model", "model must match " + run.ModelShape.String()
	case f.Description != nil && (len(*f.Description) > MaxDescription || !utf8.ValidString(*f.Description) || strings.ContainsRune(*f.Description, 0)):
		return "description", "description must be at most " + strconv.Itoa(MaxDescription) + " bytes (16 KiB) of text"
	}
	if isProvider(f.Access) && f.Model == "" {
		return "model", "an agent on a provider needs a model, such as " + firstModel(f.Access)
	}
	if f.Access == OpenRouter {
		if f.Model == "" {
			return "model", "an openrouter agent needs a model, such as deepseek/deepseek-v4.1-flash"
		}
		if f.KeyEnv == "" {
			f.KeyEnv = DefaultKeyEnv
		}
		if !keyEnvShape.MatchString(f.KeyEnv) {
			return "key_env", "key_env must be a variable name ending in _KEY, such as " + DefaultKeyEnv
		}
	} else if f.KeyEnv != "" {
		return "key_env", "key_env is for openrouter agents only"
	}
	return "", ""
}

// NameWhy says what is wrong with name as a saved agent's name, or "": 1
// to 100 bytes of text on one line. CheckField trims it first; a policy's
// resource Agent::<name> is held to it too (package policy).
func NameWhy(name string) string {
	if name == "" || len(name) > MaxName || !utf8.ValidString(name) || strings.ContainsAny(name, "\x00\r\n") {
		return "name must be 1 to 100 bytes of text on one line"
	}
	return ""
}

// Backend keeps the agents the person added, changed or removed: the
// settings database (settings.DB). The default agents are not kept there
// unless the person changed or removed one.
type Backend interface {
	Agents() ([]settings.AgentRow, error)
	// SetAgentAt stores r and its change, and answers the settings version
	// the change made, which the row keeps as its version.
	SetAgentAt(r settings.AgentRow, keys []string) (int64, error)
	Created() time.Time
}

// Store keeps the saved agents. Its methods are safe to call at once from
// many goroutines of one process.
type Store struct {
	b     Backend
	owner event.Owner
	now   func() time.Time
	mu    sync.Mutex
	list  []Agent
	// removed are the ids of agents the person removed, so a turn that
	// names one is told so (ErrRemoved).
	removed map[ids.AgentID]bool
}

// Editor writes the saved agents as one actor: each change names it in the
// settings database (settings.Acting), so its settings.changed event says
// who made it. A backend that names no actor writes as Store does.
type Editor struct {
	s *Store
	b Backend
}

// actingBackend is a backend that can write as an actor (settings.DB).
type actingBackend interface {
	As(by json.RawMessage) settings.Acting
}

// As is s written by by, the record's event.By as JSON.
func (s *Store) As(by json.RawMessage) Editor {
	if a, ok := s.b.(actingBackend); ok {
		return Editor{s: s, b: a.As(by)}
	}
	return Editor{s: s, b: s.b}
}

// ErrRemoved is an agent the person removed: a turn that names it is
// refused, and names another.
var ErrRemoved = errors.New("agents: the agent was removed")

// removedByPerson is the data of the row of an agent the person removed,
// so it is told from a default a new data folder started without (Starters),
// whose harness a turn may still name. Rows removed before 0.5.1 hold no
// data, and read as started without.
var removedByPerson = json.RawMessage(`{"removed_by":"person"}`)

// Defaults are the agents a control has unless the person changed or removed
// them, or its data folder started without them (Starters): one per harness
// that offers its own subscription, on it (opencode offers none). Their ids
// are the harness names, so a turn that names claude or codex finds them. A
// default agent grants nothing a turn naming its harness does not already get.
func Defaults(now time.Time) []Agent {
	var out []Agent
	for _, h := range harness.All() {
		i := h.Info()
		if !harness.Offers(i, Subscription) {
			continue
		}
		out = append(out, Agent{ID: ids.AgentID(i.Name), Name: i.Label, Harness: i.Name, Access: Subscription, Created: now, Updated: now})
	}
	return out
}

// Starters are the rows a new data folder starts with: a removed row for
// each default, so it starts with no agents, in up and server alike (his
// call, 2026-11-13). The person adds each one. A turn that names such a
// default's id still starts that harness on its own subscription (Resolve),
// as old clients expect; one the person removed (Remove) does not.
func Starters() []settings.AgentRow {
	var out []settings.AgentRow
	for _, d := range Defaults(time.Time{}) {
		out = append(out, settings.AgentRow{ID: string(d.ID), Removed: true})
	}
	return out
}

// known says an agent can be saved on name.
func known(name string) bool {
	_, ok := harness.Get(name)
	return ok
}

// offers says the harness name can run on access.
func offers(name, access string) bool {
	h, ok := harness.Get(name)
	return ok && harness.Offers(h.Info(), access)
}

// planned says name is a harness listed as coming.
func planned(name string) bool {
	for _, p := range harness.Planned() {
		if p.Name == name {
			return true
		}
	}
	return false
}

// Open reads the agents from b: the defaults the person kept, as changed,
// then the agents the person added. owner owns every agent that names none
// (all of them, before 0.6.14) and every agent made from now. now nil means
// time.Now.
func Open(b Backend, owner event.Owner, now func() time.Time) (*Store, error) {
	if now == nil {
		now = time.Now
	}
	rows, err := b.Agents()
	if err != nil {
		return nil, err
	}
	s := &Store{b: b, owner: owner, now: now, removed: map[ids.AgentID]bool{}}
	if s.list, err = merge(rows, b.Created().UTC()); err != nil {
		return nil, err
	}
	for i := range s.list {
		if s.list[i].Owner.ID == "" {
			s.list[i].Owner = owner
		}
	}
	for _, r := range rows {
		if r.Removed && string(r.Data) == string(removedByPerson) {
			s.removed[ids.AgentID(r.ID)] = true
		}
	}
	return s, nil
}

// merge is the defaults with rows on top: a row of a default's id replaces
// it in place, or removes it; the other rows follow in their order.
func merge(rows []settings.AgentRow, created time.Time) ([]Agent, error) {
	byID := map[string]settings.AgentRow{}
	for _, r := range rows {
		byID[r.ID] = r
	}
	decode := func(r settings.AgentRow) (Agent, error) {
		var a Agent
		if err := json.Unmarshal(r.Data, &a); err != nil || string(a.ID) != r.ID || !idShape.MatchString(r.ID) {
			return Agent{}, fmt.Errorf("agents: the stored agent %s cannot be read", strconv.Quote(r.ID))
		}
		a.Version = r.Version
		return a, nil
	}
	var out []Agent
	isDefault := map[string]bool{}
	for _, d := range Defaults(created) {
		isDefault[string(d.ID)] = true
		r, ok := byID[string(d.ID)]
		switch {
		case !ok:
			out = append(out, d)
		case r.Removed:
		default:
			a, err := decode(r)
			if err != nil {
				return nil, err
			}
			out = append(out, a)
		}
	}
	for _, r := range rows {
		if isDefault[r.ID] || r.Removed {
			continue
		}
		a, err := decode(r)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, nil
}

// List is every agent, in the order they were made.
func (s *Store) List() []Agent {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Agent, len(s.list))
	for i, a := range s.list {
		out[i] = withMode(a)
	}
	return out
}

// withMode is a, with DefaultMode when it has no mode: a default agent with
// no stored row (one a later release adds) is never held to nothing (review,
// 2026-12-09).
func withMode(a Agent) Agent {
	if a.Mode == "" {
		a.Mode = DefaultMode
	}
	if a.Home == "" {
		a.Home = HomePerson
	}
	return a
}

// Get is one agent.
func (s *Store) Get(id ids.AgentID) (Agent, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, a := range s.list {
		if a.ID == id {
			return withMode(a), nil
		}
	}
	return Agent{}, ErrNotFound
}

// Named is the agent called name, ignoring case, as names are unique
// (nameTaken). A removed agent is called nothing.
func (s *Store) Named(name string) (Agent, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, a := range s.list {
		if strings.EqualFold(a.Name, name) {
			return withMode(a), true
		}
	}
	return Agent{}, false
}

// Create saves a new agent. Fields it refuses come back as *Invalid. Its
// mode is required: the mode is the room the agent gets, so whoever makes it
// says which, and no default stands in for it (his call, 2026-12-10).
func (s *Store) Create(f Fields) (Agent, error) { return Editor{s: s, b: s.b}.Create(f) }

// Create is Store.Create, its change made by e's actor.
func (e Editor) Create(f Fields) (Agent, error) { return e.CreateFrom(f, nil) }

// CreateFrom is Create of an agent made from the package from: the agent
// keeps from, and the change's settings.changed event names it. f is the
// whole agent, filled from the package by the caller; nil from is Create.
func (e Editor) CreateFrom(f Fields, from *event.PackageRef) (Agent, error) {
	s := e.s
	if f.Mode == "" {
		return Agent{}, &Invalid{BadMode}
	}
	if why := Check(&f); why != "" {
		return Agent{}, &Invalid{why}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.list) >= MaxAgents {
		return Agent{}, ErrFull
	}
	if why := s.nameTaken(f.Name, ""); why != "" {
		return Agent{}, &Invalid{why}
	}
	now := s.now().UTC()
	a := Agent{ID: ids.AgentID("a_" + randomHex(8)), Owner: s.owner, Home: f.Home, From: from, Created: now, Updated: now}
	if a.Home == "" {
		a.Home = HomePerson
	}
	a.set(f)
	data, err := json.Marshal(a)
	if err != nil {
		return Agent{}, err
	}
	// Only the create's event names the package: a later edit keeps from
	// in the agent, and its event names the fields it changed.
	r := settings.AgentRow{ID: string(a.ID), Data: data}
	if from != nil {
		if r.From, err = json.Marshal(from); err != nil {
			return Agent{}, err
		}
	}
	if a.Version, err = e.b.SetAgentAt(r, []string{string(a.ID)}); err != nil {
		return Agent{}, fmt.Errorf("agents: the agent could not be saved: %w", err)
	}
	s.list = append(append([]Agent(nil), s.list...), a)
	return a, nil
}

// Update replaces an agent's fields; a description left out stays. Its id,
// owner and Created stay. Every session of the agent runs its next turn on
// the agent as updated; the record keeps what each past turn ran on.
func (s *Store) Update(id ids.AgentID, f Fields) (Agent, error) {
	return Editor{s: s, b: s.b}.Update(id, f)
}

// Update is Store.Update, its change made by e's actor.
func (e Editor) Update(id ids.AgentID, f Fields) (Agent, error) {
	return e.UpdateIf(id, f, settings.Any)
}

// UpdateIf is Update when the agent is still at the version match (its
// Tag), or whatever it is at for settings.Any; else ErrChanged, and nothing
// changes. The check and the write hold the store's lock together, so no
// other write comes in between.
func (e Editor) UpdateIf(id ids.AgentID, f Fields, match settings.Version) (Agent, error) {
	s := e.s
	if why := Check(&f); why != "" {
		return Agent{}, &Invalid{why}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	i := s.index(id)
	if i < 0 {
		return Agent{}, ErrNotFound
	}
	if match != settings.Any && match != s.list[i].Tag() {
		return Agent{}, ErrChanged
	}
	if why := s.nameTaken(f.Name, id); why != "" {
		return Agent{}, &Invalid{why}
	}
	if f.Home != "" && f.Home != withMode(s.list[i]).Home {
		return Agent{}, &Invalid{HomeFixed}
	}
	list := append([]Agent(nil), s.list...)
	// An agent with no mode stored is the default's (withMode): an update that
	// sends none keeps that, never an empty mode (CodeRabbit, 2026-12-09).
	list[i] = withMode(list[i])
	list[i].set(f)
	list[i].Updated = s.now().UTC()
	v, err := put(e.b, list[i], changedFields(s.list[i], list[i]))
	if err != nil {
		return Agent{}, err
	}
	list[i].Version = v
	s.list = list
	return list[i], nil
}

// Remove removes an agent. Its sessions keep their record, and take no more
// turns: a session's turns run on its agent (store.SessionAgent).
func (s *Store) Remove(id ids.AgentID) error { return Editor{s: s, b: s.b}.Remove(id) }

// Remove is Store.Remove, its change made by e's actor.
func (e Editor) Remove(id ids.AgentID) error { return e.RemoveIf(id, settings.Any) }

// RemoveIf is Remove when the agent is still at the version match, as
// UpdateIf.
func (e Editor) RemoveIf(id ids.AgentID, match settings.Version) error {
	s := e.s
	s.mu.Lock()
	defer s.mu.Unlock()
	i := s.index(id)
	if i < 0 {
		return ErrNotFound
	}
	if match != settings.Any && match != s.list[i].Tag() {
		return ErrChanged
	}
	if _, err := e.b.SetAgentAt(settings.AgentRow{ID: string(id), Removed: true, Data: removedByPerson}, []string{string(id), string(id) + settings.RemovedKey}); err != nil {
		return fmt.Errorf("agents: the agent could not be removed: %w", err)
	}
	s.list = append(append([]Agent(nil), s.list[:i]...), s.list[i+1:]...)
	s.removed[id] = true
	return nil
}

// Resolve is the agent a turn names, as it is now: a saved agent by id.
// One the person removed, a default too (claude, codex, agy), is
// ErrRemoved: each turn reads the agent it names, so a harness name gives
// no way past the saved agents (his rule, 2026-11-12). The harness name of
// a default the person never had, as a data folder that started without it
// (Starters), is that harness on its own subscription; a harness that offers
// none (opencode) has no default, and its name finds no agent.
func (s *Store) Resolve(id ids.AgentID) (Agent, error) {
	a, err := s.Get(id)
	if err == nil {
		return a, nil
	}
	s.mu.Lock()
	gone := s.removed[id]
	s.mu.Unlock()
	if gone {
		return Agent{}, ErrRemoved
	}
	if offers(string(id), Subscription) {
		return Agent{Harness: string(id), Access: Subscription, Owner: s.owner}, nil
	}
	// A harness with no model (the shell) is no saved agent: a turn names it
	// by its harness, on its one access.
	if h, ok := harness.Get(string(id)); ok && h.Info().NoModel {
		return Agent{Harness: string(id), Access: harness.None}, nil
	}
	return Agent{}, err
}

// Lookup is the agent a request names, found by resolve. When resolve finds
// none, a retry gets a stand-in, with id as both its id and its harness: the
// queue matches the idempotency key against the request as first asked and
// answers with the first job. retried says the request's key was used
// before; nil means the request is no retry. why is resolve's error when the
// request is no retry; err is retried's.
func Lookup(id ids.AgentID, resolve func(ids.AgentID) (Agent, error), retried func() (bool, error)) (ag Agent, why, err error) {
	ag, why = resolve(id)
	if why == nil {
		return ag, nil, nil
	}
	if retried == nil {
		return Agent{}, why, nil
	}
	known, err := retried()
	if err != nil {
		return Agent{}, nil, err
	}
	if !known {
		return Agent{}, why, nil
	}
	return Agent{ID: id, Harness: string(id)}, nil, nil
}

func (a *Agent) set(f Fields) {
	a.Name, a.Harness, a.Access, a.Model, a.KeyEnv = f.Name, f.Harness, f.Access, f.Model, f.KeyEnv
	if f.Description != nil {
		a.Description = *f.Description
	}
	if f.Mode != "" {
		a.Mode = f.Mode
	}
}

func (s *Store) index(id ids.AgentID) int {
	for i, a := range s.list {
		if a.ID == id {
			return i
		}
	}
	return -1
}

func (s *Store) nameTaken(name string, except ids.AgentID) string {
	for _, a := range s.list {
		if a.ID != except && strings.EqualFold(a.Name, name) {
			return "an agent named " + strconv.Quote(a.Name) + " already exists"
		}
	}
	return ""
}

// put stores a in b, naming keys as what changed, and answers the version
// it made.
func put(b Backend, a Agent, keys []string) (int64, error) {
	data, err := json.Marshal(a)
	if err != nil {
		return 0, err
	}
	v, err := b.SetAgentAt(settings.AgentRow{ID: string(a.ID), Data: data}, keys)
	if err != nil {
		return 0, fmt.Errorf("agents: the agent could not be saved: %w", err)
	}
	return v, nil
}

// changedFields names what an update changed, as id.field, such as
// a_1234.model. Never a value.
func changedFields(old, now Agent) []string {
	var out []string
	for _, f := range []struct {
		name string
		a, b string
	}{{"name", old.Name, now.Name}, {"harness", old.Harness, now.Harness}, {"access", old.Access, now.Access},
		{"model", old.Model, now.Model}, {"key_env", old.KeyEnv, now.KeyEnv}, {"description", old.Description, now.Description},
		{"mode", old.Mode, now.Mode}} {
		if f.a != f.b {
			out = append(out, string(now.ID)+"."+f.name)
		}
	}
	if out == nil {
		out = []string{string(now.ID)}
	}
	return out
}

func randomHex(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}

// isProvider says access names a provider (harness.Providers).
func isProvider(access string) bool {
	_, ok := harness.ProviderOf(access)
	return ok
}

// firstModel is the first model the provider named access offers.
func firstModel(access string) string {
	if p, ok := harness.ProviderOf(access); ok && len(p.Models) > 0 {
		return p.Models[0]
	}
	return "its model's id"
}
