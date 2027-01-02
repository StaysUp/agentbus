// Package agents keeps the saved agents: a harness, how it reaches its model,
// the model and a name. An agent says nothing about where it runs. They are
// kept in control's jobs.db, beside the keys (queue/agents.go): every agent has
// a key of its own, made and ended with it in one transaction. This package
// uses nothing of the queue: it reads and writes through Backend.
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
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/staysup/agentbus/agentrow"
	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/harness"
	"github.com/staysup/agentbus/homefiles"
	"github.com/staysup/agentbus/ids"
	"github.com/staysup/agentbus/needs"
	"github.com/staysup/agentbus/policy"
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
	Description string      `json:"description,omitempty" doc:"The agent's role: a first line that says what it is for, then, after a blank line, the role text. A turn is told it whole, after the rules of the keys above the agent's own. A claude or codex turn gets both in its instructions, or for codex at the head of its message, when its own config sets developer_instructions or the text is too long. Where the tool resumes the conversation itself (no own replay), each turn is given them again in the same way, and the tool resumes only while what the conversation began with, these, the turn's own facts and the folder's AGENTS.md where AgentBus gives it, is what a turn is given now; after a change the turn starts a new conversation, with the earlier turns as text. A conversation begun in a terminal goes on and is told them at the head of each message. An opencode or agy turn gets both at the head of its message. Under no rules, a turn told in its message goes without its role when that message starts with / and the tool runs such a line as its own command (agy, claude), or, for agy, leaves no room: its turn.started says so in unkept."`
	// Owner is whose authority and subscription the agent uses.
	Owner   event.Owner `json:"owner"`
	Harness string      `json:"harness" doc:"The program that runs the agent's loop."`
	Access  string      `json:"access" doc:"How the harness reaches its model: subscription (the tool's own login on the machine that runs the turn), openrouter (the OpenRouter key, the secret model/openrouter), api (the vendor's API key, the secret model/<name>), or a provider: xai (the xAI API key, the secret model/xai). Each key is set with PUT /api/v0/secrets/model/<name>."`
	Model   string      `json:"model,omitempty" doc:"The model, passed as --model. Absent: the harness's own default. Required for openrouter, in OpenRouter's naming, such as deepseek/deepseek-v4.1-flash."`
	KeyEnv  string      `json:"key_env,omitempty" doc:"For openrouter: the name of the variable the agent's CLI reads its key from. It holds only a placeholder: control's relay adds the key, the secret model/openrouter. Control reads no key from its environment. Never the key."`
	// Mode is where the agent's edits land, and its sessions take it: never
	// whoever opens one. It decides no action.
	Mode string `json:"mode" doc:"Where the agent's edits land: direct (in your folder as it is when pointed there), or copy, which only an agent saved before 0.7.7 has. Set when the agent is created, and fixed after. What the agent may do is its key's to say. In a session with no folder it changes nothing. A copy agent is refused on a folder with 409."`
	// Home is whose config the agent's harness reads: HomePerson or
	// HomeAgent. Set when the agent is created, and changed by an edit that
	// sends the other (UpdateIf). A turn runs in the home its spec was given
	// when it was asked (queue.Spec.AgentHome), so an edit reaches the next one.
	Home string `json:"home,omitempty" doc:"Whose setup the agent's harness reads: person (the person's own config folder on the machine, as before) or agent (a config folder of the agent's own on each machine that runs it, kept across its sessions, which holds a login of its own: GET /api/v0/runners lists each home's sign-in line under logins: run it on that machine to sign the home in; until then the agent's turns there on access subscription end failed with that line, and never use your own login). An edit may change it either way; the agent's own home stays on each machine, and is used again when it goes back."`
	// Login is which login the agent's turns use from its own home, for an
	// agent made from 0.7.8 on with home agent (harness.AgentLoginOf):
	// machine, home or none. Set at create, and again by an update that
	// changes its harness or access, or its home as a create does: none for
	// home person; never sent. An agent saved before has none and gains one
	// only by going to home person and back: its turns run as before until
	// then (queue.Spec.AgentLogin).
	Login string `json:"login,omitempty"`
	// Files are the agent's files, each a path below its tool's config folder to
	// the hash and size of its bytes, which control's file store keeps
	// (filestore). Each machine's home gets them as they are here, at each turn's
	// start (homefiles.WriteFiles). Only an agent with a Login is given one;
	// one moved to home person keeps what it had, unused, for its way back
	// (UpdateIf).
	Files map[string]homefiles.File `json:"files,omitempty"`
	// KeyID is the id of the agent's own key, from its row (Backend), never
	// from this JSON: the row is the one owner of it.
	KeyID string `json:"-"`
	// Version counts the agent's own changes, from its row
	// (agentrow.Row.Version), never from this JSON. A write that names it
	// (UpdateIf, RemoveIf) is refused once another changed the agent.
	Version int64 `json:"-"`
	// From is the package the agent was made from, kept as made. Nothing
	// reads it when a turn runs: the agent's own fields are the whole agent.
	From *event.PackageRef `json:"from,omitempty"`
	// Needs are what the agent's own maker or editor says its machine must
	// have, beside From.Needs: its turns are placed by both (queue/needs.go).
	Needs   []needs.RunnerNeed `json:"needs,omitempty"`
	Created time.Time          `json:"created"`
	Updated time.Time          `json:"updated"`
}

// Tag is a's version as a write names it.
func (a Agent) Tag() agentrow.Version { return agentrow.VersionOf(a.Version) }

// Home values (Agent.Home).
const (
	// HomePerson: the harness reads the person's own config folder.
	HomePerson = "person"
	// HomeAgent: the harness reads a config folder of the agent's own, one
	// per agent on each machine that runs it (run.Request.AgentHome). A
	// create that sends no home gets it, from 0.7.8 on.
	HomeAgent = "agent"
)

// FilesNeedHome is why files are refused on an agent whose home is not its
// own, or that was saved before 0.7.8: nothing writes them there.
const FilesNeedHome = "files are only for an agent with a home of its own made from 0.7.8 on: they are written in that home"

// BadHome is why a home is refused: a word that names none.
const BadHome = "home must be person or agent"

// Fields are what a person sets on an agent: everything but its id and times.
type Fields struct {
	Name string `json:"name" doc:"1 to 100 bytes, unique among the agents, ignoring case. Not of the shape of an agent's id (a_ and 16 hex digits)."`
	// Description is a pointer so an update that leaves it out keeps it.
	Description *string `json:"description,omitempty" doc:"The agent's role, at most 16384 bytes (16 KiB) of text: a first line that says what it is for, a blank line, then the role text. A turn is told it whole, but for the cases the agent's description names; lists show the first line. Optional. On an update, absent keeps the agent's description and an empty string clears it."`
	Harness     string  `json:"harness" doc:"The program that runs the agent's loop. A harness that is only planned is refused as not available yet. On a create the package gives it, and another than the package's is refused with 400."`
	Access      string  `json:"access" doc:"subscription, openrouter or api. api uses the vendor's API key, the secret model/<name> (claude: anthropic, codex: openai, agy: gemini). opencode runs on openrouter, or on a provider: xai (the secret model/xai)."`
	Model       string  `json:"model,omitempty" doc:"Optional for subscription and api. Required for openrouter and a provider."`
	KeyEnv      string  `json:"key_env,omitempty" doc:"For openrouter only: a variable name ending in _KEY, such as OPENROUTER_API_KEY, which is used when this is absent."`
	Mode        string  `json:"mode,omitempty" doc:"direct: where the agent's edits land on a folder, the folder itself. In a session with no folder it changes nothing. On a create it goes over the package's: absent in both, or another word, is refused with 400 and nothing is saved. An agent's mode is never changed: an update that sends another than the agent's is refused with 400, and absent keeps it."`
	// Needs: nil keeps the agent's on an update; an empty list clears them.
	Needs []needs.RunnerNeed `json:"needs,omitempty" doc:"What a machine must have to run the agent's turns, beside what its package needs (from.needs): a list as a package's needs.runner is, checked by the same rule, such as [{\"name\":\"always-on\",\"how\":\"Runs on the office server only.\"}]. A name no runner looks for is met by a label of that name on a machine (PUT /api/v0/runners/{id}/labels/{label}). Its turns run only on a machine that has all of from.needs and all of these; a turn no machine has them for is refused with 409, and one whose machine may yet have them waits. Optional. On an update, absent keeps them and [] clears them. A session already on a machine that lacks one takes no more turns there: they wait, saying why, until it has it or the need is removed."`
	// Files are a new agent's first files, which its package gives. No request
	// carries them: a file is written by itself (Editor.SetFile), and an update
	// keeps the agent's.
	Files map[string]homefiles.File `json:"-"`
	Home  string                    `json:"home,omitempty" doc:"person or agent: whose setup the agent's harness reads. person is the person's own config folder (rules, MCP servers, plugins, skills). agent, the default since 0.7.8, is a config folder of the agent's own on each machine that runs it, empty at first and kept across its sessions, which holds nothing of yours: its files (PUT /api/v0/agents/{id}/files/{path}), and what the agent writes there itself. Claude Code there loads no MCP server but AgentBus's tools, none of a folder's .mcp.json; Codex and agy still load what the folder's own files name. Add an integration for a server it needs. On access subscription Claude Code uses the login already on the machine that runs the turn (login machine); Codex and agy use a login kept in the agent's home there, which you log in with the line GET /api/v0/runners lists under logins, and until then their turns there end failed, naming the machine and the line (login home). On a key no login is used (login none). On an update, absent keeps it, and the other value moves the agent: its id, key, sessions and record stay, login is set as a create sets it, and its next turns run in the new home, their conversation taken from the record. A turn already asked runs in the home it was asked in. Its own home stays on each machine, with its login and what it wrote there, and is used again when it goes back. An agent with files keeps them on home person, unused: no turn writes them in your home, no file can be written, one can be removed, and they are in its home again when it goes back."`
}

// BadMode is why a mode is refused: absent on a create, or a word that names
// no mode.
const BadMode = "mode must be direct"

// ModeFixed is why an update that changes an agent's mode is refused.
const ModeFixed = "mode is set when the agent is created and cannot be changed: create a new agent"

// PackageNoMode is why an agent made from package names no mode: neither
// the package nor the body gave one. It starts with BadMode. A package's agent is never given a mode without a word:
// direct edits the person's folder at once.
func PackageNoMode(pkg string) string {
	return BadMode + ": package " + pkg + " names no mode, and none was sent, so nothing was saved. " +
		"Send mode direct with it, for an agent that works in the folder itself."
}

// validMode says m names a mode.
func validMode(m string) bool {
	return m == settings.ModeDirect || m == settings.ModeCopy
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
// description, harness, access, model, key_env, mode, home, files or needs. Both "" when f is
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
	case IsCommand(f.Harness):
		return "harness", "harness " + f.Harness + " runs commands, and no agent is saved on it; use " + harness.AgentNameList()
	case !known(f.Harness):
		return "harness", "harness must be " + harness.AgentNameList()
	case f.Access != Subscription && f.Access != OpenRouter && f.Access != API && !isProvider(f.Access):
		return "access", "access must be subscription, openrouter, api or a provider (xai)"
	case !offers(f.Harness, f.Access):
		return "access", "harness " + f.Harness + " cannot use access " + f.Access + " yet"
	case f.Model != "" && !run.ModelShape.MatchString(f.Model):
		return "model", "model must match " + run.ModelShape.String()
	case f.Description != nil && (len(*f.Description) > MaxDescription || !utf8.ValidString(*f.Description) || strings.ContainsRune(*f.Description, 0)):
		return "description", "description must be at most " + strconv.Itoa(MaxDescription) + " bytes (16 KiB) of text"
	}
	if why := FilesWhy(f.Harness, f.Files); why != "" {
		return "files", why
	}
	if len(f.Needs) > 0 {
		if r := checkNeeds(f); r != nil {
			return "needs", r.Error()
		}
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

// FilesWhy is why an agent on the harness called name cannot have files, or "":
// the limits and shapes every agent's are held to, then the paths its tool takes.
// A harness not known is another check's to refuse.
func FilesWhy(name string, files map[string]homefiles.File) string {
	if why := homefiles.CheckFiles(files); why != "" {
		return why
	}
	h, ok := harness.Get(name)
	if !ok {
		return ""
	}
	for p := range files {
		if !h.Info().TakesFile(p) {
			return "a file's path is not one its tool takes: " + h.Info().FilesTaken()
		}
	}
	return ""
}

// checkNeeds holds f's needs to the one check of a need (needs.Parse), as a
// package's needs.runner is held, and keeps them as it reads them: trimmed.
func checkNeeds(f *Fields) *needs.Refusal {
	data, err := json.Marshal(f.Needs)
	var v any
	if err != nil || json.Unmarshal(data, &v) != nil {
		return &needs.Refusal{Field: "needs", Why: "must be a list of needs"}
	}
	list, r := needs.Parse(v, "needs")
	if r == nil {
		f.Needs = list
	}
	return r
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

// Backend keeps the agents and their keys: control's queue (queue/agents.go).
// Each write is one transaction, and refuses a caller whose key has ended, and
// a change of an agent no longer at the version it names (agentrow.ErrChanged).
type Backend interface {
	Agents() ([]agentrow.Row, error)
	// AddAgentAt makes the agent and its key, with its own lines, and answers the
	// key's id and the agent's version.
	AddAgentAt(id string, data json.RawMessage, lines policy.Spec, c agentrow.Change) (key string, version int64, err error)
	// SetAgentAt replaces the agent's data, and answers its new version. Its key
	// stays as it is.
	SetAgentAt(id string, data json.RawMessage, c agentrow.Change) (version int64, err error)
	// RemoveAgent removes the agent and ends its key.
	RemoveAgent(id string, c agentrow.Change) error
}

// Store keeps the saved agents. Its methods are safe to call at once from
// many goroutines of one process.
type Store struct {
	b     Backend
	owner event.Owner
	now   func() time.Time
	mu    sync.Mutex
	list  []Agent
	// removed are the agents that were removed, each with the id of its key,
	// so a turn that names one is told so (RemovedError).
	removed map[ids.AgentID]string
	// were are the names of the removed ones (Name).
	were map[ids.AgentID]string
}

// Editor writes the saved agents as one caller: a new agent's key is made by
// its key, and each change's event says who made it.
type Editor struct {
	s     *Store
	asker agentrow.Asker
	by    json.RawMessage
}

// As is s written by the caller asker, which the record names as by, its event.By
// as JSON.
func (s *Store) As(asker agentrow.Asker, by json.RawMessage) Editor {
	return Editor{s: s, asker: asker, by: by}
}

func (e Editor) change(keys ...string) agentrow.Change {
	return agentrow.Change{Asker: e.asker, By: e.by, Keys: keys}
}

// ErrRemoved is an agent that was removed: a turn that names it is refused,
// and names another. The error is a RemovedError.
var ErrRemoved = errors.New("agents: the agent was removed")

// RemovedError is ErrRemoved with the agent's key, which ended with it.
type RemovedError struct{ KeyID string }

func (e *RemovedError) Error() string { return ErrRemoved.Error() }

// Is says a RemovedError is ErrRemoved.
func (e *RemovedError) Is(target error) bool { return target == ErrRemoved }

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

// Open reads the agents from b. owner owns every agent made from now. now nil
// means time.Now.
func Open(b Backend, owner event.Owner, now func() time.Time) (*Store, error) {
	if now == nil {
		now = time.Now
	}
	rows, err := b.Agents()
	if err != nil {
		return nil, err
	}
	s := &Store{b: b, owner: owner, now: now, removed: map[ids.AgentID]string{}, were: map[ids.AgentID]string{}}
	for _, r := range rows {
		switch {
		case r.State == agentrow.Removed && len(r.Data) == 0:
			// Never an agent, so none that was removed.
		case r.State == agentrow.Removed:
			s.removed[ids.AgentID(r.ID)] = r.Key
			var a Agent
			if json.Unmarshal(r.Data, &a) == nil {
				s.were[ids.AgentID(r.ID)] = a.Name
			}
		default:
			var a Agent
			if err := json.Unmarshal(r.Data, &a); err != nil || string(a.ID) != r.ID || !idShape.MatchString(r.ID) {
				return nil, fmt.Errorf("agents: the stored agent %s cannot be read", strconv.Quote(r.ID))
			}
			a.KeyID, a.Version, a.Mode = r.Key, r.Version, policy.StoredMode(a.Mode)
			s.list = append(s.list, a)
		}
	}
	return s, nil
}

// List is every agent, in the order they were made.
func (s *Store) List() []Agent {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Agent, len(s.list))
	copy(out, s.list)
	return out
}

// Get is one agent.
func (s *Store) Get(id ids.AgentID) (Agent, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, a := range s.list {
		if a.ID == id {
			return a, nil
		}
	}
	return Agent{}, ErrNotFound
}

// Name is agent id's name, a removed one's as it was: the record holds what was
// done to it by its id, and a policy's line names it by its name. "" for one
// that has none, or that is not known.
func (s *Store) Name(id ids.AgentID) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, a := range s.list {
		if a.ID == id {
			return a.Name
		}
	}
	return s.were[id]
}

// Named is the agent called name, ignoring case, as names are unique
// (nameTaken). A removed agent is called nothing.
func (s *Store) Named(name string) (Agent, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, a := range s.list {
		if strings.EqualFold(a.Name, name) {
			return a, true
		}
	}
	return Agent{}, false
}

// Create saves a new agent. Fields it refuses come back as *Invalid. Its
// mode is required: the mode is the room the agent gets, so whoever makes it
// says which, and no default stands in for it (his call, 2026-12-10).
func (s *Store) Create(f Fields) (Agent, error) { return Editor{s: s}.Create(f) }

// Create is Store.Create, its change made by e's caller.
func (e Editor) Create(f Fields) (Agent, error) { return e.CreateFrom(f, nil, policy.Spec{}) }

// CreateFrom is Create of an agent made from the package from: the agent
// keeps from, and the change's settings.changed event names it. f is the
// whole agent, filled from the package by the caller; nil from is one made
// without. lines are its key's own policy, held to the caller's key's
// (*policy.Gap); an empty one narrows nothing.
func (e Editor) CreateFrom(f Fields, from *event.PackageRef, lines policy.Spec) (Agent, error) {
	s := e.s
	s.mu.Lock()
	defer s.mu.Unlock()
	a, err := s.made(f, from)
	if err != nil {
		return Agent{}, err
	}
	data, err := json.Marshal(a)
	if err != nil {
		return Agent{}, err
	}
	// Only the create's event names the package: a later edit keeps from
	// in the agent, and its event names the fields it changed.
	c := e.change(string(a.ID))
	if from != nil {
		if c.Package, err = json.Marshal(from); err != nil {
			return Agent{}, err
		}
	}
	if a.KeyID, a.Version, err = s.b.AddAgentAt(string(a.ID), data, lines, c); err != nil {
		return Agent{}, fmt.Errorf("agents: the agent could not be saved: %w", err)
	}
	s.list = append(append([]Agent(nil), s.list...), a)
	return a, nil
}

// CheckNew says whether CreateFrom would take f now, as its error, but for what its
// key is asked (queue.MayAddAgent). It is asked before the bytes of f's files are
// kept.
func (s *Store) CheckNew(f Fields) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.made(f, nil)
	return err
}

// made is the new agent of f, not saved, or why there can be none. The store's lock
// is held.
func (s *Store) made(f Fields, from *event.PackageRef) (Agent, error) {
	if f.Mode != settings.ModeDirect {
		return Agent{}, &Invalid{BadMode}
	}
	if strings.Contains(strings.TrimSpace(f.Name), "*") {
		return Agent{}, &Invalid{NoPattern}
	}
	if why := commandName(f.Name); why != "" {
		return Agent{}, &Invalid{why}
	}
	if why := Check(&f); why != "" {
		return Agent{}, &Invalid{why}
	}
	if len(s.list) >= MaxAgents {
		return Agent{}, ErrFull
	}
	if why := idName(f.Name); why != "" {
		return Agent{}, &Invalid{why}
	}
	if why := s.nameTaken(f.Name, ""); why != "" {
		return Agent{}, &Invalid{why}
	}
	now := s.now().UTC()
	a := Agent{ID: ids.AgentID("a_" + randomHex(8)), Owner: s.owner, Home: f.Home, From: from, Created: now, Updated: now}
	if a.Home == "" {
		a.Home = HomeAgent
	}
	if len(f.Files) > 0 && a.Home != HomeAgent {
		return Agent{}, &Invalid{FilesNeedHome}
	}
	a.set(f)
	if len(f.Files) > 0 {
		a.Files = maps.Clone(f.Files)
	}
	// A new agent with a home of its own is built from its own fields, with
	// the login its harness and access say (harness.AgentLoginOf).
	if a.Home == HomeAgent {
		a.Login = loginOf(a)
	}
	return a, nil
}

// Update replaces an agent's fields; a description left out stays. Its id,
// owner and Created stay. Every session of the agent runs its next turn on
// the agent as updated; the record keeps what each past turn ran on.
func (s *Store) Update(id ids.AgentID, f Fields) (Agent, error) {
	return Editor{s: s}.Update(id, f)
}

// Update is Store.Update, its change made by e's caller.
func (e Editor) Update(id ids.AgentID, f Fields) (Agent, error) {
	_, a, err := e.UpdateIf(id, f, agentrow.Any)
	return a, err
}

// UpdateIf is Update of an agent still at the version match (Agent.Tag), which
// its database compares in the write itself. At another one nothing changes, and
// the error is agentrow.ErrChanged. was is the agent this write replaced, which
// with match Any can be a later one than its caller read: what the write changed
// is the difference of the two.
func (e Editor) UpdateIf(id ids.AgentID, f Fields, match agentrow.Version) (was, now Agent, err error) {
	s := e.s
	if why := Check(&f); why != "" {
		return Agent{}, Agent{}, &Invalid{why}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	i := s.index(id)
	if i < 0 {
		return Agent{}, Agent{}, ErrNotFound
	}
	if why := idName(f.Name); why != "" && !strings.EqualFold(f.Name, s.list[i].Name) {
		return Agent{}, Agent{}, &Invalid{why}
	}
	if why := s.nameTaken(f.Name, id); why != "" {
		return Agent{}, Agent{}, &Invalid{why}
	}
	if why := commandName(f.Name); why != "" && !strings.EqualFold(f.Name, s.list[i].Name) {
		return Agent{}, Agent{}, &Invalid{why}
	}
	if f.Mode != "" && f.Mode != s.list[i].Mode {
		return Agent{}, Agent{}, &Invalid{ModeFixed}
	}
	if f.Harness != s.list[i].Harness && FilesWhy(f.Harness, s.list[i].Files) != "" {
		return Agent{}, Agent{}, &Invalid{FilesOfAnother}
	}
	a := s.list[i]
	a.set(f)
	switch {
	case f.Home != "" && f.Home != a.Home:
		// A move of home sets the login as a create does (made). The files stay,
		// unused in the person's home, which is never written: the way back is
		// the same edit, and finds them as they were.
		a.Home, a.Login = f.Home, ""
		if a.Home == HomeAgent {
			a.Login = loginOf(a)
		}
	case a.Login != "":
		// Only an agent that has a login is given one again: one saved before
		// 0.7.8 gains none by an edit of its harness or access.
		a.Login = loginOf(a)
	}
	was = s.list[i]
	now, err = e.put(i, a, match)
	return was, now, err
}

// put saves a as the agent at i, still at the version match, as one change made
// by e's caller. The store's lock is held.
func (e Editor) put(i int, a Agent, match agentrow.Version) (Agent, error) {
	s := e.s
	a.Updated = s.now().UTC()
	data, err := json.Marshal(a)
	if err != nil {
		return Agent{}, err
	}
	c := e.change(changedFields(s.list[i], a)...)
	c.If = match
	if a.Version, err = s.b.SetAgentAt(string(a.ID), data, c); err != nil {
		return Agent{}, fmt.Errorf("agents: the agent could not be saved: %w", err)
	}
	s.list = slices.Clone(s.list)
	s.list[i] = a
	return a, nil
}

// FilesOfAnother is why an update that changes an agent's harness is refused:
// the agent has files at paths only the tool it has takes.
const FilesOfAnother = "harness: the agent has files at paths that tool does not take; remove them first"

// ErrNoFile is a path the agent has no file at.
var ErrNoFile = errors.New("agents: the agent has no such file")

// CheckFile says whether agent id may be given f at path now, or, with no f, have
// the file there taken out, as the error the write would answer. It is asked before
// the bytes are kept, so a write that is refused keeps none.
func (s *Store) CheckFile(id ids.AgentID, path string, f *homefiles.File, match agentrow.Version) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, _, err := s.withFile(id, path, f, match)
	return err
}

// withFile is agent id, at its place in the list, with f at path, or with none there
// for no f, or why it cannot be. It is the one check of every write of a file, and
// asks in one order: the version, the path, then the file.
func (s *Store) withFile(id ids.AgentID, path string, f *homefiles.File, match agentrow.Version) (int, Agent, error) {
	i := s.index(id)
	if i < 0 {
		return 0, Agent{}, ErrNotFound
	}
	a := s.list[i]
	if match != agentrow.Any && match != a.Tag() {
		return 0, Agent{}, agentrow.ErrChanged
	}
	// A file that is there can be taken out, whatever its tool takes now, and
	// whatever the agent's home is now: one moved to home person keeps its files.
	_, there := a.Files[path]
	if a.Login == "" && (f != nil || !there) {
		return 0, Agent{}, &Invalid{FilesNeedHome}
	}
	if f != nil || !there {
		if why := FilesWhy(a.Harness, map[string]homefiles.File{path: homefiles.FileOf(nil)}); why != "" {
			return 0, Agent{}, &Invalid{why}
		}
	}
	files := maps.Clone(a.Files)
	switch {
	case f != nil:
		if files == nil {
			files = map[string]homefiles.File{}
		}
		files[path] = *f
		if why := FilesWhy(a.Harness, files); why != "" {
			return 0, Agent{}, &Invalid{why}
		}
	case !there:
		return 0, Agent{}, ErrNoFile
	default:
		delete(files, path)
	}
	a.Files = files
	return i, a, nil
}

// SetFile names f as the agent's file at path, in place of one there. Its bytes
// are in control's file store before this is called, so a row never names a file
// nobody kept. match is UpdateIf's.
func (e Editor) SetFile(id ids.AgentID, path string, f homefiles.File, match agentrow.Version) (Agent, error) {
	return e.writeFile(id, path, &f, match)
}

// RemoveFile takes the file at path out of the agent: ErrNoFile when it has
// none there. Its bytes stay in the store. match is UpdateIf's.
func (e Editor) RemoveFile(id ids.AgentID, path string, match agentrow.Version) (Agent, error) {
	return e.writeFile(id, path, nil, match)
}

func (e Editor) writeFile(id ids.AgentID, path string, f *homefiles.File, match agentrow.Version) (Agent, error) {
	e.s.mu.Lock()
	defer e.s.mu.Unlock()
	i, a, err := e.s.withFile(id, path, f, match)
	if err != nil {
		return Agent{}, err
	}
	return e.put(i, a, match)
}

// Remove removes an agent and ends its key, with every key made below it. Its
// sessions keep their record, and take no more turns: a session's turns run on
// its agent (store.SessionAgent).
func (s *Store) Remove(id ids.AgentID) error { return Editor{s: s}.Remove(id) }

// Remove is Store.Remove, its change made by e's caller.
func (e Editor) Remove(id ids.AgentID) error { return e.RemoveIf(id, agentrow.Any) }

// RemoveIf is Remove of an agent still at the version match, as UpdateIf.
func (e Editor) RemoveIf(id ids.AgentID, match agentrow.Version) error {
	s := e.s
	s.mu.Lock()
	defer s.mu.Unlock()
	i := s.index(id)
	if i < 0 {
		return ErrNotFound
	}
	c := e.change(string(id), string(id)+settings.RemovedKey)
	c.If = match
	if err := s.b.RemoveAgent(string(id), c); err != nil {
		return fmt.Errorf("agents: the agent could not be removed: %w", err)
	}
	s.removed[id], s.were[id] = s.list[i].KeyID, s.list[i].Name
	s.list = append(append([]Agent(nil), s.list[:i]...), s.list[i+1:]...)
	return nil
}

// Resolve is what a turn names, as it is now: a saved agent by id, or a command
// (Command). An agent that was removed is a RemovedError. A harness's name is
// no agent: one with a model runs only as an agent somebody saved.
func (s *Store) Resolve(id ids.AgentID) (Agent, error) {
	a, err := s.Get(id)
	if err == nil {
		return a, nil
	}
	if c, ok := Command(id); ok {
		return c, nil
	}
	s.mu.Lock()
	key, gone := s.removed[id]
	s.mu.Unlock()
	if gone {
		return Agent{}, &RemovedError{KeyID: key}
	}
	return Agent{}, err
}

// Command is what a turn that names id runs when id is a harness with no model:
// a command line, on its one access. It is no agent (his decision, 2026-12-27),
// so it has no id, no name, no mode and no key: it runs in its caller's place
// with its caller's key (queue/box.go).
func Command(id ids.AgentID) (Agent, bool) {
	if !IsCommand(string(id)) {
		return Agent{}, false
	}
	return Agent{Harness: string(id), Access: harness.None}, true
}

// IsCommand says the harness called name runs a command line and no model.
func IsCommand(name string) bool {
	h, ok := harness.Get(name)
	return ok && h.Info().NoModel
}

// commandName is why name cannot be an agent's, or "": a turn that names it runs
// a command.
func commandName(name string) string {
	if name = strings.ToLower(strings.TrimSpace(name)); !IsCommand(name) {
		return ""
	}
	return "name " + strconv.Quote(name) + " is a command's: a turn that names it runs a command line, never an agent. Pick another"
}

// madeID is the shape of the ids CreateFrom makes, in any letters, as names are found.
var madeID = regexp.MustCompile(`(?i)^a_[0-9a-f]{16}$`)

// idName is why name cannot be a new one of an agent, or "": where an agent is named, an id
// is read first, so an agent called as another's id could not be reached by its name. It
// goes by the shape alone, and so tells nobody which ids there are. An agent that had such
// a name before 0.8.0 keeps it. A policy's line may hold an id, so NameWhy allows one.
func idName(name string) string {
	if !madeID.MatchString(name) {
		return ""
	}
	return "name must not have the shape of an agent's id, a_ and 16 hex digits. Pick another"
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
	if f.Needs != nil {
		a.Needs = nil
		if len(f.Needs) > 0 {
			a.Needs = slices.Clone(f.Needs)
		}
	}
}

// loginOf is the login a's harness and access give it (harness.AgentLoginOf).
func loginOf(a Agent) string {
	h, ok := harness.Get(a.Harness)
	if !ok {
		return harness.AgentLoginNone
	}
	return harness.AgentLoginOf(h.Info(), a.Access)
}

// NoPattern is why a new agent's name is refused when it holds *: a policy's
// line names an agent as Agent::<name>, where * is a pattern, so a name with
// one could never be named alone.
const NoPattern = "name must not hold *: a policy's line reads * as a pattern"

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
			return "an agent named " + strconv.Quote(name) + " already exists" // as it was sent: that one may be hidden from who asks
		}
	}
	return ""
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
		{"mode", old.Mode, now.Mode}, {"home", old.Home, now.Home}, {"login", old.Login, now.Login},
		{"files", fmt.Sprint(old.Files), fmt.Sprint(now.Files)}, {"needs", needsText(old.Needs), needsText(now.Needs)}} {
		if f.a != f.b {
			out = append(out, string(now.ID)+"."+f.name)
		}
	}
	if out == nil {
		out = []string{string(now.ID)}
	}
	return out
}

// needsText is list as JSON, to tell a change of it.
func needsText(list []needs.RunnerNeed) string {
	data, _ := json.Marshal(list)
	return string(data)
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
