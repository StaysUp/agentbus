package run

import (
	"strings"
	"time"

	"github.com/staysup/agentbus/ids"
	"github.com/staysup/agentbus/policy"
	"github.com/staysup/agentbus/settings"
)

// Action is one class of what a token may do. Every route of the client API
// names the one class it needs (api/routes.go), and a grant holds a set of
// them. The vocabulary is fixed and generic: no class is for one route, one
// vendor or one program (DESIGN_tokens.md, decided 2026-11-23). Widened to
// uint16 for the ninth class; the width is never serialized.
type Action uint16

const (
	// ActRead reads sessions, turns, their changes and calls, the saved
	// agents and the settings' values.
	ActRead Action = 1 << iota
	// ActRun starts and stops turns, asks other agents, and registers an on
	// for a reply.
	ActRun
	// ActApply applies a workspace's changes to the person's folder.
	ActApply
	// ActSessionCreate opens a session in a workspace the grant holds.
	ActSessionCreate
	// ActWorkspaceCreate makes a new workspace: a folder and a sandbox mode.
	ActWorkspaceCreate
	// ActAdmin is managing AgentBus: changing the settings (the permissions,
	// the instructions), the saved agents (which sign-in or key a turn
	// spends), the tools (whose names the rules match), the runners (a
	// runner's token) and the subscriptions; reading a sign-in in progress;
	// and answering an approval. Only a policy that manages AgentBus holds it
	// (FromPolicy): the person's keys, and a Direct turn, which acts as the
	// person. A Copy or Sandbox turn never does, so it can never lift its own
	// brakes (SOUL v5 principle 8, limit 3).
	ActAdmin
	// ActCopy discards, updates or closes a workspace's copy outside a turn.
	ActCopy
	// ActKeys makes, lists and revokes the person's API keys (api/keys.go).
	// A grant holds it, as it holds admin, only under a policy that manages
	// AgentBus (FromPolicy): every key of the person's, and a Direct turn. A
	// Copy or Sandbox turn never does.
	ActKeys
	// ActMail reads and writes the participant mail (api/mail.go): an
	// external participant's whole authority is this one class, and every
	// turn holds it too (turnActions), so a managed agent exchanges mail
	// with participants.
	ActMail

	// AllActions is every class: the owner's.
	AllActions = ActRead | ActRun | ActApply | ActSessionCreate | ActWorkspaceCreate | ActAdmin | ActCopy | ActKeys | ActMail
)

// Has says a holds every class in b. The empty class is held by no one, so a
// route that names none is refused to every token.
func (a Action) Has(b Action) bool { return b != 0 && a&b == b }

// String names the classes in a, in the vocabulary's order.
func (a Action) String() string {
	var out []string
	for i, n := range []string{"read", "run", "apply", "session.create", "workspace.create", "admin", "copy", "keys", "mail"} {
		if a&(1<<i) != 0 {
			out = append(out, n)
		}
	}
	return strings.Join(out, " ")
}

// Where is the place a request acts in: one session, one workspace, every
// workspace (control's state as a whole, such as the list of all sessions),
// or none (Nowhere: a request that holds no workspace's data, such as the
// saved agents). Each is stated: the zero value, like InSession("") or
// InWorkspace(""), is a place that is missing, and May refuses it for every
// grant (review P1, 2026-11-25: an empty ?session= on the event stream read as
// no place, so it was allowed and streamed every session's events).
type Where struct {
	Session   string
	Workspace ids.WorkspaceID
	every     bool
	none      bool
}

// Everywhere is every workspace: control's state as a whole.
var Everywhere = Where{every: true}

// Nowhere is a request that holds no workspace's data: the class alone
// decides it.
var Nowhere = Where{none: true}

// InSession is the place of a request on session s.
func InSession(s string) Where { return Where{Session: s} }

// InWorkspace is the place of a request on workspace ws.
func InWorkspace(ws ids.WorkspaceID) Where { return Where{Workspace: ws} }

// Every says w is every workspace.
func (w Where) Every() bool { return w.every }

// None says w holds no workspace's data (Nowhere).
func (w Where) None() bool { return w.none }

// Missing says w names no place at all: the zero value, or a session or
// workspace given as "".
func (w Where) Missing() bool {
	return !w.every && !w.none && w.Session == "" && w.Workspace == ""
}

// Reach is where a grant may act: which places, for which class. The owner's
// reach is every workspace (EveryWorkspace). An agent turn's reach is the
// owner's narrowed by the limits the owner set for agents; it reads the
// record, so the API builds it (api/authority.go).
type Reach interface {
	// Holds says act may happen at w: a session, a workspace, or every
	// workspace. It is never asked about none or a missing place.
	Holds(act Action, w Where) (bool, error)
}

type everyWorkspace struct{}

func (everyWorkspace) Holds(Action, Where) (bool, error) { return true, nil }

// EveryWorkspace is the owner's reach: every place, for every class.
var EveryWorkspace Reach = everyWorkspace{}

type nowhereReach struct{}

func (nowhereReach) Holds(Action, Where) (bool, error) { return false, nil }

// NowhereReach is a grant's reach that holds no place: it may act only where
// the class alone decides (Nowhere), so every session and workspace is
// refused at the door whatever the class. A participant's mail grant carries
// it: ActMail alone, and no side door around session
// visibility.
var NowhereReach Reach = nowhereReach{}

// Grant is the authority a request carries: its owner's, minus the limits the
// owner set for the agent it acts through. The API resolves every token it
// takes to one (api/api.go, authorized), and every route asks it one question
// at one door (May): may this action happen in this place.
//
// Every grant holds the classes its policy gives (FromPolicy). An API key's
// policy is the one stored with it; the person's keys are Direct and hold
// every class in every workspace. An agent turn's policy is its job's
// (jobs.PolicyOf), and its grant names the turn the owner acts through: its
// session and turn, Root (the session the person's turn ran in) and Depth
// (how many agents asked in a row before it). One function reads all of it
// from the turn's job (jobs.TurnGrant).
type Grant struct {
	// Owner is the owner whose authority this is: an API key's, or the
	// owner a turn's job records. The record names it beside the actor on
	// every event.
	Owner ids.OwnerID
	// Actions are the classes the grant holds.
	Actions Action
	// Reach is where it may act. Nil reaches nowhere: an empty grant may do
	// nothing.
	Reach Reach

	// The API key the owner acts with (queue.Key): its id and name, from
	// control's table, never from the request. Both empty for a turn's job
	// key.
	KeyID, KeyName string

	// The external participant the owner acts with (queue.Participant):
	// its id and name, from control's table, never from the request. Both
	// empty for a key or a turn. A participant never stands in for a key
	// here: the record names which of the two acted on every event.
	ParticipantID, ParticipantName string

	// The agent the owner acts through: the turn whose token this is. All
	// empty when the owner acts with their own token.
	Session, Turn string
	Root          string
	Depth         int
	// Policy is what the grant's actor may do: a key's stored policy, or a
	// turn's job's (jobs.PolicyOf). Its classes come from it (FromPolicy). A
	// turn grant under any policy but Direct is held as a walled one: it
	// reaches only its own copy and the copies its session made, and never
	// applies.
	Policy policy.Policy
	// Agent is the saved agent the turn runs as, from its job (the session's
	// agent when the turn was asked for); empty for a command line or a turn
	// named by harness alone. With Owner (for whom) it is the identity the
	// turn acts with, and what the record names on what the turn does.
	Agent ids.AgentID
	// Harness is the turn's harness, such as claude, when the job names it.
	Harness string
	// Rules is the version of the rules the turn took at its start
	// (settings.Snapshot.PolicyVersion), and RulesAt when it took them.
	// Everything the turn does is decided by them: its commands and tools at
	// the gateway, and its calls to the API (O2.4). Empty for the owner's own
	// token, which no rule holds.
	Rules   settings.Version
	RulesAt time.Time
}

// Direct says g's policy is Direct: the person's, acting with no wall.
func (g Grant) Direct() bool { return g.Policy.Mode == policy.Direct }

// May says g may do act at w: it holds the class, and its reach holds the
// place. A request that acts in no workspace (Nowhere) needs the class only.
// A missing place is refused, whoever asks: no grant reads it as allowed.
func (g Grant) May(act Action, w Where) (bool, error) {
	if !g.Actions.Has(act) || g.Reach == nil || w.Missing() {
		return false, nil
	}
	if w.None() {
		return true, nil
	}
	return g.Reach.Holds(act, w)
}

// turnActions are what a policy that does not manage AgentBus holds: every
// class but admin and keys.
const turnActions = AllActions &^ ActAdmin &^ ActKeys

// FromPolicy is the classes a grant under p holds. It reads
// policy.LimitsOf, the one function the wall comes from too: every class
// when p manages AgentBus (Direct), else every class but admin and keys
// (Copy, Sandbox). A policy AgentBus does not know holds none.
func FromPolicy(p policy.Policy) Action {
	switch {
	case !p.Known():
		return 0
	case policy.LimitsOf(p).Manage:
		return AllActions
	}
	return turnActions
}

// OwnerGrant is the person's own grant: Direct, everything, everywhere, for
// owner.
func OwnerGrant(owner ids.OwnerID) Grant {
	return Grant{Owner: owner, Policy: policy.Of(policy.Direct), Actions: AllActions, Reach: EveryWorkspace}
}

// ForTurn is g, a turn's owner, policy and place in its request tree as its
// job records them, as the grant the turn's token carries: the classes its
// policy gives (FromPolicy), with no exception. Its reach reads the record,
// so the API works it out at its door, once per request
// (api/authority.go). Until then it reaches nowhere.
func ForTurn(g Grant) Grant {
	g.Actions, g.Reach = FromPolicy(g.Policy), nil
	return g
}

// KeyGrant is an API key's grant: the owner's authority under the key's
// stored policy p, acted with through the key named name (id). A Direct key,
// as every key of the person's is, holds every class, everywhere. A key
// under a narrower policy holds nothing: no key is tied to a copy, so what a
// Copy key would reach is not defined, and none is made (api/keys.go).
func KeyGrant(owner ids.OwnerID, id, name string, p policy.Policy) Grant {
	g := Grant{Owner: owner, Policy: p, KeyID: id, KeyName: name}
	if a := FromPolicy(p); a == AllActions {
		g.Actions, g.Reach = a, EveryWorkspace
	}
	return g
}

// ParticipantGrant is an external participant's grant (queue.Participant):
// mail and nothing else, and no place. Its actions are ActMail alone and its
// reach is NowhereReach, so every session and workspace is refused at the
// door whatever the route asks: a participant reaches the team through its
// inbox, never through a turn's place, and no route's class check can widen
// it. The participant is named by its own id and name, never
// standing in for a key.
func ParticipantGrant(owner ids.OwnerID, id, name string) Grant {
	return Grant{Owner: owner, ParticipantID: id, ParticipantName: name, Actions: ActMail, Reach: NowhereReach}
}
