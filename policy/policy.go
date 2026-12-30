// Package policy is what an actor may do. Two things live here:
//
//   - The words of a saved agent's and a workspace's mode (Direct, Copy).
//   - The lines (Spec, Rule) a key holds, and the one function that decides
//     every action of a key or a turn by them (Decide), up the key's whole
//     chain (DESIGN_policy.md, sections 3 to 6).
//
// The package imports nothing of the module, so every package may use it:
// the queue (which keeps the keys) and the API (which decides at its door).
package policy

import "strings"

// The modes, the same words as settings.ModeDirect and ModeCopy.
const (
	// Direct works in the person's folder as it is.
	Direct = "direct"
	// Copy worked in a copy of it. Copy is retired (0.7.7): the word is read
	// from what an earlier release stored, and never written.
	Copy = "copy"
)

// StoredMode is a mode read from what an earlier release stored: sandbox, the
// mode 0.7.4 removed, is Copy. It had Copy's wall, and the rules it
// added are gone. Any other word is itself. No request may name it.
func StoredMode(mode string) string {
	if mode == "sandbox" {
		return Copy
	}
	return mode
}

// BoxNone is an agent's box: none, which every agent has since 0.7.9, and the one
// object of type Box: Box::none.
const BoxNone = "none"

// BoxAsker was an agent that ran in the box of whoever asked it (box: asker). A
// request may still say it, until 1.0, and nothing uses it.
const BoxAsker = "asker"

// BoxAsk is the question of a turn that asks for no box: may it run without
// one. No turn is asked it since 0.7.9, when every turn runs without the box. The
// word stays in a key's lines, so a stored key loads and a narrower one is judged
// as before.
func BoxAsk() Ask { return Ask{Action: "box", On: Named(Box, BoxNone)} }

// BoxCure is what to change in the line that refused BoxAsk (Decision.Line), in
// words for the person: a level skips box by its except, a line on box itself goes,
// and an allow list names it.
func BoxCure(line string) string {
	action, rest, _ := strings.Cut(line, " ")
	if action == "forbid" {
		action, rest, _ = strings.Cut(rest, " ")
		switch _, level := LevelOf(action); {
		case level && strings.Contains(" "+rest, " except "):
			return `Add "box" to the except of that line`
		case level:
			return `Add "except": ["box"] to that line`
		}
		return "Take that line off the key"
	}
	return `Add {"action": "box", "on": "Box::none"} to its allow list`
}
