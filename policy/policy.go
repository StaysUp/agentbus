// Package policy is what an actor may do. Two things live here:
//
//   - The mode (Direct, Copy): where a turn's edits land, in place or in a
//     copy (Within). It decides no action, and says nothing of the box: that
//     is the agent's ask and its key's line (BoxAsk).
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
	// Direct works in the person's folder as it is.
	Direct = "direct"
	// Copy works in its own copy, behind a wall.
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
// mode 0.7.4 removed, is Copy. It had Copy's wall, and the rules it
// added are gone. Any other word is itself. No request may name it.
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

// Within says edits that land as p says land no wider than parent's: a copy is
// within the folder as it is. The one check of two modes: a turn is held to its
// agent's, a workspace a turn makes and a session it sends work to are held to
// the turn's. A policy AgentBus does not know is within nothing, and nothing is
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

// CopyLines are what the key of an agent that works in a copy loses, unless
// whoever makes the agent says its lines: it applies nothing, so its work lands
// when someone else applies it, and it changes no power, its own key's too. They
// are lines like any other, and nothing puts them back once taken off.
func CopyLines() []Rule {
	return []Rule{{Action: Permissions.String()}, {Action: "applyWorkspace"}}
}

// Losing is s with each of rules it does not forbid yet forbidden too, and
// whether that adds any.
func (s Spec) Losing(rules []Rule) (Spec, bool) {
	out, added := s.Clone(), false
	for _, r := range rules {
		if !covered(out.Forbid, r) {
			out.Forbid, added = append(out.Forbid, r), true
		}
	}
	return out, added
}
