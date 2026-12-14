// Package policy is what an actor may do: every actor has a key, and every
// key has a policy (his call, 2026-12-10, plans/DESIGN_authority.md, "Keys
// and policies, in four lines"). The person's keys and sign-in keys hold the
// person's policy, Direct. Everything below them (a key made by a key or by
// a turn, a turn, the turns it asks) gets the same policy or a narrower one,
// never a wider one (Within). One policy is stored per saved agent and per
// key, and both of its limits come from it in one function (LimitsOf): the
// wall the runner sets up, and what the key may do on the API.
//
// In this first slice a policy holds only its preset, Direct, Copy or
// Sandbox. Finer limits later become more fields of the same struct, and
// Within and LimitsOf read them too.
//
// The package imports nothing of the module, so every package may use it:
// the queue (which keeps the keys and holds a turn to its agent's mode), the
// runner (which builds the wall) and the API (which builds the grant).
package policy

// The presets, the same words as settings.ModeDirect, ModeCopy and
// ModeSandbox and queue.ModeDirect, ModeCopy and ModeSandbox.
const (
	// Direct is the person: no wall, every action, managing AgentBus
	// included.
	Direct = "direct"
	// Copy works in its own copy behind a wall, and acts only on its own
	// work.
	Copy = "copy"
	// Sandbox is Copy under the person's permission rules: the same wall,
	// the network open as in Copy.
	Sandbox = "sandbox"
)

// Policy is what one actor may do: one stored per saved agent and per key.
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

// Limits are what a policy lets its actor do, on both sides: the machine's
// (the wall) and AgentBus's (the key's actions and reach).
type Limits struct {
	// Manage: the actor may manage AgentBus as the person does: the
	// settings, the saved agents, the tools, the runners, the keys, the
	// approvals (run.ActAdmin and run.ActKeys).
	Manage bool
	// OwnOnly: the actor reaches only its own copy and the copies its
	// session made, and never applies. A key has no home copy: it reaches
	// the workspaces and sessions it opened, and what those made. False: it reaches what the person
	// reaches.
	OwnOnly bool
	// Wall is the wall its processes run in: "" for none, WallCopy or
	// WallSandbox.
	Wall string
}

// LimitsOf is the one function both of p's limits come from (point 4 of the
// design): the wall the runner sets up and what the key may do. Direct
// manages AgentBus, reaches everything and runs with no wall. Copy and
// Sandbox act only on their own work, in their wall. A policy AgentBus does
// not know may do nothing and runs in the tightest wall.
func LimitsOf(p Policy) Limits {
	switch p.Mode {
	case Direct:
		return Limits{Manage: true}
	case Copy:
		return Limits{OwnOnly: true, Wall: WallCopy}
	}
	return Limits{OwnOnly: true, Wall: WallSandbox}
}
