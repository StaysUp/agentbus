package settings

// The modes a turn runs in, as its job names them (queue.TurnMode). Direct
// works in the folder as it is and reaches every workspace on its machine.
// Copy and Sandbox work in a copy behind a wall, reach only their own copy and
// the copies their session made, and never apply. Sandbox also runs under the
// permission rules. A turn's mode decides what its grant may do (run.Grant).
const (
	ModeDirect  = "direct"
	ModeCopy    = "copy"
	ModeSandbox = "sandbox"
)

// MayApply is the one rule of whether a turn of mode may apply a workspace's
// changes to the person's folder, under p, the rules it took at its start.
// madeBySession says the workspace is one the turn's session made. A Copy or
// Sandbox turn never applies: its work lands when the person, or a Direct
// agent, applies it. A Direct turn applies a workspace its session made, and
// any other in its reach when the Agents may apply switch ([agent_api]
// apply) is on: a guard the owner sets, since a Direct turn acts as the
// owner. Nothing else reads the switch. The owner's own token is no turn,
// and applies.
func MayApply(mode string, p Policy, madeBySession bool) bool {
	return mode == ModeDirect && (madeBySession || p.AgentAPI.Apply != nil && *p.AgentAPI.Apply)
}
