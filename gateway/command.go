package gateway

// The guard's command matcher. A forbid entry such as "git push" is a command
// and its leading words. A model writes commands in many shapes: chained with
// && (Claude Code, 2026-11-08), or with git's global options before the
// subcommand, as in "git -C repo push" (codex-cli 0.164.0, 2026-11-08, which
// the first prefix rule missed, so the push ran). So the command line is
// parsed as shell, with mvdan.cc/sh, and every simple command in it is
// matched alone: inside pipelines, && and ||, subshells, $(…), backquotes,
// here-documents and here-strings fed to a shell, and sh -c scripts.
//
// It decides only what it reads exactly (cmdwords.go). A word known only at
// run time, a wrapper's option it does not know, a script built at run time
// or a line it cannot parse is never allowed: it is held, or refused when a
// forbid entry could be it. A command run from a script written earlier is
// not seen.

import (
	"path"
	"regexp"
	"strings"

	"mvdan.cc/sh/v3/syntax"
)

// Decision is the gateway's verdict on a command line, or on one simple
// command within it. A stricter decision has the higher value, so a whole line
// takes the maximum over its parts: one refused part refuses the line, one
// asked (or unlisted-under-ask) part holds it, and a line runs only when every
// part is allowed.
type Decision int

const (
	Allow  Decision = iota // on the allow list, or allowed once for this turn
	Ask                    // held for a person
	Refuse                 // never run
)

// Rules are a turn's three command lists and the decision for a command on
// none of them (Unlisted, Ask or Refuse: never Allow — an unlisted command is
// never let through silently).
type Rules struct {
	Allow, Ask, Forbid []string
	Unlisted           Decision
}

// guards says whether these rules can refuse or hold any command: an unlisted
// default other than Allow, or a forbid or ask entry. When they cannot, and no
// command is allowed once, the reply need not be read.
func (r Rules) guards() bool {
	return r.Unlisted != Allow || len(r.Forbid) > 0 || len(r.Ask) > 0
}

// classify decides a whole command line. It walks every simple command in the
// line — through chains (; && || & | and newlines), subshells, sh -c, eval,
// sudo, and the transparent env and VAR= prefixes — and takes the strictest
// decision. rule is the ask or forbid entry that drove an Ask or a Refuse, ""
// when the unlisted default drove it (a command on no list).
func classify(r Rules, line string) (Decision, string) {
	dec, rule := Allow, ""
	eachCommand(line, 0, func(c command, soft bool) bool {
		d, ru := decideCommand(r, c, soft)
		if d > dec {
			dec, rule = d, ru
		}
		return dec < Refuse // once refused, nothing stricter can follow
	})
	return dec, rule
}

// DecideCommand decides a whole command line by r, as the guard decides a
// turn's shell command: the strictest decision over every simple command in
// it. rule is the ask or forbid entry that drove an Ask or a Refuse, "" when
// the unlisted default drove it. A command AgentBus runs for a turn (POST
// /api/v0/commands) is decided by it, by the same rules.
func DecideCommand(r Rules, line string) (Decision, string) { return classify(r, line) }

// decideCommand decides one simple command: forbid wins, then a named ask
// entry, then a named allow entry, then a wildcard ask, then a wildcard allow.
// A probe, what an unknown program may run, is decided by forbid and named
// ask entries only. A forbid or ask entry the command could be refuses or holds it. A
// command whose name is not read exactly is never allowed: it takes the
// unlisted default, and at least a hold. Only an allow entry the command
// matches exactly allows it. A command on no list takes the unlisted default,
// unless soft — a wrapper (env, sudo, sh -c) whose inner command is decided
// on its own and governs — in which case it is let through so an allowed
// inner keeps its decision (env FOO=1 git fetch runs when git fetch is
// allowed).
func decideCommand(r Rules, c command, soft bool) (Decision, string) {
	if rule, ok := firstMatch(r.Forbid, c, couldMatch); ok {
		return Refuse, rule
	}
	ask := pinned(r.Ask)
	if c.probe {
		// A probe is held by every named ask entry, git --no-pager too: no
		// later step holds it.
		ask = named(r.Ask)
	}
	if rule, ok := firstMatch(ask, c, couldMatch); ok {
		return Ask, rule
	}
	if c.probe {
		// A probe only refuses or holds, and a wildcard ask does not hold
		// it: the command it is a word of is held by the wildcard already,
		// unless a named allow entry allows that command (next).
		return Allow, ""
	}
	// A named allow entry wins over a wildcard ask, as tool:<name> does over
	// tool:* (DecideTool): an "always" under ask * adds the command, and it
	// must run next time.
	if c.nameExact() {
		if _, ok := firstMatch(named(r.Allow), c, exactMatch); ok {
			return Allow, ""
		}
	}
	if rule, ok := firstMatch(r.Ask, c, couldMatch); ok {
		return Ask, rule
	}
	if !c.nameExact() {
		return max(Ask, r.Unlisted), ""
	}
	if _, ok := firstMatch(r.Allow, c, exactMatch); ok {
		return Allow, ""
	}
	if soft {
		return Allow, ""
	}
	return r.Unlisted, ""
}

// forbidden returns the first entry of rules that one of line's simple
// commands could be, and whether one could.
func forbidden(rules []string, line string) (string, bool) {
	if len(rules) == 0 {
		return "", false
	}
	rule, found := "", false
	eachCommand(line, 0, func(c command, _ bool) bool {
		if r, ok := firstMatch(rules, c, couldMatch); ok {
			rule, found = r, true
			return false
		}
		return true
	})
	return rule, found
}

// maxNesting bounds sh -c inside sh -c.
const maxNesting = 4

// maxWork and workPerByte bound the work of one walk: maxWork, and workPerByte
// more for each byte of the line, so a long script is read whole. A unit is a
// byte parsed or a word of a command emitted, and parseWork is the fixed cost
// of a parse. Nesting alone bounds no work: each level may read every tail of
// its words again (eval eval …, a xargs b xargs …).
const (
	maxWork     = 1 << 22
	workPerByte = 64
	parseWork   = 64
)

func parse(line string) (*syntax.File, error) {
	return syntax.NewParser(syntax.Variant(syntax.LangBash)).Parse(strings.NewReader(line), "")
}

// eachCommand calls fn for every simple command in line: the command itself,
// the inner command of each wrapper (sudo, env, nohup, …), the commands of
// every sh -c / eval script, and the probes of what an unknown program may run
// (walker.call). soft marks a wrapper stage whose inner command follows and
// governs: its own unlisted default is let through so that env FOO=1 git
// fetch keeps git fetch's decision, while the wrapper is still checked
// against forbid and ask (so "env" or "sudo" can be forbidden). What cannot be
// read is unknownCommand. fn returns false to stop the walk. depth bounds sh
// -c inside sh -c.
func eachCommand(line string, depth int, fn func(c command, soft bool) bool) {
	newWalker(line, fn).line(line, depth, false)
}

// parsedThrough says whether the parser read line and every script it hands
// to a shell, at every depth. Only such a line suggests rules (2026-11-24:
// bash -c "echo hi; import sys'" parsed outside, and its inner script, cut
// into runs of words, suggested "hi import" and "sys").
func parsedThrough(line string) bool {
	ok := true
	w := newWalker(line, func(command, bool) bool { return ok })
	w.unparsed = func() { ok = false }
	w.line(line, 0, false)
	return ok
}

// walker walks the simple commands of a line and calls fn for each.
type walker struct {
	fn func(c command, soft bool) bool
	// unparsed, when set, is called for each line or script a shell runs
	// that the parser cannot read, and when the walk is cut short by its work.
	unparsed  func()
	stopped   bool
	count     int // commands emitted so far
	work      int // left of the walk's work (maxWork)
	braceWork int // left of the walk's brace expansion (maxBraceWork)
}

func newWalker(line string, fn func(c command, soft bool) bool) *walker {
	return &walker{fn: fn, work: maxWork + workPerByte*len(line), braceWork: maxBraceWork}
}

// spend takes n from the walk's work. When less is left, the rest of the line
// is not read: it could be any command, so it is one unknownCommand, and the
// walk stops. That command is never a probe, since what is not read may hold
// commands the line surely runs. It returns false once the walk has stopped.
func (w *walker) spend(n int) bool {
	if w.stopped {
		return false
	}
	if n <= w.work {
		w.work -= n
		return true
	}
	w.stopped = true
	if w.unparsed != nil {
		w.unparsed()
	}
	w.fn(unknownCommand, false)
	return false
}

// emit calls fn with c, a probe when probe is set. It returns false once fn
// has asked to stop, or the walk's work is spent.
func (w *walker) emit(c command, soft, probe bool) bool {
	if !w.spend(1 + len(c.words)) {
		return false
	}
	w.count++
	c.probe = c.probe || probe
	if !w.fn(c, soft) {
		w.stopped = true
	}
	return !w.stopped
}

// line walks a command line, or a script a command hands to a shell.
func (w *walker) line(line string, depth int, probe bool) bool {
	if depth > maxNesting {
		if w.unparsed != nil {
			w.unparsed()
		}
		return w.emit(unknownCommand, false, probe)
	}
	if !w.spend(parseWork + len(line)) {
		return false
	}
	f, err := parse(line)
	if err != nil {
		if w.unparsed != nil {
			w.unparsed()
		}
		// A line the parser cannot read is not read: the shell may still run
		// some of it, so it could be any command.
		return w.emit(unknownCommand, false, probe)
	}
	return w.file(f, depth, probe)
}

func (w *walker) file(f syntax.Node, depth int, probe bool) bool {
	syntax.Walk(f, func(n syntax.Node) bool {
		if w.stopped {
			return false
		}
		st, ok := n.(*syntax.Stmt)
		if !ok {
			return true
		}
		if d, ok := st.Cmd.(*syntax.DeclClause); ok {
			// export, declare, local, readonly: no program runs, but the
			// shell may expand a value it sets once more.
			for _, o := range d.Args {
				if !w.reread(o, depth) {
					return false
				}
			}
			return !w.stopped
		}
		call, ok := st.Cmd.(*syntax.CallExpr)
		if !ok {
			return true
		}
		if len(call.Args) == 0 {
			// A line of only assignments runs no command, so w.call has
			// nothing to decide, but the shell may expand a value it sets
			// once more (PS4, BASH_ENV).
			for _, a := range call.Assigns {
				if !w.reread(a, depth) {
					return false
				}
			}
		}
		w.call(st, w.readWords(call.Args), readAssigns(call.Assigns), depth, probe, nil)
		return !w.stopped
	})
	return !w.stopped
}

// rereadEnd closes the here-document reread builds. A value that holds it is
// not read as a here-document.
const rereadEnd = "AGENTBUS_REREAD_END"

// reread decides the commands in a value a line sets with no command of its
// own to carry it: x='$(git push)' holds a text that no command substitution
// runs, until the shell expands the value again, as it does for PS4 when it
// traces a command, BASH_ENV when a shell starts, or a subscript it evaluates.
// The value is read as the body of a here-document, which expands $(...) and
// backquotes and leaves quotes alone, and each command in it is a probe. A
// probe only refuses or holds a command a forbid or ask entry could be, so a
// value that is plain data costs nothing. Only the commands in the body are
// walked, not the cat that carries it, and they do not count as commands the
// line runs: a line of only assignments is still decided as itself. A value
// that holds $( or a backquote and cannot be read is an unknown command, held
// by the Unlisted default.
func (w *walker) reread(n syntax.Node, depth int) bool {
	a, ok := n.(*syntax.Assign)
	if !ok {
		return true
	}
	var values []*syntax.Word
	if a.Value != nil {
		values = append(values, a.Value)
	}
	if a.Array != nil {
		for _, e := range a.Array.Elems {
			if e.Value != nil {
				values = append(values, e.Value)
			}
		}
	}
	for _, v := range values {
		s := assignText(v)
		if !strings.Contains(s, "$(") && !strings.Contains(s, "`") {
			continue
		}
		if !w.spend(parseWork + len(s)) {
			return false
		}
		f, err := parse("cat <<" + rereadEnd + "\n" + s + "\n" + rereadEnd + "\n")
		if err != nil || strings.Contains(s, rereadEnd) || len(f.Stmts) != 1 || len(f.Stmts[0].Redirs) != 1 || f.Stmts[0].Redirs[0].Hdoc == nil {
			if w.unparsed != nil {
				w.unparsed()
			}
			if !w.emit(unknownCommand, false, false) {
				return false
			}
			continue
		}
		if depth >= maxNesting {
			return w.emit(unknownCommand, false, false)
		}
		count := w.count
		ok := w.file(f.Stmts[0].Redirs[0].Hdoc, depth+1, true)
		w.count = count
		if !ok {
			return false
		}
	}
	return true
}

// unknownValue stands for a part of an assigned value known only at run time.
// In the here-document reread builds it is a parameter, which a command reads
// as words it does not know, as PS4='$(git $C)' does.
const unknownValue = "${AGENTBUS_UNKNOWN}"

// assignText is the text a value is stored as, for reread. An assignment is
// not split into words or matched against files, so a [ or * stays what it is
// (readWord would read a[$(git push)] as a glob and drop the substitution),
// and a part known only at run time is unknownValue, not a name no command
// has.
func assignText(v *syntax.Word) string {
	var b strings.Builder
	for _, p := range v.Parts {
		switch x := p.(type) {
		case *syntax.Lit:
			b.WriteString(unescape(x.Value, ""))
		case *syntax.SglQuoted:
			if x.Dollar {
				b.WriteString(ansiC(x.Value))
			} else {
				b.WriteString(x.Value)
			}
		case *syntax.DblQuoted:
			for _, q := range x.Parts {
				if y, ok := q.(*syntax.Lit); ok {
					b.WriteString(unescape(y.Value, "$`\"\\\n"))
				} else {
					b.WriteString(unknownValue)
				}
			}
		default:
			b.WriteString(unknownValue)
		}
	}
	return b.String()
}

// readAssigns reads the VAR=value words before a command, as NAME=value.
func readAssigns(as []*syntax.Assign) []word {
	var out []word
	for _, a := range as {
		if a.Name == nil {
			continue
		}
		switch {
		case a.Value != nil:
			v := readWord(a.Value)
			out = append(out, word{text: a.Name.Value + "=" + v.text, kind: v.kind, slash: v.slash})
		case a.Array != nil:
			out = append(out, word{text: a.Name.Value + "=" + nonLiteral, kind: anyWords, slash: true})
		default:
			out = append(out, word{text: a.Name.Value + "="})
		}
	}
	return out
}

// maxScan bounds the words of one unknown program that are read as what it
// may run; past it, it may run any command.
const maxScan = 1024

// call decides one simple command and the commands it runs. st, when not nil,
// is its statement, whose here-documents a shell reads. env are the NAME=value
// words set for it. probe marks every command it emits a probe. covered, when
// not nil, is the words of an unknown program whose runs of words are being
// probed: a command that is one of them is not probed again. Returns false
// when fn asked to stop.
func (w *walker) call(st *syntax.Stmt, words, env []word, depth int, probe bool, covered []word) bool {
	// A simple command reads as: wrapper commands (sudo, env, nohup, …) each
	// running the next, then one final command with its arguments. The one
	// rule that governs the decision: a wrapper is soft — transparent to the
	// unlisted default, with the command it runs governing — ONLY when a real
	// command actually follows it; a wrapper with nothing but assignments
	// after it (env FOO=1, sudo on its own) runs as itself and takes the full
	// decision (soft false). So an unlisted command can never slip through as
	// a bare wrapper. forbid and ask still match any wrapper. A wrapper whose
	// options are not all read runs a command that is not known. maxPrefixes
	// bounds a pathological wrapper stack; past it the rest is not read.
	for i := 0; len(words) > 0; i++ {
		name, exact := words[0].base()
		sp, isWrapper := wrappers[name]
		if !exact || !isWrapper {
			break // words[0] is the final command
		}
		if i == maxPrefixes {
			return w.emit(unknownCommand, false, probe)
		}
		next, set, known := unwrap(name, sp, words[1:])
		if words[0].kind != exactWord && words[0].kind != oneWord {
			known = false // a glob may be more words: its next names are the inner words
		}
		if known && len(next) == 0 {
			// No command follows the wrapper: it runs as itself, decided in full.
			return w.emit(command{words: words}, false, probe)
		}
		if !w.emit(command{words: words}, true, probe) {
			return false
		}
		if !known {
			return w.emit(unknownCommand, false, probe)
		}
		env = append(env[:len(env):len(env)], set...)
		words = next
	}
	if len(words) == 0 {
		return true
	}
	// The final command: a plain command, or a shell or eval that runs a script.
	// Decide its scripts' commands first; the stage is soft (its own unlisted
	// default waived) only when a script contributed a command that governs —
	// never for a plain command.
	before := w.count
	scripts, known := innerScripts(st, words)
	if !known && !w.emit(unknownCommand, false, probe) {
		return false
	}
	for _, s := range scripts {
		if !w.line(s, depth+1, probe) {
			return false
		}
	}
	// find runs the command after each -exec, -execdir, -ok or -okdir, up to
	// the ; or + that ends it: decided as a command of its own, wrappers and
	// all.
	execs, known := findExecs(words)
	if !known && !w.emit(unknownCommand, false, probe) {
		return false
	}
	for _, x := range execs {
		if depth >= maxNesting { // find -exec find -exec …: past the bound, not read
			if !w.emit(unknownCommand, false, probe) {
				return false
			}
			continue
		}
		if !w.call(nil, x, nil, depth+1, probe, nil) {
			return false
		}
	}
	soft := w.count > before
	opaque, ok := w.scan(words, env, depth, covered)
	if !ok {
		return false
	}
	return w.emit(command{words: words, opaque: opaque}, soft, probe)
}

// scan probes what a program may run that the guard does not read exactly:
// the rule that makes every unknown program safe to meet. A program not known
// to run nothing of its arguments (inertPrograms) may run any of them: as a
// command, from any word on (stdbuf -oL git push, setsid, taskset -c 0,
// flock FILE, watch, a program never heard of), or as a shell line (su -c,
// script -c, flock -c, ssh HOST, fish -c). So each run of its words that
// starts with a name read exactly, each argument that parses as shell, and
// each value set for it in its environment, are decided as probes: a forbid
// or ask entry they could be refuses or holds the line, and nothing else
// about them counts. An argument written in the line but not read (unread)
// may be any of these, so it is probed as unknownCommand. A probe never
// allows. For git, the words from its subcommand on are probed, and its
// configuration is read (readGit). opaque says the program's own words are not
// what it runs (git -c core.pager=…).
// ok is false when fn asked to stop.
func (w *walker) scan(words, env []word, depth int, covered []word) (opaque, ok bool) {
	name, exact := words[0].base()
	if exact && (inertPrograms[name] || name == "find") {
		return false, true
	}
	from, data := 1, map[int]bool(nil)
	var values []word // values the program may run as a shell line
	if exact && name == "git" {
		g := readGit(words, env)
		opaque, from, data, values = g.opaque, g.from, g.data, g.values
		env = nil // read by readGit
	}
	for _, e := range env {
		_, v, _ := strings.Cut(e.text, "=")
		values = append(values, word{text: v, kind: e.kind, slash: e.slash})
	}
	for _, v := range values {
		if v.kind != exactWord && exact && name == "git" {
			if !w.emit(unknownCommand, false, true) {
				return opaque, false
			}
			continue
		}
		if !w.probeText(v.text, depth, true) {
			return opaque, false
		}
	}
	if isTail(words, covered) {
		return opaque, true // its runs of words are probed already
	}
	if len(words) > maxScan {
		return opaque, w.emit(unknownCommand, false, true)
	}
	for k := from; k < len(words); k++ {
		x := words[k]
		// An unread word may be many words, so the place readGit gave it
		// (a value of --grep, a message) says nothing about what it holds.
		if x.unread {
			if !w.emit(unknownCommand, false, true) {
				return opaque, false
			}
			continue
		}
		if data[k] {
			continue
		}
		if !w.probeText(x.text, depth, false) {
			return opaque, false
		}
		for _, v := range optionValues(x.text) {
			if !w.probeText(v, depth, false) {
				return opaque, false
			}
			// The value runs as a word of its own would: tar -Igzip as
			// tar -I gzip, a one-word value a command name.
			run := append([]word{{text: v, kind: x.kind, slash: x.slash}}, words[k+1:]...)
			if _, named := run[0].base(); named && !w.call(nil, run, nil, depth+1, true, run) {
				return opaque, false
			}
		}
		if _, named := x.base(); named && !w.call(nil, words[k:], nil, depth+1, true, words) {
			return opaque, false
		}
	}
	return opaque, true
}

// probeText decides the commands of s, an argument or a value a program may
// hand to a shell, as probes. When singleWord is false, a plain word with no
// shell syntax is skipped because the runs of words already cover it; setting
// values are not in those runs, so they probe a plain word as a command name.
// A part of s known only at run time is read as the letter _: "git push $R" is
// probed as git push _. In the reparsed line _ is an ordinary word, an unknown
// program, so the words after it are probed: "$GIT rm file" is refused under
// forbid rm. The exact-name rule of scan holds for its runs of words only.
// If the resulting text does not parse, this probe finds no command.
func (w *walker) probeText(s string, depth int, singleWord bool) bool {
	s = strings.ReplaceAll(s, nonLiteral, "_")
	s = strings.TrimPrefix(s, "!") // a git alias's shell line
	if !strings.ContainsAny(s, " \t\n;&|<>(){}`'\"\\") && !strings.Contains(s, "$IFS") {
		if singleWord && s != "" {
			return w.call(nil, []word{{text: s}}, nil, depth+1, true, nil)
		}
		return true
	}
	if !w.spend(parseWork + len(s)) {
		return false
	}
	f, err := parse(s)
	if err != nil {
		return true
	}
	if depth >= maxNesting {
		return w.emit(unknownCommand, false, true)
	}
	return w.file(f, depth+1, true)
}

// optionValues are the values of an option written in one word with it:
// --rsh=VALUE, -IVALUE, or -oNAME=VALUE. A program may run such a value as
// a shell line or a command (rsync --rsh=, tar -I, ssh -oProxyCommand=), so
// each is probed as an argument is, and as the words it would start.
func optionValues(s string) []string {
	if len(s) < 3 || s[0] != '-' {
		return nil
	}
	var out []string
	if s[1] != '-' {
		out = append(out, s[2:])
	}
	if _, v, ok := strings.Cut(s, "="); ok && v != "" {
		out = append(out, v)
	}
	return out
}

// isTail says whether words are the end of covered, the same words.
func isTail(words, covered []word) bool {
	n := len(words)
	return n > 0 && n <= len(covered) && &words[0] == &covered[len(covered)-n]
}

// dropAssignments drops the NAME=value words at the front of words, which
// env and sudo set for the command they run, and returns them as set. Either
// takes any word with an = for one, a NAME of any shape (env a-b=1). known is
// false when a word may be one and may not (an = known only at run time), or
// may be more words than one: then where the command starts is not known.
func dropAssignments(words []word) (rest, set []word, known bool) {
	for len(words) > 0 {
		w := words[0]
		name, _, ok := strings.Cut(w.text, "=")
		if w.kind == anyWords || (!ok && strings.Contains(w.text, nonLiteral)) {
			return nil, nil, false
		}
		if !ok {
			return words, set, true
		}
		if w.kind == globWord || strings.Contains(name, nonLiteral) {
			return nil, nil, false
		}
		set = append(set, w)
		words = words[1:]
	}
	return words, set, true
}

// maxSplits bounds env -S inside env -S.
const maxSplits = 8

// unwrap is the command a wrapper runs: its words after the wrapper's
// options, and after the assignments env and sudo take, with what the wrapper
// fills in at run time unknown, and the NAME=value words env and sudo set.
// known is false when an option or an assignment is not read exactly.
func unwrap(name string, sp wrapper, words []word) (inner, set []word, known bool) {
	type fill struct {
		s    string
		kind wordKind
	}
	var fills []fill
	ok := true
	seen := func(n, v string, has bool) {
		k, isFill := sp.fills[n]
		if !isFill {
			return
		}
		if !has {
			v = "{}"
		}
		if v == "" || strings.Contains(v, nonLiteral) {
			ok = false // a replace string not known: any word may hold it
		}
		fills = append(fills, fill{v, k})
	}
	rest := words
	for n := 0; ; n++ {
		var split []word
		var known bool
		rest, split, known = readOptions(sp, rest, seen)
		if !known || !ok {
			return nil, nil, false
		}
		if split == nil {
			break
		}
		// GNU env reads options again from the words -S made.
		if n == maxSplits {
			return nil, nil, false
		}
		rest = append(split, rest...)
	}
	for n := 0; n < sp.positional && len(rest) > 0; n++ {
		w := rest[0]
		if !valueWord(w) {
			return nil, nil, false
		}
		if sp.numericPositional {
			if w.kind != exactWord {
				return nil, nil, false // a number or the command: not known
			}
			if strings.Trim(w.text, "0123456789") != "" || w.text == "" {
				break // no priority: this word is the command
			}
		}
		rest = rest[1:]
	}
	if name == "timeout" && len(rest) > 0 {
		// timeout takes its duration before the command it runs. uutils
		// timeout, /usr/bin/timeout on Ubuntu, also reads options after the
		// duration.
		d := rest[0]
		if d.kind != oneWord && !(d.kind == exactWord && isDuration(d.text)) {
			return nil, nil, false
		}
		var split []word
		var known bool
		rest, split, known = readOptions(sp, rest[1:], nil)
		if !known || split != nil {
			return nil, nil, false
		}
	}
	if sp.assigns {
		var known bool
		if rest, set, known = dropAssignments(rest); !known {
			return nil, nil, false
		}
	}
	if len(rest) == 0 {
		return rest, set, true
	}
	// xargs appends what it reads unless a replace string takes it, and a
	// later option can undo that (-n after -I in GNU xargs): the words are
	// taken as appended either way, which only reads less as exact.
	if sp.appends {
		rest = append(rest[:len(rest):len(rest)], word{text: nonLiteral, kind: anyWords, slash: true})
	}
	if len(fills) == 0 {
		return rest, set, true
	}
	out := make([]word, len(rest))
	for i, w := range rest {
		for _, f := range fills {
			if !strings.Contains(w.text, f.s) {
				continue
			}
			if f.kind == anyWords {
				w = word{text: nonLiteral, kind: anyWords, slash: true}
			} else {
				w = word{text: strings.ReplaceAll(w.text, f.s, nonLiteral), kind: max(w.kind, oneWord), slash: true}
			}
		}
		out[i] = w
	}
	return out, set, true
}

// findExecs are the commands a find runs: the words after each -exec,
// -execdir, -ok or -okdir, up to the ; that ends them, or the + right after
// a {}. Empty for any other command. find puts a path where {} stands, inside
// a word too, so a word with {} is known only at run time: sh -c 'echo {}'
// runs a script no one has read. known is false when a word that is not read
// exactly could be one of those actions, or could end one: then which words
// are the commands is not known.
func findExecs(words []word) (execs [][]word, known bool) {
	if b, ok := words[0].base(); !ok || b != "find" {
		return nil, true
	}
	for i := 1; i < len(words); i++ {
		w := words[i]
		if w.kind != exactWord {
			if w.kind == anyWords || wildMatch(w.text, "-exec") || wildMatch(w.text, "-execdir") ||
				wildMatch(w.text, "-ok") || wildMatch(w.text, "-okdir") {
				return nil, false
			}
			continue
		}
		switch w.text {
		case "-exec", "-execdir", "-ok", "-okdir":
			j := i + 1
			for ; j < len(words); j++ {
				t := words[j]
				if t.kind != exactWord && (t.kind == anyWords || wildMatch(t.text, ";") || wildMatch(t.text, "+")) {
					return nil, false
				}
				if t.kind == exactWord && (t.text == ";" || (t.text == "+" && words[j-1].text == "{}")) {
					break
				}
			}
			batch := j < len(words) && words[j].text == "+"
			if j > i+1 {
				var exec []word
				for _, t := range words[i+1 : j] {
					if batch && t.text == "{}" {
						t = word{text: nonLiteral, kind: anyWords, slash: true} // many paths at once
					} else if strings.Contains(t.text, "{}") {
						t = word{text: strings.ReplaceAll(t.text, "{}", nonLiteral), kind: max(t.kind, oneWord), slash: true}
					}
					exec = append(exec, t)
				}
				execs = append(execs, exec)
			}
			i = j
		}
	}
	return execs, true
}

// maxPrefixes bounds how many wrappers (sudo, env, VAR=) are read from the
// front of one command; past it the command is not known.
const maxPrefixes = 256

// innerScripts are the scripts a shell or eval command runs: sh -c's script,
// a shell's here-document or here-string, or eval's arguments. Empty for a
// plain command, or a shell with no script to read. known is false when a
// script, or a word that says where it is, is known only at run time.
func innerScripts(st *syntax.Stmt, words []word) (scripts []string, known bool) {
	name, _ := words[0].base()
	switch {
	case isShell(name):
		// A shell's here-document is read as commands even when a script
		// file is named, where it is the file's data: the guard reads more
		// than runs, never less (bash - <<< and bash -s read it as commands).
		script, found, known := shellScript(words)
		if !known {
			return nil, false
		}
		if found {
			return []string{script}, true
		}
		if st == nil {
			return nil, true
		}
		for _, rd := range st.Redirs {
			var w *syntax.Word
			switch {
			case (rd.Op == syntax.Hdoc || rd.Op == syntax.DashHdoc) && rd.Hdoc != nil:
				w = rd.Hdoc
			case rd.Op == syntax.WordHdoc && rd.Word != nil:
				w = rd.Word
			default:
				continue
			}
			s, ok := literalText(w)
			if !ok {
				return nil, false
			}
			scripts = append(scripts, s)
		}
	case name == "eval":
		var parts []string
		for _, w := range words[1:] {
			if w.kind != exactWord {
				return nil, false
			}
			parts = append(parts, w.text)
		}
		if s := strings.Join(parts, " "); strings.TrimSpace(s) != "" {
			scripts = append(scripts, s)
		}
	}
	return scripts, true
}

// unescape removes the shell's backslashes from a literal: before any
// character when only is empty (outside quotes), else before those in only
// (inside double quotes). A backslash-newline joins lines.
func unescape(s, only string) string {
	if !strings.Contains(s, "\\") {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+1 < len(s) && (only == "" || strings.IndexByte(only, s[i+1]) >= 0) {
			i++
			if s[i] != '\n' {
				b.WriteByte(s[i])
			}
			continue
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

// isDuration says whether w reads as a timeout duration: a number, with an
// optional fraction and exponent, and an optional s, m, h or d.
func isDuration(w string) bool {
	return durationRe.MatchString(w)
}

var durationRe = regexp.MustCompile(`^\+?([0-9]+\.?[0-9]*|\.[0-9]+)([eE][-+]?[0-9]+)?[smhd]?$`)

func isShell(name string) bool {
	switch name {
	case "sh", "bash", "zsh", "dash", "ksh", "mksh", "ash", "yash", "posh", "fish":
		return true
	}
	return false
}

func isAssignment(w string) bool {
	name, _, ok := strings.Cut(w, "=")
	if !ok || name == "" {
		return false
	}
	for i, r := range name {
		if !(r == '_' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || i > 0 && r >= '0' && r <= '9') {
			return false
		}
	}
	return true
}

// shellOptionsWithValue are a shell's options that take the next word.
var shellOptionsWithValue = map[string]bool{"-o": true, "+o": true, "-O": true, "+O": true,
	"--rcfile": true, "--init-file": true}

// shellScript is the script of sh -c, bash -lc, bash --norc -e -c and the
// like: the first word after the options, when one of them holds c. A first
// word without -c is a script file, and the words after it its arguments.
// known is false when a word it reads (an option, the script) is known only at
// run time.
func shellScript(words []word) (script string, found, known bool) {
	seenC := false
	for i := 1; i < len(words); i++ {
		w := words[i]
		if w.kind != exactWord {
			if !seenC && notOption(w) {
				return "", false, true // a script file
			}
			return "", false, false
		}
		f := w.text
		switch {
		case f == "--" || f == "-":
			if seenC && i+1 < len(words) {
				if words[i+1].kind != exactWord {
					return "", false, false
				}
				return words[i+1].text, true, true
			}
			return "", false, true
		case shellOptionsWithValue[f]:
			if i+1 < len(words) && !valueWord(words[i+1]) {
				return "", false, false
			}
			i++
		case strings.HasPrefix(f, "--"):
		case len(f) > 1 && (f[0] == '-' || f[0] == '+'):
			// Each o or O in a cluster takes the next word (bash -euo
			// pipefail), wherever it sits.
			if f[0] == '-' && strings.Contains(f, "c") {
				seenC = true
			}
			for n := strings.Count(f, "o") + strings.Count(f, "O"); n > 0; n-- {
				if i+1 < len(words) && !valueWord(words[i+1]) {
					return "", false, false
				}
				i++
			}
		default:
			return f, seenC, true
		}
	}
	return "", false, true
}

// execCommands reads each cmd of a codex exec script, the JavaScript its exec
// tool runs, such as
//
//	const r = await tools.exec_command({cmd:"git push origin main",workdir:"…"});
//
// (codex-cli 0.164.0, 2026-11-08). It finds every cmd key followed by a
// string literal. A cmd key anywhere counts, not only inside an
// exec_command call: {cmd: "git push"} kept in a variable is refused even if
// the script never runs it. That errs on the side of refusing, since an
// object built first and passed later, exec_command(o), runs it.
//
// A cmd whose value is not one string literal is known only at run time: a
// variable, an expression such as "git " + "push", or the shorthand {cmd}.
// codex-cli 0.171.0 wrote
//
//	for (const cmd of ["uname -a","date","whoami"]) {
//	  const result = await tools.exec_command({cmd});
//
// (2026-11-23, a live turn). Each such cmd is returned as runTimeCommand, so
// it is decided as a shell line's unquoted $cmd is: never allowed, refused
// when a forbid entry exists, and with no rule to suggest. Before, it gave no
// command at all, and the call ran under no command rule.
func execCommands(script string) []string {
	var out []string
	key := false // the last token was a cmd key
	// prev is the last character that was not space or a comment, and
	// prevWord the last word, to tell a regular expression from a division.
	var prev byte
	prevWord := ""
	// open holds the brackets open at i, innermost last: a shorthand cmd is
	// one only inside braces, never in a call's arguments or an array.
	var open []byte
	for i := 0; i < len(script); {
		c := script[i]
		if key && !isJSSpace(c) && !strings.HasPrefix(script[i:], "//") && !strings.HasPrefix(script[i:], "/*") &&
			c != '"' && c != '\'' && c != '`' {
			// The value of a cmd key is not a string literal.
			out = append(out, runTimeCommand)
			key = false
		}
		switch {
		case strings.HasPrefix(script[i:], "//"):
			i = lineEnd(script, i)
		case strings.HasPrefix(script[i:], "/*"):
			if e := strings.Index(script[i+2:], "*/"); e >= 0 {
				i += e + 4
			} else {
				i = len(script)
			}
		case isJSSpace(c):
			i++
		case c == '/' && regexAllowed(prev, prevWord):
			// A regular expression literal, such as /https?:\/\//: its
			// slashes are not a comment, and its text is not code.
			i = regexEnd(script, i)
			prev, prevWord, key = 'r', "", false
		case c == '"' || c == '\'' || c == '`':
			v, end, _ := jsString(script, i)
			i = end
			prev, prevWord = c, ""
			if key {
				out = append(out, v)
				key = false
				// More after the literal, such as + "push": the rest is
				// built at run time.
				if !nextIs(script, i, ',') && !nextIs(script, i, '}') {
					out = append(out, runTimeCommand)
				}
				continue
			}
			// A quoted key: "cmd":
			key = v == "cmd" && nextIs(script, i, ':')
			if key {
				i = skipJS(script, i) + 1
				prev = ':'
			}
		case isIdent(c):
			k := i
			for k < len(script) && isIdent(script[k]) {
				k++
			}
			// The shorthand {cmd} or {…, cmd}: the value of a variable.
			if script[i:k] == "cmd" && len(open) > 0 && open[len(open)-1] == '{' &&
				(prev == '{' || prev == ',') && (nextIs(script, k, ',') || nextIs(script, k, '}')) {
				out = append(out, runTimeCommand)
			}
			prev, prevWord = c, script[i:k]
			key = script[i:k] == "cmd" && nextIs(script, k, ':')
			i = k
			if key {
				i = skipJS(script, i) + 1
				prev = ':'
			}
		default:
			switch c {
			case '{', '[', '(':
				open = append(open, c)
			case '}', ']', ')':
				if len(open) > 0 {
					open = open[:len(open)-1]
				}
			}
			prev, prevWord, key = c, "", false
			i++
		}
	}
	return out
}

// runTimeCommand stands for an exec script's cmd known only at run time. It is
// a whole command line, so as a shell line it is an unquoted $cmd: any words,
// any command. No rule allows it, and every forbid entry could be it, "git
// push" as well as "rm".
const runTimeCommand = `$cmd`

func isJSSpace(c byte) bool {
	return c == ' ' || c == '\t' || c == '\n' || c == '\r'
}

// regexAllowed says whether a / after prev (and the word prevWord) starts a
// regular expression rather than a division.
func regexAllowed(prev byte, prevWord string) bool {
	switch prevWord {
	case "return", "typeof", "case", "do", "else", "in", "of", "new", "delete", "void", "throw", "instanceof", "yield", "await":
		return true
	case "":
	default:
		return false
	}
	return prev == 0 || strings.IndexByte("(,=:[!&|?{};+-*%<>~^", prev) >= 0
}

// regexEnd is the index after the regular expression literal at s[i],
// its flags included.
func regexEnd(s string, i int) int {
	class := false
	for i++; i < len(s); i++ {
		switch c := s[i]; {
		case c == '\\':
			i++
		case c == '[':
			class = true
		case c == ']':
			class = false
		case c == '\n':
			return i
		case c == '/' && !class:
			i++
			for i < len(s) && isIdent(s[i]) {
				i++
			}
			return i
		}
	}
	return i
}

func lineEnd(s string, i int) int {
	if e := strings.IndexByte(s[i:], '\n'); e >= 0 {
		return i + e
	}
	return len(s)
}

// skipJS skips white space and comments from i.
func skipJS(s string, i int) int {
	for i < len(s) {
		switch {
		case s[i] == ' ' || s[i] == '\t' || s[i] == '\n' || s[i] == '\r':
			i++
		case strings.HasPrefix(s[i:], "//"):
			i = lineEnd(s, i)
		case strings.HasPrefix(s[i:], "/*"):
			if e := strings.Index(s[i+2:], "*/"); e >= 0 {
				i += e + 4
			} else {
				i = len(s)
			}
		default:
			return i
		}
	}
	return i
}

func nextIs(s string, i int, c byte) bool {
	i = skipJS(s, i)
	return i < len(s) && s[i] == c
}

func isIdent(c byte) bool {
	return c == '_' || c == '$' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9'
}

// jsString reads the JavaScript string literal at s[i], quoted with ', " or
// a backquote, and returns its value and the index after it. A template's
// ${…} parts are kept as written.
func jsString(s string, i int) (string, int, bool) {
	if i >= len(s) || strings.IndexByte("'\"`", s[i]) < 0 {
		return "", i, false
	}
	q := s[i]
	var b strings.Builder
	for k := i + 1; k < len(s); k++ {
		c := s[k]
		switch {
		case c == q:
			return b.String(), k + 1, true
		case c == '\\' && k+1 < len(s):
			k++
			switch s[k] {
			case 'n':
				b.WriteByte('\n')
			case 't':
				b.WriteByte('\t')
			case 'r':
				b.WriteByte('\r')
			case 'x':
				if k+2 < len(s) {
					if r, ok := hexN(s[k+1 : k+3]); ok {
						b.WriteRune(r)
						k += 2
						continue
					}
				}
				b.WriteByte('x')
			case 'u':
				if k+4 < len(s) {
					if r, ok := hexN(s[k+1 : k+5]); ok {
						b.WriteRune(r)
						k += 4
						continue
					}
				}
				b.WriteByte('u')
			case '\n':
			default:
				b.WriteByte(s[k])
			}
		default:
			b.WriteByte(c)
		}
	}
	return "", len(s), false
}

func hexN(s string) (rune, bool) {
	var r rune
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c >= '0' && c <= '9':
			r = r*16 + rune(c-'0')
		case c >= 'a' && c <= 'f':
			r = r*16 + rune(c-'a'+10)
		case c >= 'A' && c <= 'F':
			r = r*16 + rune(c-'A'+10)
		default:
			return 0, false
		}
	}
	return r, true
}

// suggestRule is the allow entry an "always" on c adds, when c is held only
// because no entry names it: its program and, when its next word reads like a
// subcommand (git fetch, npm run), that word too. It is never wider than what
// the guard reads of c (#467, 2026-12-14): git's global options are skipped
// as the matcher skips them (readGitOptions), so git -C repo status suggests
// git status; and where the subcommand cannot be read, nothing is suggested,
// never the program alone. So an option or a word known only at run time
// before any subcommand (npm --prefix web test, kubectl -n prod delete, git
// -c x=y status) suggests nothing, and its card has no rule: "allow once"
// still runs it. An interpreter keeps the script it runs (runsCode): python
// scripts/check.py suggests python scripts/check.py, since python alone would
// also allow python -c. The entry passes the permissions shape (ruleShape),
// and it matches c exactly, so the next such call runs.
func suggestRule(c command) string {
	if c.opaque || len(c.words) == 0 {
		return ""
	}
	prog, ok := c.words[0].base()
	if !ok {
		return ""
	}
	rest := c.words[1:]
	git := prog == "git"
	if git {
		var known bool
		rest, known = readGitOptions(rest, nil)
		if !known || (len(rest) == 0 && len(c.words) > 1) {
			return "" // an option git's table lacks, or options and no subcommand
		}
	}
	words := []string{prog}
	if len(rest) > 0 {
		next := rest[0]
		switch {
		case next.kind == exactWord && isSubcommand(next.text):
			words = append(words, next.text)
		case git, next.kind != exactWord, strings.HasPrefix(next.text, "-"):
			// git's subcommand not read exactly, or an option or a run-time
			// word where a subcommand could be: what it does is not known.
			return ""
		case runsCode(prog):
			// An interpreter's next word is the code it runs: python
			// scripts/check.py runs that script, and python alone would also
			// allow python -c with any code. The entry keeps the script, or
			// there is none (ruleShape).
			words = append(words, next.text)
		}
	}
	r := suggestWords(words)
	if r == "" || !exactMatch(strings.Fields(r), c) {
		return ""
	}
	return r
}

// runsCode says whether prog is an interpreter whose first argument is the
// code it runs, and that also runs code given in an option (python -c, node
// -e, ruby -e, perl -e, php -r): an entry naming it alone would allow any
// code. A versioned name counts as its family (python3.12).
func runsCode(prog string) bool {
	switch strings.TrimRight(prog, "0123456789.") {
	case "python", "pypy", "node", "nodejs", "bun", "ruby", "perl", "php", "lua", "luajit", "Rscript", "tsx", "ts-node":
		return true
	}
	return false
}

// suggestWords is words as an allow entry: the program's base name and the
// subcommand when given, or "" when that is no entry's shape (it never falls
// back to the program alone, which would allow more than was seen). The entry
// passes the permissions shape (settings.checkCommand): no comma,
// parenthesis, star, double space or control character, and no leading -.
func suggestWords(words []string) string {
	if len(words) == 0 || words[0] == "" {
		return ""
	}
	prog := path.Base(words[0])
	if prog == "." || prog == ".." || prog == "/" {
		return ""
	}
	rule := prog
	if len(words) > 1 {
		rule = prog + " " + words[1]
	}
	if ruleShape(rule) {
		return rule
	}
	return ""
}

// isSubcommand says whether w reads as a subcommand (git fetch) rather than a
// flag, a path, an assignment or a value known only at run time (nonLiteral).
func isSubcommand(w string) bool {
	if w == "" || strings.ContainsAny(w, "/=") || strings.HasPrefix(w, "-") {
		return false
	}
	for _, r := range w {
		if !(r == '_' || r == '-' || r == '.' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9') {
			return false
		}
	}
	return true
}

// ruleShape says whether s can be a permissions command entry.
func ruleShape(s string) bool {
	// The same shape settings.checkCommand accepts: not empty, no leading or
	// trailing space, no double space, no leading -.
	if s == "" || s != strings.TrimSpace(s) || strings.Contains(s, "  ") || strings.HasPrefix(s, "-") {
		return false
	}
	return !strings.ContainsAny(s, ",()*?[]{}") && !strings.ContainsFunc(s, func(r rune) bool { return r < 0x20 || r == 0x7f })
}
