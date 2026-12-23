package gateway

import (
	"path"
	"strconv"
	"strings"
)

// RuleUnread says why the guard can never read a command entry of the
// permissions as it is written, or "" when it can. An entry matches a
// command the guard reads word by word (exactMatch, couldMatch), so an entry
// that the guard's own parser reads as other words never matches one: a
// chain (git add && git commit) is two commands, a quote is taken off (echo
// "hi" is echo hi), an assignment or time in front is no word of the command
// (FOO=1 make, time make), and a variable is known only when the command
// runs. Control refuses such an entry when it is saved, with this reason, and
// lists one saved before as not applying. A tool: entry and "*" are not
// command entries: "" for them.
func RuleUnread(rule string) string {
	return RuleUnreadIn("", rule)
}

// RuleUnreadIn is RuleUnread for an entry of the list named list (allow, ask
// or forbid). An allow entry of git and only its options (git -C repo)
// allows nothing (gitOptionsOnly), so it is refused there; in ask or forbid
// it covers every git command, as written, and is kept.
func RuleUnreadIn(list, rule string) string {
	f := strings.Fields(rule)
	if len(f) == 0 || rule == "*" || !commandRule(f) {
		return ""
	}
	if !parsedThrough(rule) {
		return "the shell cannot read it as a command"
	}
	if list == "allow" && gitOptionsOnly(f) {
		return "it is git with only git's options and no subcommand, so it allows no command; add the subcommand, such as " + strconv.Quote(rule+" status") + ", or write git to allow every git command"
	}
	var read []string
	runTime, found := false, false
	eachCommand(rule, 0, func(c command, _ bool) bool {
		if c.probe {
			return true // what an unknown program may run, not the command
		}
		if sameWords(f, c) {
			found = true
			return false
		}
		var ws []string
		for _, w := range c.words {
			if w.kind != exactWord {
				runTime = true
			}
			ws = append(ws, w.text)
		}
		read = append(read, strconv.Quote(strings.Join(ws, " ")))
		return true
	})
	switch {
	case found:
		return ""
	case runTime:
		return "a word of it is known only when the command runs (a variable, ~ or a substitution), so it never matches a command as written"
	case len(read) == 0:
		return "the guard reads no command in it"
	case len(read) == 1:
		return "the guard reads it as the command " + read[0] + ", so as written it never matches one; write it as " + read[0]
	}
	return "the guard reads it as " + strconv.Itoa(len(read)) + " commands (" + strings.Join(read, ", ") + "), and an entry matches one command; write one entry for each"
}

// sameWords says whether c is the entry f as the guard reads it: its program
// by base name, read exactly, as the matcher compares it, and every other
// word read exactly and the same.
func sameWords(f []string, c command) bool {
	if len(c.words) != len(f) {
		return false
	}
	if b, ok := c.words[0].base(); !ok || b != path.Base(f[0]) {
		return false
	}
	for i, w := range c.words[1:] {
		if w.kind != exactWord || w.text != f[i+1] {
			return false
		}
	}
	return true
}
