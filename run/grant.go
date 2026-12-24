package run

import (
	"time"

	"github.com/staysup/agentbus/ids"
	"github.com/staysup/agentbus/policy"
	"github.com/staysup/agentbus/settings"
)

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

// Nowhere is a request that holds no workspace's data: the policy alone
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

// Reach is where a grant may act: which places. What it may do there is its
// policy's (policy.Decide); the reach is the place check the modes keep
// until 0.7.4. A key's reach is every workspace (EveryWorkspace). An agent
// turn's reach is narrowed by its mode; it reads the record, so the API
// builds it (api/authority.go).
type Reach interface {
	// Holds says the operation op (a route's op, such as applyWorkspace,
	// which a reach may hold apart) may happen at w: a session, a workspace,
	// or every workspace. It is never asked about none or a missing place.
	Holds(op string, w Where) (bool, error)
}

type everyWorkspace struct{}

func (everyWorkspace) Holds(string, Where) (bool, error) { return true, nil }

// EveryWorkspace is a key's reach: every place.
var EveryWorkspace Reach = everyWorkspace{}

// Grant is the authority a request carries. The API resolves every token it
// takes to one (api/api.go, authorized). What it may do is decided by one
// function, policy.Decide, over its Chain; where it may do it is its Reach
// (May), the place check the modes keep until 0.7.4.
//
// An API key's chain is the key's own lines and those of every key above it
// (made_by). A turn's is that of the key it acts with, as it was when the
// turn started, with what its mode takes away as the last link
// (policy.Under). A turn's grant names the turn the owner acts through: its
// session and turn, Root (the session the person's turn ran in) and Depth
// (how many agents asked in a row before it). One function reads it from the
// turn's job (jobs.TurnGrant); the chain is read at the door.
type Grant struct {
	// Owner is the owner whose authority this is: an API key's, or the
	// owner a turn's job records. The record names it beside the actor on
	// every event.
	Owner ids.OwnerID
	// Chain is the policy chain the grant acts under, the root key first
	// (queue.Chain). Empty decides nothing yes (policy.Decide).
	Chain []policy.Link
	// Reach is where it may act. Nil reaches nowhere: an empty grant may do
	// nothing.
	Reach Reach

	// The API key the owner acts with (queue.Key): its id and name, from
	// control's table, never from the request. Both empty for a turn's job
	// key.
	KeyID, KeyName string
	// Acts is the key KeyID acts with: itself, or, for a key the cockpit's
	// sign-in made, the key that made it. An on it registers holds this one,
	// so signing in again ends no on. Empty for a turn.
	Acts string

	// The agent the owner acts through: the turn whose token this is. All
	// empty when the owner acts with their own token.
	Session, Turn string
	Root          string
	Depth         int
	// Policy is the grant's mode: Direct for a key, a turn's job's
	// (jobs.PolicyOf). A turn grant under any mode but Direct is held as a
	// walled one: it reaches only its own copy and the copies its session
	// made, and never applies. What it may do is its chain's (Decide).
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

// May says g's reach holds w for the operation op. A request that acts in no
// workspace (Nowhere) needs no reach. A missing place is refused, whoever
// asks: no grant reads it as allowed. What g may do is not asked here: the
// API asks policy.Decide (Decide).
func (g Grant) May(op string, w Where) (bool, error) {
	if g.Reach == nil || w.Missing() {
		return false, nil
	}
	if w.None() {
		return true, nil
	}
	return g.Reach.Holds(op, w)
}

// Decide is policy.Decide over g's chain: whether g may do what ask says, and
// the line that decided.
func (g Grant) Decide(ask policy.Ask) policy.Decision { return policy.Decide(g.Chain, ask) }

// ForTurn is g, a turn's owner, mode and place in its request tree
// as its job records them, as the grant the turn's token carries. Its chain
// and its reach read the record, so the API works them out at its door, once
// per request (api/authority.go). Until then it may do nothing, nowhere.
func ForTurn(g Grant) Grant {
	g.Chain, g.Reach = nil, nil
	return g
}

// KeyGrant is an API key's grant: the owner's authority under the key's
// chain (its lines and those of every key above it), acted with through the
// key named name (id). A key is tied to no copy, so it reaches every
// workspace; what it may do there its chain decides.
func KeyGrant(owner ids.OwnerID, id, name string, chain []policy.Link) Grant {
	return Grant{Owner: owner, Policy: policy.Of(policy.Direct), KeyID: id, KeyName: name, Acts: id, Chain: chain, Reach: EveryWorkspace}
}
