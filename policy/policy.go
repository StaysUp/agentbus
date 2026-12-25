// Package policy is what an actor may do. Two things live here:
//
//   - The mode (Direct, Copy): where a turn's edits land and where on
//     the record it reaches (Within, LimitsOf). It says nothing of the box:
//     that is the agent's ask and its key's line (BoxAsk).
//   - The lines (Spec, Rule) a key holds, and the one function that decides
//     every action of a key or a turn by them (Decide), up the key's whole
//     chain (DESIGN_policy.md, sections 3 to 6).
//
// The package imports nothing of the module, so every package may use it:
// the queue (which keeps the keys, holds a turn to its agent's mode and
// decides its box) and the API (which decides at its door).
package policy

// The modes, the same words as settings.ModeDirect and ModeCopy and
// queue.ModeDirect and ModeCopy.
const (
	// Direct works in the person's folder as it is, every workspace in reach.
	// What it may do is its key's lines' (Decide).
	Direct = "direct"
	// Copy works in its own copy behind a wall, and acts only on its own
	// work.
	Copy = "copy"
)

// Policy is a saved agent's or a turn's mode. A key's lines are a Spec, held
// apart (Link), since a key is tied to no copy.
type Policy struct {
	// Mode is Direct or Copy.
	Mode string
}

// Of is the policy of a mode, as an agent, a job or a caller names it.
func Of(mode string) Policy { return Policy{Mode: StoredMode(mode)} }

// StoredMode is a mode read from what an earlier release stored: sandbox, the
// mode 0.7.4 removed, is Copy. It had Copy's wall and Copy's reach, and the
// rules it added are gone. Any other word is itself. No request may name it.
func StoredMode(mode string) string {
	if mode == "sandbox" {
		return Copy
	}
	return mode
}

// room orders the modes: Direct ⊇ Copy.
var room = map[string]int{Direct: 1, Copy: 0}

// Known says p is a policy AgentBus knows.
func (p Policy) Known() bool {
	_, ok := room[p.Mode]
	return ok
}

// Within says p is the same as parent or narrower: the only narrowing check
// in AgentBus. A key a key makes, a turn a key starts, a session an agent
// opens in a named workspace, an ask: each is held to its maker by this
// call. A policy AgentBus does not know is within nothing, and nothing is
// within it.
func (p Policy) Within(parent Policy) bool {
	r, ok := room[p.Mode]
	pr, pok := room[parent.Mode]
	return ok && pok && r <= pr
}

// BoxNone is an agent's ask for no box (box: none), and the one object of type
// Box: Box::none. Any other word, and none, is the box.
const BoxNone = "none"

// BoxAsk is the question of a turn that asks for no box: may it run without
// one. Holding the line drops no box by itself; the agent must ask too.
func BoxAsk() Ask { return Ask{Action: "box", On: Named(Box, BoxNone)} }

// Limits are what a mode gives its actor: where it reaches.
// What it may do is no mode's but permissions (Under): its key's lines decide it (Decide).
type Limits struct {
	// OwnOnly: the actor reaches only its own copy and the copies its
	// session made, and never applies. False: it reaches what the person
	// reaches.
	OwnOnly bool
}

// LimitsOf is where a turn of p reaches. Direct reaches everything. Copy and a
// policy AgentBus does not know act only on their own work.
func LimitsOf(p Policy) Limits { return Limits{OwnOnly: p.Mode != Direct} }

// Under is chain with what mode p takes from a turn. A Copy turn has
// no permissions, whatever its key holds: it could make a key that is under no
// wall. (The box is decided on the key's chain alone, before the turn runs.) A job of no known mode, such as a command a turn handed over
// (run_command), may do nothing on the API, as before 0.7.3. It is one more link
// at the end of the chain, so Decide knows no modes. A Direct turn loses
// nothing. It goes with the modes, in 0.7.4.
func Under(chain []Link, p Policy) []Link {
	if p.Mode == Direct || len(chain) == 0 {
		return chain // with no key, Decide refuses it and says so
	}
	last := Link{Key: "mode_unknown", Spec: &Spec{Allow: []Rule{}}}
	if p.Known() {
		last = Link{Key: "mode_" + p.Mode, Spec: &Spec{Forbid: []Rule{{Action: Permissions.String()}}}}
	}
	return append(append(make([]Link, 0, len(chain)+1), chain...), last)
}
