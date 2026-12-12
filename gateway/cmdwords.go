package gateway

// How the guard reads a command's words, and how a rule is matched against
// them. The guard decides only what it reads exactly. A word is read as the
// shell would read it before running the command: brace expansion is done
// (mvdan.cc/sh's own), quotes and escapes are removed. What stays unknown
// until the shell runs it (a variable, a command's output, a glob, a tilde's
// home folder) is kept as a pattern, and how many words it may become.
//
// A rule matches a command exactly only when every word it compares was read
// exactly: only an exact match can allow. A forbid or ask entry is matched
// against what the command could be: a pattern that could be the entry's
// words refuses or holds the command. So an unknown word in a place a rule
// compares can cost a hold, or a refusal under a forbid entry it could be,
// and never lets a command through.

import (
	"path"
	"strings"

	"mvdan.cc/sh/v3/expand"
	"mvdan.cc/sh/v3/syntax"
)

// nonLiteral stands for text only known at run time, inside a word's text.
// As a pattern it matches any text, an empty one included. A shell word can
// hold no NUL byte, so it never stands for itself.
const nonLiteral = "\x00"

// wordKind says how exactly a word was read. A higher kind is less exact.
type wordKind uint8

const (
	exactWord wordKind = iota // read exactly: text is the word
	oneWord                   // one word, parts of it unknown: "$HOME/bin", ~/bin
	globWord                  // one word or more, each one text matches: *.go
	anyWords                  // any number of words, none included: an unquoted $X or $(…)
)

// word is one word of a simple command as the guard reads it.
type word struct {
	text string // the word, with nonLiteral where a part is unknown
	kind wordKind
	// slash says an unknown part may hold a slash: a variable's value, a
	// home folder. A glob's never does.
	slash bool
}

// command is one simple command as the guard reads it.
type command struct {
	words []word
	// probe says the command is one an unknown program may run, not one the
	// line surely runs: only a forbid or ask entry it could be counts.
	probe bool
	// opaque says what the program does is not its words: git with a
	// configuration that runs programs (git -c core.pager=…). Only its name
	// is compared; no rule but "*" matches it exactly.
	opaque bool
}

// unknownCommand is a command the guard could not read: a wrapper's option it
// does not know, a script built at run time, a line the parser cannot read. It
// could be any command, so it is never allowed, and every forbid entry could
// match it.
var unknownCommand = command{words: []word{{text: nonLiteral, kind: anyWords, slash: true}}, opaque: true}

func exactWords(ws ...string) []word {
	out := make([]word, len(ws))
	for i, w := range ws {
		out[i] = word{text: w}
	}
	return out
}

// texts is the command's words as text, nonLiteral where a part is unknown.
func (c command) texts() []string {
	out := make([]string, len(c.words))
	for i, w := range c.words {
		out[i] = w.text
	}
	return out
}

// base is the word's base name, which rules compare, as a pattern, and
// whether it was read exactly. Text before the last literal slash cannot
// change the base name, so "$VENV/bin/python" is python, exactly.
func (w word) base() (string, bool) {
	if w.kind == anyWords {
		return nonLiteral, false
	}
	b := path.Base(w.text)
	if !strings.Contains(b, nonLiteral) {
		return b, true
	}
	if !w.slash {
		return b, false
	}
	// An unknown part may hold a slash itself: the base name is then any text
	// that ends as the word does after its last unknown part.
	return nonLiteral + b[strings.LastIndex(b, nonLiteral)+1:], false
}

// nameExact says whether the command's name was read exactly.
func (c command) nameExact() bool {
	if len(c.words) == 0 {
		return false
	}
	_, ok := c.words[0].base()
	return ok
}

// readWords reads a simple command's arguments. A word with a brace
// expansion becomes the words it expands to, in its place, as the shell does:
// {rm,-rf} x is rm -rf x. An expansion too large to make is any words.
func readWords(args []*syntax.Word) []word {
	out := make([]word, 0, len(args))
	for _, w := range args {
		c := *w // SplitBraces replaces the parts of the word it is given
		if !syntax.SplitBraces(&c) {
			out = append(out, readWord(w))
			continue
		}
		for bw, err := range expand.BracesSeq(nil, &c) {
			if err != nil {
				out = append(out, word{text: nonLiteral, kind: anyWords, slash: true})
				break
			}
			out = append(out, readWord(bw))
		}
	}
	return out
}

// readWord reads one word after brace expansion: quotes and escapes removed,
// $'…' decoded, and every part known only at run time a nonLiteral.
func readWord(w *syntax.Word) word {
	var b strings.Builder
	kind, slash := exactWord, false
	raise := func(k wordKind) {
		if k > kind {
			kind = k
		}
		if k != globWord {
			slash = true
		}
	}
	open := -1 // where in b a [ outside quotes was left open
	for i, p := range w.Parts {
		if open >= 0 {
			// A [ outside quotes, not closed in its own part, may be
			// closed by a ] in a later one (r["m"] is the glob r[m]): from
			// the [ on, the word is not read, and the parts after it count
			// only for how many words it may be and whether they may hold
			// a slash.
			text := b.String()
			b.Reset()
			b.WriteString(text[:open])
			b.WriteString(nonLiteral)
			raise(globWord)
			rest := readWord(&syntax.Word{Parts: w.Parts[i:]})
			if rest.kind > kind {
				raise(rest.kind)
			}
			if rest.slash || strings.Contains(rest.text, "/") || strings.Contains(text[open:], "/") {
				slash = true
			}
			break
		}
		switch x := p.(type) {
		case *syntax.Lit:
			s := x.Value
			if i == 0 && strings.HasPrefix(s, "~") {
				// A tilde prefix, up to the first slash: a home folder.
				b.WriteString(nonLiteral)
				raise(oneWord)
				if j := strings.IndexByte(s, '/'); j >= 0 {
					s = s[j:]
				} else {
					s = ""
				}
			}
			glob, at := readGlob(&b, s)
			if glob {
				raise(globWord)
			}
			if at >= 0 && open < 0 {
				open = at
			}
		case *syntax.SglQuoted:
			if x.Dollar {
				b.WriteString(ansiC(x.Value))
			} else {
				b.WriteString(x.Value)
			}
		case *syntax.DblQuoted:
			for _, q := range x.Parts {
				switch y := q.(type) {
				case *syntax.Lit:
					b.WriteString(unescape(y.Value, "$`\"\\\n"))
				case *syntax.ParamExp:
					b.WriteString(nonLiteral)
					if oneValue(y) {
						raise(oneWord)
					} else {
						raise(anyWords) // "$@", "${a[@]}": any number of words
					}
				default:
					b.WriteString(nonLiteral)
					raise(oneWord)
				}
			}
		case *syntax.ProcSubst:
			b.WriteString(nonLiteral) // a path such as /dev/fd/63
			raise(oneWord)
		default:
			// $X, ${…}, $(…), `…`, $((…)), an extended glob, outside quotes:
			// split at white space and globbed, so any number of words.
			b.WriteString(nonLiteral)
			raise(anyWords)
		}
	}
	return word{text: b.String(), kind: kind, slash: slash}
}

// oneValue says a parameter expansion in double quotes is one word: a plain
// name, its length or a slice of it, never $@, an array or a list of names.
func oneValue(p *syntax.ParamExp) bool {
	return p.Param != nil && p.Param.Value != "@" && p.Index == nil && p.Names == 0 &&
		p.Exp == nil && p.Repl == nil && p.Slice == nil && p.NestedParam == nil
}

// readGlob writes s, a literal outside quotes, to b with its escapes removed
// and each glob (*, ?, a [...] class) a nonLiteral. It says whether s held a
// glob, and where in b the first [ that s does not close was written (-1
// when none was).
func readGlob(b *strings.Builder, s string) (glob bool, open int) {
	open = -1
	for j := 0; j < len(s); j++ {
		switch c := s[j]; c {
		case '\\':
			if j+1 < len(s) {
				j++
				if s[j] != '\n' {
					b.WriteByte(s[j])
				}
			} else {
				b.WriteByte(c)
			}
		case '*', '?':
			b.WriteString(nonLiteral)
			glob = true
		case '[':
			if k := classEnd(s, j); k > j {
				b.WriteString(nonLiteral)
				glob = true
				j = k
			} else {
				if open < 0 {
					open = b.Len()
				}
				b.WriteByte(c)
			}
		default:
			b.WriteByte(c)
		}
	}
	return glob, open
}

// classEnd is the index of a ] that may end the glob class opened at s[i],
// or -1 when none can (then the [ is literal). It is the last ] before the
// next slash, since a glob never spans one: a class may hold a ] (first,
// after any ! or ^) and POSIX classes ([[:alpha:]]), and taking more of the
// part as unknown only widens what it could match.
func classEnd(s string, i int) int {
	part := s
	if j := strings.IndexByte(s[i:], '/'); j >= 0 {
		part = s[:i+j]
	}
	if e := strings.LastIndexByte(part, ']'); e > i+1 {
		return e
	}
	return -1
}

// ansiC decodes a $'…' string as bash does: its backslash escapes, and the
// text cut at the first NUL.
func ansiC(s string) string {
	var b strings.Builder
	// digits reads up to max octal, or hex, digits from s[i]: their value
	// and how many there were.
	digits := func(i, max int, hex bool) (n, k int) {
		base := 8
		if hex {
			base = 16
		}
		for ; k < max && i+k < len(s); k++ {
			d := digitValue(s[i+k])
			if d < 0 || d >= base {
				break
			}
			n = n*base + d
		}
		return n, k
	}
	for i := 0; i < len(s); i++ {
		if s[i] != '\\' || i+1 >= len(s) {
			b.WriteByte(s[i])
			continue
		}
		i++
		switch c := s[i]; c {
		case 'a':
			b.WriteByte('\a')
		case 'b':
			b.WriteByte('\b')
		case 'e', 'E':
			b.WriteByte(0x1b)
		case 'f':
			b.WriteByte('\f')
		case 'n':
			b.WriteByte('\n')
		case 'r':
			b.WriteByte('\r')
		case 't':
			b.WriteByte('\t')
		case 'v':
			b.WriteByte('\v')
		case '\\', '\'', '"', '?':
			b.WriteByte(c)
		case '0', '1', '2', '3', '4', '5', '6', '7':
			n, k := digits(i, 3, false)
			b.WriteByte(byte(n))
			i += k - 1
		case 'x', 'u', 'U':
			max := map[byte]int{'x': 2, 'u': 4, 'U': 8}[c]
			n, k := digits(i+1, max, true)
			if k == 0 {
				b.WriteByte('\\')
				b.WriteByte(c)
				continue
			}
			if c == 'x' {
				b.WriteByte(byte(n))
			} else {
				b.WriteRune(rune(n))
			}
			i += k
		case 'c':
			if i+1 < len(s) {
				i++
				b.WriteByte(s[i] & 0x1f)
			} else {
				b.WriteString(`\c`)
			}
		default:
			b.WriteByte('\\')
			b.WriteByte(c)
		}
	}
	v, _, _ := strings.Cut(b.String(), "\x00")
	return v
}

func digitValue(c byte) int {
	switch {
	case c >= '0' && c <= '9':
		return int(c - '0')
	case c >= 'a' && c <= 'f':
		return int(c-'a') + 10
	case c >= 'A' && c <= 'F':
		return int(c-'A') + 10
	}
	return -1
}

// literalText is a word's text when every part of it is literal (a quoted
// here-document's body), and false when a part is known only at run time.
func literalText(w *syntax.Word) (string, bool) {
	var b strings.Builder
	for _, p := range w.Parts {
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
				l, ok := q.(*syntax.Lit)
				if !ok {
					return "", false
				}
				b.WriteString(unescape(l.Value, "$`\"\\\n"))
			}
		default:
			return "", false
		}
	}
	return b.String(), true
}

// wildMatch says whether s could be the text of pattern, whose nonLiteral
// parts match any text.
func wildMatch(pattern, s string) bool {
	parts := strings.Split(pattern, nonLiteral)
	if len(parts) == 1 {
		return pattern == s
	}
	if !strings.HasPrefix(s, parts[0]) {
		return false
	}
	s = s[len(parts[0]):]
	last := parts[len(parts)-1]
	for _, p := range parts[1 : len(parts)-1] {
		i := strings.Index(s, p)
		if i < 0 {
			return false
		}
		s = s[i+len(p):]
	}
	return strings.HasSuffix(s, last)
}

// commandRule says whether rule is a command entry at all: tool: and api:
// entries name tools and routes, never a shell command.
func commandRule(rule []string) bool {
	return len(rule) > 0 && !strings.HasPrefix(rule[0], "tool:") && !strings.HasPrefix(rule[0], "api:")
}

// ruleRest is the rule's words after its program, git's global options
// skipped, so "git -C repo push" as a rule means any git push.
func ruleRest(rule []string) []string {
	rest := rule[1:]
	if path.Base(rule[0]) != "git" {
		return rest
	}
	for len(rest) > 0 && strings.HasPrefix(rest[0], "-") {
		o := rest[0]
		rest = rest[1:]
		if !strings.Contains(o, "=") && gitOptions[o] == needsArg && len(rest) > 0 {
			rest = rest[1:]
		}
	}
	return rest
}

// exactMatch says whether the command's words start with the rule's words, every
// compared word read exactly. Only an exact match allows. The first word of
// each matches by its base name, so /usr/bin/git is git. For git, the global
// options before the subcommand are read (gitOptions): "git -C repo push"
// matches "git push"; an option git's table does not hold leaves the
// subcommand unknown, so no rule with a subcommand matches exactly.
func exactMatch(rule []string, c command) bool {
	if len(rule) == 0 || len(c.words) == 0 {
		return false
	}
	if len(rule) == 1 && rule[0] == "*" {
		return c.nameExact() // "*" compares the name: it must be known
	}
	if !commandRule(rule) || c.opaque {
		return false
	}
	b, ok := c.words[0].base()
	if !ok || b != path.Base(rule[0]) {
		return false
	}
	want := ruleRest(rule)
	if len(want) == 0 {
		return true
	}
	if c.words[0].kind != exactWord && c.words[0].kind != oneWord {
		return false // a glob may be more words than one
	}
	rest := c.words[1:]
	if path.Base(rule[0]) == "git" {
		var known bool
		if rest, known = readGitOptions(rest, nil); !known {
			return false
		}
	}
	if len(rest) < len(want) {
		return false
	}
	for i, r := range want {
		if rest[i].kind != exactWord || rest[i].text != r {
			return false
		}
	}
	return true
}

// couldMatch says whether the command could be one the rule names, once the
// shell has filled in what is known only at run time. For a command read
// exactly it is exactMatch.
func couldMatch(rule []string, c command) bool {
	if len(rule) == 0 || len(c.words) == 0 {
		return false
	}
	if len(rule) == 1 && rule[0] == "*" {
		return true
	}
	if !commandRule(rule) {
		return false
	}
	w0 := c.words[0]
	if w0.kind == anyWords {
		return true
	}
	if b, _ := w0.base(); !wildMatch(b, path.Base(rule[0])) {
		return false
	}
	want := ruleRest(rule)
	if len(want) == 0 || c.opaque {
		return true
	}
	if w0.kind == globWord {
		return true // the glob's next names may be any of the rule's words
	}
	rest := c.words[1:]
	prog := path.Base(rule[0])
	if prog == "git" {
		var known bool
		if rest, known = readGitOptions(rest, nil); !known {
			return true // the subcommand is unknown: it could be the rule's
		}
	}
	return optsCould(prog, want, rest)
}

// optionSetPrograms are programs whose Forbid and Ask entries with options
// match by option set (#351): each of the entry's options may appear anywhere
// before --, in any order, with short options split (-rf as -r -f). Allow
// stays exactMatch. Other programs keep a strict word sequence.
var optionSetPrograms = map[string]bool{"rm": true, "git": true}

// optsCould says whether rest could be what want names. When want holds no
// options, or the program is not one optionSetPrograms lists, it is seqCould.
// Otherwise the entry's non-option words still come in order, and each of its
// options must be among the command's options (aliases included).
func optsCould(prog string, want []string, ws []word) bool {
	return optsCouldMode(prog, want, ws, true)
}

// optsCouldExact is optsCould when every option must already be known: used
// by allowMatch for approval recording. Unknown words never match.
func optsCouldExact(prog string, want []string, ws []word) bool {
	return optsCouldMode(prog, want, ws, false)
}

func optsCouldMode(prog string, want []string, ws []word, allowUnknown bool) bool {
	if !optionSetPrograms[prog] {
		return seqCould(want, ws)
	}
	wantOps, wantOpts := splitRuleOpts(want)
	if len(wantOpts) == 0 {
		return seqCould(want, ws)
	}
	haveOps, haveOpts, maybeMore := splitCmdOpts(prog, ws)
	have := map[string]bool{}
	for _, o := range haveOpts {
		have[optionKey(prog, wantOps, o)] = true
	}
	missing := false
	for _, o := range wantOpts {
		if !have[optionKey(prog, wantOps, o)] {
			missing = true
			break
		}
	}
	if !missing && seqCould(wantOps, haveOps) {
		return true
	}
	// A word known only at run time could still be one of the entry's
	// options; fall back to the sequence check so rm $FLAGS is refused
	// under Forbid rm -rf. Allow never takes this path.
	if allowUnknown && maybeMore {
		return seqCould(want, ws)
	}
	return false
}

// splitRuleOpts separates an entry's words into non-option words in order and
// its options as a flat list (short clusters split). A -- ends options: words
// after it are non-options, even when they start with -.
func splitRuleOpts(want []string) (ops []string, opts []string) {
	optsDone := false
	for _, w := range want {
		if optsDone {
			ops = append(ops, w)
			continue
		}
		if w == "--" {
			optsDone = true
			continue
		}
		if strings.HasPrefix(w, "-") && w != "-" {
			opts = append(opts, splitShortOpts(w)...)
			continue
		}
		ops = append(ops, w)
	}
	return ops, opts
}

// splitCmdOpts reads a command's words the same way as splitRuleOpts. For git
// push, a refspec that starts with + counts as --force (git's force push).
// maybeMore is true when a word that is not exact could still be an option
// (an unquoted $X, or a word that starts with -).
func splitCmdOpts(prog string, ws []word) (ops []word, opts []string, maybeMore bool) {
	optsDone := false
	var sub string
	for _, w := range ws {
		if optsDone {
			ops = append(ops, w)
			continue
		}
		if w.kind != exactWord {
			ops = append(ops, w)
			// anyWords, a word that starts with -, or a wholly unknown
			// oneWord (~, "$FLAGS") may still be an option; seqCould
			// decides those, as it did before option-set matching.
			switch {
			case w.kind == anyWords, w.kind == globWord:
				maybeMore = true
			case w.text != "" && (w.text[0] == '-' || strings.Contains(w.text, nonLiteral)):
				maybeMore = true
			}
			if sub == "" && prog == "git" && w.kind != anyWords {
				sub = w.text
			}
			continue
		}
		if w.text == "--" {
			optsDone = true
			continue
		}
		if strings.HasPrefix(w.text, "-") && w.text != "-" {
			opts = append(opts, splitShortOpts(w.text)...)
			continue
		}
		ops = append(ops, w)
		if sub == "" && prog == "git" {
			sub = w.text
		}
	}
	if prog == "git" && sub == "push" {
		for _, w := range ops {
			if w.kind == exactWord && strings.HasPrefix(w.text, "+") {
				opts = append(opts, "--force")
			}
		}
	}
	return ops, opts, maybeMore
}

// splitShortOpts turns one option word into the short options it bundles:
// -rf is -r and -f. A long option, or a short option that carries an attached
// value (-oOUT), stays one word so a value is not read as more options.
func splitShortOpts(o string) []string {
	if strings.HasPrefix(o, "--") || o == "-" {
		return []string{o}
	}
	if !strings.HasPrefix(o, "-") || len(o) < 3 {
		return []string{o}
	}
	// Attached value: -ofile, -sKILL. Pure flag clusters split, including
	// git's numeric short options (-4f is -4 and -f).
	for i := 1; i < len(o); i++ {
		c := o[i]
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9':
		default:
			return []string{o}
		}
	}
	out := make([]string, 0, len(o)-1)
	for i := 1; i < len(o); i++ {
		out = append(out, "-"+o[i:i+1])
	}
	return out
}

// optionKey is the canonical name of opt for set matching on prog. sub is the
// entry's leading non-option words (git's subcommand first). Only the aliases
// people type for the usual Forbid entries are equated; every other option
// matches only as itself.
func optionKey(prog string, sub []string, opt string) string {
	switch prog {
	case "rm":
		switch opt {
		case "-r", "-R", "--recursive":
			return "-r"
		case "-f", "--force":
			return "-f"
		}
	case "git":
		if len(sub) > 0 && sub[0] == "push" {
			switch opt {
			case "-f", "--force":
				return "--force"
			}
		}
	}
	return opt
}

// allowMatch says whether a named Ask (or Allow) entry is known to match the
// command: an exact spelling, or for rm and git a known option-equivalent
// spelling (rm -fr under rm -rf). Unknown words never match. decideCommand
// still allows only with exactMatch; matchedAsk uses this so "always" records
// a known option spelling and not a run-time command (#351 review on #352).
func allowMatch(rule []string, c command) bool {
	if exactMatch(rule, c) {
		return true
	}
	if len(rule) == 0 || len(c.words) == 0 || !commandRule(rule) || c.opaque {
		return false
	}
	if c.words[0].kind != exactWord {
		return false
	}
	b, ok := c.words[0].base()
	if !ok || b != path.Base(rule[0]) {
		return false
	}
	prog := path.Base(rule[0])
	if !optionSetPrograms[prog] {
		return false
	}
	want := ruleRest(rule)
	_, wantOpts := splitRuleOpts(want)
	if len(wantOpts) == 0 {
		return false
	}
	rest := c.words[1:]
	if prog == "git" {
		var known bool
		if rest, known = readGitOptions(rest, nil); !known {
			return false
		}
	}
	// Operands may be a home path (~); optsCouldExact still requires the
	// options themselves to be read exactly.
	return optsCouldExact(prog, want, rest)
}

// seqCould says whether the words could start with want. A glob may stand
// for several of want's words, so it is a table over (want, words) offsets:
// at most len(want)*len(ws) steps, however many globs.
func seqCould(want []string, ws []word) bool {
	// can[k] says ws[k:] could start with want[i:], for the i being filled.
	can := make([]bool, len(ws)+1)
	for k := range can {
		can[k] = true // want[len(want):] is empty: anything starts with it
	}
	for i := len(want) - 1; i >= 0; i-- {
		next := make([]bool, len(ws)+1) // ws[len(ws):] starts with nothing
		for k := len(ws) - 1; k >= 0; k-- {
			w := ws[k]
			switch {
			case w.kind == anyWords:
				next[k] = true
			case !wildMatch(w.text, want[i]):
			case w.kind == globWord:
				// One more name of the same glob, or the next word.
				next[k] = can[k] || can[k+1]
			default:
				next[k] = can[k+1]
			}
		}
		can = next
	}
	return can[0]
}

// firstMatch returns the first rule the command matches by match.
func firstMatch(rules []string, c command, match func([]string, command) bool) (string, bool) {
	for _, r := range rules {
		if match(strings.Fields(r), c) {
			return r, true
		}
	}
	return "", false
}

// argKind says whether an option takes a value.
type argKind uint8

const (
	flagArg     argKind = iota + 1 // takes none
	needsArg                       // the rest of its word, or else the next word
	optionalArg                    // only the rest of its word (-e EOF is -e, then EOF)
)

// wrapper is a command that runs the command after its options. opts are
// every option the guard knows, from the GNU and BSD manuals: an option one
// of them lacks makes that one refuse to run, so it is safe to know; an
// option they read differently is left out. An option missing from opts
// leaves the inner command unknown, which costs a hold, never a pass.
//
// The inner command is read exactly only where the wrapper passes its words
// on as they are. What a wrapper fills in when it runs is unknown: the items
// xargs reads and appends or puts in place of its replace string, the path
// find puts for {}, the words env -S makes (read again as env's).
type wrapper struct {
	opts    map[string]argKind
	numeric bool   // -N is an option (nice's niceness)
	split   string // the long option whose value is a command line (env -S)
	assigns bool   // NAME=value words after the options set the environment
	// appends says the wrapper adds words it reads at run time after the
	// command's (xargs), unless an option in fills names a replace string.
	appends bool
	// fills are the options whose value is a replace string, and what one
	// word holding it becomes: oneWord where one item goes in its place
	// (xargs -I, the string may be part of a word), anyWords where all
	// items go (BSD xargs -J, a whole word). An optional value defaults to {}.
	fills map[string]wordKind
	// positional is how many words come after the options and before the
	// command (taskset's mask, chrt's priority, flock's file).
	positional int
	// numericPositional says that word is a number the program may leave
	// out (chrt's priority, optional for -o, -b and -i since util-linux
	// 2.42): only a number is skipped; any other exact word is the command.
	numericPositional bool
}

// wrappers run the command after them: "sudo git push" is a push. Checked
// against sudo 1.9.16, GNU coreutils 9.5, GNU findutils 4.10, GNU time 1.9,
// bash 5.2 and the macOS 15 manuals, 2026-12-04.
var wrappers = map[string]wrapper{
	"sudo": {assigns: true, opts: map[string]argKind{
		// -h is left out: sudo reads it as -h, -hHOST, and in some
		// versions -h HOST.
		"-A": flagArg, "-a": needsArg, "-B": flagArg, "-b": flagArg, "-C": needsArg, "-c": needsArg,
		"-D": needsArg, "-E": flagArg, "-e": flagArg, "-g": needsArg, "-H": flagArg, "-i": flagArg,
		"-K": flagArg, "-k": flagArg, "-l": flagArg, "-N": flagArg, "-n": flagArg, "-P": flagArg,
		"-p": needsArg, "-R": needsArg, "-r": needsArg, "-S": flagArg, "-s": flagArg, "-T": needsArg,
		"-t": needsArg, "-U": needsArg, "-u": needsArg, "-V": flagArg, "-v": flagArg,
		"--askpass": flagArg, "--auth-type": needsArg, "--background": flagArg, "--bell": flagArg,
		"--close-from": needsArg, "--login-class": needsArg, "--chdir": needsArg,
		"--preserve-env": optionalArg, "--edit": flagArg, "--group": needsArg, "--set-home": flagArg,
		"--help": flagArg, "--login": flagArg, "--remove-timestamp": flagArg,
		"--reset-timestamp": flagArg, "--list": flagArg, "--no-update": flagArg,
		"--non-interactive": flagArg, "--preserve-groups": flagArg, "--prompt": needsArg,
		"--chroot": needsArg, "--role": needsArg, "--stdin": flagArg, "--shell": flagArg,
		"--type": needsArg, "--command-timeout": needsArg, "--other-user": needsArg,
		"--user": needsArg, "--version": flagArg, "--validate": flagArg,
	}},
	"env": {split: "--split-string", assigns: true, opts: map[string]argKind{
		"-":  flagArg, // a lone - is -i
		"-0": flagArg, "-a": needsArg, "-C": needsArg, "-i": flagArg, "-L": needsArg, "-P": needsArg,
		"-S": needsArg, "-U": needsArg, "-u": needsArg, "-v": flagArg,
		"--argv0": needsArg, "--block-signal": optionalArg, "--chdir": needsArg, "--debug": flagArg,
		"--default-signal": optionalArg, "--ignore-environment": flagArg,
		"--ignore-signal": optionalArg, "--list-signal-handling": flagArg, "--null": flagArg,
		"--split-string": needsArg, "--unset": needsArg, "--help": flagArg, "--version": flagArg,
	}},
	"command": {opts: map[string]argKind{"-p": flagArg, "-v": flagArg, "-V": flagArg}},
	// A multicall binary runs the applet its first word names.
	"busybox": {opts: map[string]argKind{"--help": flagArg, "--list": flagArg, "--list-full": flagArg,
		"--install": flagArg, "-s": flagArg}},
	"toybox":  {opts: map[string]argKind{"--help": flagArg, "--version": flagArg, "--long": flagArg}},
	"builtin": {opts: map[string]argKind{}},
	"exec":    {opts: map[string]argKind{"-a": needsArg, "-c": flagArg, "-l": flagArg}},
	"nohup":   {opts: map[string]argKind{"--help": flagArg, "--version": flagArg}},
	"time": {opts: map[string]argKind{
		"-a": flagArg, "-f": needsArg, "-h": flagArg, "-l": flagArg, "-o": needsArg, "-p": flagArg,
		"-q": flagArg, "-v": flagArg, "-V": flagArg,
		"--append": flagArg, "--format": needsArg, "--help": flagArg, "--output": needsArg,
		"--portability": flagArg, "--quiet": flagArg, "--verbose": flagArg, "--version": flagArg,
	}},
	"nice": {numeric: true, opts: map[string]argKind{
		"-n": needsArg, "--adjustment": needsArg, "--help": flagArg, "--version": flagArg,
	}},
	"timeout": {opts: map[string]argKind{
		"-f": flagArg, "-k": needsArg, "-p": flagArg, "-s": needsArg, "-v": flagArg,
		"--foreground": flagArg, "--kill-after": needsArg, "--preserve-status": flagArg,
		"--signal": needsArg, "--verbose": flagArg, "--help": flagArg, "--version": flagArg,
	}},
	// Programs that run the command after them (util-linux 2.40, GNU
	// coreutils 9.5, OpenBSD doas, expect's unbuffer; 2026-12-04). An
	// option left out (taskset -p, chrt -p, ionice -p: a process, not a
	// command) makes the command unknown.
	"setsid": {opts: map[string]argKind{"-c": flagArg, "--ctty": flagArg, "-f": flagArg, "--fork": flagArg,
		"-w": flagArg, "--wait": flagArg, "--help": flagArg, "--version": flagArg}},
	"stdbuf": {opts: map[string]argKind{"-i": needsArg, "-o": needsArg, "-e": needsArg,
		"--input": needsArg, "--output": needsArg, "--error": needsArg, "--help": flagArg, "--version": flagArg}},
	"ionice": {opts: map[string]argKind{"-c": needsArg, "--class": needsArg, "-n": needsArg,
		"--classdata": needsArg, "-t": flagArg, "--ignore": flagArg, "--help": flagArg, "--version": flagArg}},
	"doas":     {opts: map[string]argKind{"-u": needsArg, "-C": needsArg, "-n": flagArg, "-L": flagArg}},
	"unbuffer": {opts: map[string]argKind{"-p": flagArg}},
	"taskset": {positional: 1, opts: map[string]argKind{"-c": flagArg, "--cpu-list": flagArg,
		"-a": flagArg, "--all-tasks": flagArg, "--help": flagArg, "--version": flagArg}},
	"chrt": {positional: 1, numericPositional: true, opts: map[string]argKind{"-o": flagArg, "--other": flagArg, "-f": flagArg,
		"--fifo": flagArg, "-r": flagArg, "--rr": flagArg, "-b": flagArg, "--batch": flagArg,
		"-i": flagArg, "--idle": flagArg, "-d": flagArg, "--deadline": flagArg, "-R": flagArg,
		"--reset-on-fork": flagArg, "-v": flagArg, "--verbose": flagArg, "-T": needsArg, "--sched-runtime": needsArg,
		"-P": needsArg, "--sched-period": needsArg, "-D": needsArg, "--sched-deadline": needsArg}},
	"flock": {positional: 1, opts: map[string]argKind{"-s": flagArg, "--shared": flagArg, "-x": flagArg,
		"-e": flagArg, "--exclusive": flagArg, "-u": flagArg, "--unlock": flagArg, "-n": flagArg,
		"--nonblock": flagArg, "-w": needsArg, "--timeout": needsArg, "-E": needsArg,
		"--conflict-exit-code": needsArg, "-o": flagArg, "--close": flagArg, "-F": flagArg,
		"--no-fork": flagArg, "--verbose": flagArg}},
	"xargs": {appends: true, fills: map[string]wordKind{
		"-I": oneWord, "-i": oneWord, "--replace": oneWord, "-J": anyWords,
	}, opts: map[string]argKind{
		"-0": flagArg, "-a": needsArg, "-d": needsArg, "-E": needsArg, "-e": optionalArg,
		"-I": needsArg, "-i": optionalArg, "-J": needsArg, "-L": needsArg, "-l": optionalArg,
		"-n": needsArg, "-o": flagArg, "-P": needsArg, "-p": flagArg, "-R": needsArg, "-r": flagArg,
		"-S": needsArg, "-s": needsArg, "-t": flagArg, "-x": flagArg,
		"--null": flagArg, "--arg-file": needsArg, "--delimiter": needsArg, "--eof": optionalArg,
		"--replace": optionalArg, "--max-lines": optionalArg, "--max-args": needsArg,
		"--open-tty": flagArg, "--interactive": flagArg, "--no-run-if-empty": flagArg,
		"--max-chars": needsArg, "--verbose": flagArg, "--show-limits": flagArg, "--exit": flagArg,
		"--max-procs": needsArg, "--process-slot-var": needsArg, "--help": flagArg, "--version": flagArg,
	}},
}

// gitOptions are git's global options, before its subcommand (git 2.47). Git
// reads each as a whole word: no clusters, no shortened names.
var gitOptions = map[string]argKind{
	"-v": flagArg, "--version": flagArg, "-h": flagArg, "--help": flagArg,
	"-C": needsArg, "-c": needsArg, "--config-env": needsArg,
	"--exec-path": optionalArg, "--html-path": flagArg, "--man-path": flagArg, "--info-path": flagArg,
	"-p": flagArg, "--paginate": flagArg, "-P": flagArg, "--no-pager": flagArg,
	"--no-replace-objects": flagArg, "--no-lazy-fetch": flagArg, "--no-optional-locks": flagArg,
	"--no-advice": flagArg, "--bare": flagArg, "--git-dir": needsArg, "--work-tree": needsArg,
	"--namespace": needsArg, "--super-prefix": needsArg, "--literal-pathspecs": flagArg,
	"--no-literal-pathspecs": flagArg,
	"--glob-pathspecs":       flagArg, "--noglob-pathspecs": flagArg, "--icase-pathspecs": flagArg,
	"--list-cmds": optionalArg, "--attr-source": needsArg,
}

// notOption says whether w, not read exactly, is still surely no option: one
// word that starts with a known character other than -. It is then the
// command (or subcommand) the options end at.
func notOption(w word) bool {
	return (w.kind == oneWord || w.kind == globWord) && w.text != "" &&
		w.text[0] != '-' && !strings.HasPrefix(w.text, nonLiteral)
}

// valueWord says whether w can be read as an option's value: one word, or one
// whose parts are unknown. A glob or an unquoted $X may be more words than
// one, and then where the options end is not known.
func valueWord(w word) bool { return w.kind == exactWord || w.kind == oneWord }

// readGitOptions reads git's global options at the front of words. rest
// starts at the subcommand. known is false when a word there is not one git's
// table holds, or not read exactly: then the subcommand is not known.
// seen, when not nil, is called with each option and its value, as one
// word, attached (--config-env=k=v) or the next.
func readGitOptions(words []word, seen func(name string, value word)) (rest []word, known bool) {
	for len(words) > 0 {
		w := words[0]
		if w.kind != exactWord {
			return words, notOption(w)
		}
		if !strings.HasPrefix(w.text, "-") {
			return words, true
		}
		words = words[1:]
		name, _, attached := strings.Cut(w.text, "=")
		k, ok := gitOptions[name]
		switch {
		case !ok:
			return nil, false
		case attached && k == flagArg:
			return nil, false
		case attached && strings.HasPrefix(name, "--"):
			if seen != nil {
				seen(name, word{text: w.text[len(name)+1:], kind: w.kind})
			}
		case attached: // -c=x is no option git knows
			return nil, false
		case k == needsArg:
			if len(words) == 0 {
				return nil, true // git stops with an error
			}
			if !valueWord(words[0]) {
				return nil, false
			}
			if seen != nil {
				seen(name, words[0])
			}
			words = words[1:]
		}
	}
	return nil, true
}

// readOptions reads a wrapper's options at the front of words, as getopt does
// with the + of these programs: up to the first word that is no option, or
// through a --. A cluster of short options (-vs TERM) gives the rest of the
// word, or else the next word, to the first of them that takes a value. A long
// option is matched by its whole name only. split, when not nil, is the
// command line env -S carried, as words, for rest to follow. known is false
// when an option is not one the wrapper's table holds, or a word read as an
// option or its value was not read exactly: then the inner command is
// unknown. seen, when not nil, is called with each option that ends a word,
// its value, and whether it has one.
func readOptions(sp wrapper, words []word, seen func(name, value string, has bool)) (rest, split []word, known bool) {
	for len(words) > 0 {
		w := words[0]
		if w.kind != exactWord {
			return words, nil, notOption(w)
		}
		o := w.text
		if o == "--" {
			return words[1:], nil, true
		}
		if !strings.HasPrefix(o, "-") || (o == "-" && sp.opts["-"] == 0) {
			return words, nil, true
		}
		words = words[1:]
		if o == "-" || (sp.numeric && isNiceNumber(o)) {
			continue
		}
		name, value, attached, k, ok := readOption(sp, o)
		if !ok {
			return nil, nil, false
		}
		splits := sp.split != "" && (name == sp.split || name == "-S")
		if k == needsArg && !attached {
			if len(words) == 0 {
				return nil, nil, true // the program stops with an error
			}
			v := words[0]
			if !valueWord(v) || (splits && v.kind != exactWord) {
				return nil, nil, false // a command line known only at run time
			}
			value, attached, words = v.text, true, words[1:]
		}
		if seen != nil {
			seen(name, value, attached)
		}
		if splits {
			s, ok := splitString(value)
			if !ok {
				return nil, nil, false
			}
			return words, s, true
		}
	}
	return nil, nil, true
}

// readOption reads one option word against the wrapper's table. name is the
// option that ends the word, value the part of the word that is its value
// when attached says there is one, and k how it takes a value. ok is false
// when the word holds an option the table lacks, or a value an option takes
// none of.
func readOption(sp wrapper, o string) (name, value string, attached bool, k argKind, ok bool) {
	if long, isLong := strings.CutPrefix(o, "--"); isLong {
		n, v, eq := strings.Cut(long, "=")
		name = "--" + n
		k = sp.opts[name]
		if k == 0 || (eq && k == flagArg) {
			return "", "", false, 0, false
		}
		return name, v, eq, k, true
	}
	for i := 1; i < len(o); i++ {
		name = "-" + o[i:i+1]
		k = sp.opts[name]
		switch k {
		case 0:
			return "", "", false, 0, false
		case flagArg:
			continue
		}
		return name, o[i+1:], i+1 < len(o), k, true
	}
	return name, "", false, flagArg, true
}

// isNiceNumber says whether o is nice's old form of a niceness: -10, --5, -+5.
func isNiceNumber(o string) bool {
	s := strings.TrimPrefix(o, "-")
	s = strings.TrimPrefix(strings.TrimPrefix(s, "-"), "+")
	if s == "" {
		return false
	}
	for _, c := range s {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}

// splitString is env -S's value as the words env makes of it, when it reads
// exactly: cut at ASCII white space, as env cuts it, with none of the quotes,
// escapes, ${…} and # that env gives a meaning. A value with any of them is
// not read.
func splitString(v string) ([]word, bool) {
	if strings.ContainsAny(v, "'\"\\$#") {
		return nil, false
	}
	return exactWords(strings.FieldsFunc(v, func(r rune) bool {
		return r == ' ' || r == '\t' || r == '\n' || r == '\v' || r == '\f' || r == '\r'
	})...), true
}

// inertPrograms run nothing of their arguments or their environment, in
// any version the guard knows (GNU, BSD, busybox): their arguments are data.
// Every other program may run what it is given (walker.scan). A program
// missing here costs only a probe of its arguments, which can hold or
// refuse a line and never allows one; a program here that does run an
// argument would hide it, so one goes here only when no option of it runs
// anything (sort, tar, rg, sed, awk and less do, so they are not here).
var inertPrograms = map[string]bool{
	"echo": true, "printf": true, "cat": true, "ls": true, "pwd": true, "cd": true,
	"mkdir": true, "rmdir": true, "touch": true, "rm": true, "cp": true, "mv": true, "ln": true,
	"chmod": true, "chown": true, "head": true, "tail": true, "wc": true, "grep": true,
	"egrep": true, "fgrep": true, "cut": true, "tr": true, "uniq": true, "basename": true,
	"dirname": true, "realpath": true, "readlink": true, "stat": true, "du": true, "df": true,
	"date": true, "true": true, "false": true, "test": true, "[": true, "which": true,
	"type": true, "sleep": true, "mktemp": true, "cmp": true, "comm": true, "tee": true,
	"export": true, "unset": true, "shift": true, "exit": true, "return": true, "wait": true,
	"kill": true,
}

// gitRead is what git runs that its words do not show.
type gitRead struct {
	opaque bool         // a setting that may run a program: git is not what its words say
	from   int          // the first word after the subcommand: what it may run starts there
	data   map[int]bool // words that are git's data, such as a commit message
	values []word       // setting values git may run as a shell line
}

// readGit reads a git command's configuration: -c, --config-env, and the
// environment set for it. A setting the guard does not know to be data
// (gitDataKey, gitDataEnv) may run a program: an alias names one for a
// subcommand, core.fsmonitor, core.pager, core.sshCommand, credential.helper
// and a diff or merge driver run one, GIT_CONFIG_* and HOME point git at more
// of them. Then git is opaque, never matched exactly by a rule naming git,
// and could be any git command; the setting's value is probed as a shell
// line. A key missing from the data list costs only that.
func readGit(words, env []word) gitRead {
	g := gitRead{from: 1, data: map[int]bool{}}
	setting := func(key string, v word) {
		if gitDataKey(key) {
			return
		}
		g.opaque = true
		g.values = append(g.values, v)
	}
	for _, e := range env {
		name, v, _ := strings.Cut(e.text, "=")
		if !gitDataEnv(name) {
			g.opaque = true
			g.values = append(g.values, word{text: v, kind: e.kind, slash: e.slash})
		}
	}
	args := words[1:]
	rest, known := readGitOptions(args, func(name string, v word) {
		if name != "-c" && name != "--config-env" {
			return
		}
		key, val, _ := strings.Cut(v.text, "=")
		if v.kind != exactWord || strings.Contains(key, nonLiteral) {
			g.opaque = true
			g.values = append(g.values, word{text: nonLiteral, kind: anyWords})
			return
		}
		if name == "--config-env" {
			val, v.kind = nonLiteral, anyWords // from the environment
		}
		setting(key, word{text: val, kind: v.kind})
	})
	if !known {
		g.opaque = true
		return g
	}
	if len(rest) > 0 {
		g.from = len(words) - len(rest) + 1
	}
	for i := g.from; i+1 < len(words); i++ {
		if gitMessageOptions[words[i].text] && words[i].kind == exactWord {
			g.data[i+1] = true
		}
	}
	return g
}

// gitMessageOptions take a text git never runs: a message, a pattern, a
// name, a format.
var gitMessageOptions = map[string]bool{
	"-m": true, "--message": true, "--grep": true, "--author": true, "--committer": true,
	"-S": true, "-G": true, "--format": true, "--pretty": true, "-e": true,
}

// gitDataKey says a git setting is data: git never runs its value.
// Section and key are matched without case, as git reads them.
func gitDataKey(key string) bool {
	k := strings.ToLower(key)
	if strings.HasPrefix(k, "color.") || strings.HasPrefix(k, "advice.") {
		return true
	}
	return gitDataKeys[k]
}

var gitDataKeys = map[string]bool{
	"user.name": true, "user.email": true, "user.useconfigonly": true,
	"core.quotepath": true, "core.autocrlf": true, "core.safecrlf": true, "core.eol": true,
	"core.filemode": true, "core.ignorecase": true, "core.longpaths": true,
	"core.precomposeunicode": true, "core.abbrev": true, "core.commentchar": true,
	"core.untrackedcache": true, "core.preloadindex": true,
	"init.defaultbranch": true, "safe.directory": true, "commit.gpgsign": true, "tag.gpgsign": true,
	"pull.rebase": true, "pull.ff": true, "merge.ff": true, "push.default": true,
	"push.autosetupremote": true, "fetch.prune": true, "rebase.autosquash": true,
	"rebase.autostash": true, "diff.renames": true, "diff.noprefix": true,
	"diff.mnemonicprefix": true, "status.showuntrackedfiles": true, "gc.auto": true,
	"protocol.version": true, "http.sslverify": true, "http.version": true, "http.postbuffer": true,
	"maintenance.auto": true,
}

// gitDataEnv says an environment variable set for git is data to it. Git's
// own (GIT_*) are data only when listed here. Of the others, those git reads
// to find a program or more settings are not (git 2.47's git(1), git-var(1)
// and git-config(1)); every other name is data to git, and its value is
// still probed.
func gitDataEnv(name string) bool {
	switch name {
	case "HOME", "XDG_CONFIG_HOME", "PATH", "EDITOR", "VISUAL", "PAGER", "LESSOPEN",
		"SSH_ASKPASS", "LESSCLOSE", "GNUPGHOME":
		return false
	}
	if !strings.HasPrefix(name, "GIT_") {
		return true
	}
	switch {
	case strings.HasPrefix(name, "LC_"), strings.HasPrefix(name, "GIT_TRACE"),
		strings.HasPrefix(name, "GIT_AUTHOR_"), strings.HasPrefix(name, "GIT_COMMITTER_"):
		return true
	}
	switch name {
	case "LANG", "LANGUAGE", "TZ", "TERM", "NO_COLOR", "CI",
		"GIT_TERMINAL_PROMPT", "GIT_OPTIONAL_LOCKS", "GIT_FLUSH", "GIT_PROGRESS_DELAY",
		"GIT_LITERAL_PATHSPECS", "GIT_GLOB_PATHSPECS", "GIT_NOGLOB_PATHSPECS",
		"GIT_ICASE_PATHSPECS", "GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_NAMESPACE",
		"GIT_CEILING_DIRECTORIES", "GIT_LFS_SKIP_SMUDGE", "GIT_MERGE_AUTOEDIT", "GIT_ADVICE",
		"GIT_NO_REPLACE_OBJECTS", "GIT_REDACT_COOKIES", "GIT_DEFAULT_HASH":
		return true
	}
	return false
}
