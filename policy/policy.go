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
