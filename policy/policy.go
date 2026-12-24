// Package policy is what an actor may do. Two things live here, side by side
// until 0.7.4 retires the first:
//
//   - The mode (Direct, Copy, Sandbox): the wall a turn's processes run in
//     and where on the record a turn reaches (Within, LimitsOf).
//   - The lines (Spec, Rule) a key holds, and the one function that decides
//     every action of a key or a turn by them (Decide), up the key's whole
//     chain (DESIGN_policy.md, sections 3 to 6).
//
// The package imports nothing of the module, so every package may use it:
// the queue (which keeps the keys and holds a turn to its agent's mode), the
// runner (which builds the wall) and the API (which decides at its door).
package policy

// The presets, the same words as settings.ModeDirect, ModeCopy and
// ModeSandbox and queue.ModeDirect, ModeCopy and ModeSandbox.
const (
	// Direct works as the person does: no wall, every workspace in reach.
	// What it may do is its key's lines' (Decide).
	Direct = "direct"
	// Copy works in its own copy behind a wall, and acts only on its own
	// work.
	Copy = "copy"
	// Sandbox is Copy under the person's permission rules: the same wall,
	// the network open as in Copy.
	Sandbox = "sandbox"
)

// Policy is a saved agent's or a turn's mode. A key's lines are a Spec, held
// apart (Link), since a key is tied to no copy.
type Policy struct {
	// Mode is the preset: Direct, Copy or Sandbox.
	Mode string
}

// Of is the policy of preset mode.
func Of(mode string) Policy { return Policy{Mode: mode} }

// room orders the presets: Direct ⊇ Copy ⊇ Sandbox.
var room = map[string]int{Direct: 2, Copy: 1, Sandbox: 0}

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

// The walls LimitsOf names: run.WallCopy and run.WallSandbox, queue.WallCopy
// and queue.WallSandbox are the same words.
const (
	WallCopy    = "copy"
	WallSandbox = "sandbox"
)

// Limits are what a mode gives its actor: its wall, and where it reaches.
// What it may do is no mode's but permissions (Under): its key's lines decide it (Decide).
type Limits struct {
	// OwnOnly: the actor reaches only its own copy and the copies its
	// session made, and never applies. False: it reaches what the person
	// reaches.
	OwnOnly bool
	// Wall is the wall its processes run in: "" for none, WallCopy or
	// WallSandbox.
	Wall string
}

// LimitsOf is the one function both of p's limits come from: the wall the
// runner sets up and where its turn reaches. Direct reaches everything and
// runs with no wall. Copy and Sandbox act only on their own work, in their
// wall. A policy AgentBus does not know runs in the tightest wall.
func LimitsOf(p Policy) Limits {
	switch p.Mode {
	case Direct:
		return Limits{}
	case Copy:
		return Limits{OwnOnly: true, Wall: WallCopy}
	}
	return Limits{OwnOnly: true, Wall: WallSandbox}
}

// Under is chain with what mode p takes from a turn. A Copy or Sandbox turn has
// no permissions, whatever its key holds: it could make a key that is under no
// wall. A job of no known mode, such as a command a turn handed over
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
