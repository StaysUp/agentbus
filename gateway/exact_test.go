package gateway

import (
	"runtime"
	"strings"
	"testing"
)

// The guard decides only what it reads exactly. A word known only at run time
// in a place a rule compares is never allowed: it is held, or refused when a
// forbid entry could be it. An argument no rule compares keeps the command's
// decision.
func TestUnknownWordInComparedPlace(t *testing.T) {
	r := Rules{Allow: []string{"*"}, Ask: []string{"git commit"}, Forbid: []string{"rm", "git push"}, Unlisted: Ask}
	for _, tc := range []struct {
		line string
		want Decision
	}{
		// The command name.
		{"$X -rf build", Refuse},           // any words: could be rm
		{`"$X" -rf build`, Refuse},         // one word: could be rm
		{"r* -rf build", Refuse},           // a glob: could be rm
		{"r? -rf build", Refuse},           // a glob: could be rm
		{"[r]m -rf build", Refuse},         // a class: could be rm
		{"$(echo rm) x", Refuse},           // a command's output
		{"~rm x", Refuse},                  // a tilde: a home folder
		{`"$X"`, Refuse},                   // one word: could be rm, never git push
		{"l* -la", Ask},                    // a glob that cannot be rm: held, never allowed
		{"$'\\162m' -rf x", Refuse},        // an octal escape is read as bash reads it
		{"$'rm\\x00foo' -rf x", Refuse},    // bash cuts $'…' at a NUL
		{"x?[a] -la", Ask},                 // never rm or git: held, never allowed
		{"[[:lower:]]m -rf x", Refuse},     // a POSIX class: could be rm
		{"/b[i]n/[r]m -rf x", Refuse},      // classes in two parts of a path
		{"x[a]* -la", Refuse},              // mvdan reads x[ as an array: not parsed, not known
		{`"$VENV/bin/python" x.py`, Allow}, // the base name is read exactly
		{"~/bin/ls -la", Allow},            // so is this one
		// A word a forbid or ask entry compares.
		{"git $SUB", Refuse},                // could be push
		{`git "$SUB" origin`, Refuse},       // could be push
		{"git p* origin", Refuse},           // could be push
		{"git c*", Ask},                     // could be commit, not push
		{"git -C $D push", Refuse},          // the value may be more words than one
		{`git -C "$D" push`, Refuse},        // one word: read exactly, and a push
		{`git -C "$D" status`, Allow},       // one word: read exactly, not a push
		{"git --frobnicate x push", Refuse}, // an option git's table lacks
		{"git --frobnicate x status", Refuse},
		{"git --no-pager log", Allow},
		{"git --no-literal-pathspecs status", Allow},
		// Arguments after the compared words.
		{"git status $X", Allow},
		{"ls *.go", Allow},
		{"cat ~/notes.md", Allow},
		{"echo $HOME", Allow},
	} {
		if dec, _ := classify(r, tc.line); dec != tc.want {
			t.Errorf("classify(%q) = %v; want %v", tc.line, dec, tc.want)
		}
	}
}

// A program word whose folder is known only at run time is one word: its
// base name and the words after it are read exactly, so a narrow allow entry
// still allows it (CodeRabbit, 2026-12-04).
func TestProgramInUnknownFolder(t *testing.T) {
	r := Rules{Allow: []string{"git status", "go test"}, Unlisted: Ask}
	for _, tc := range []struct {
		line string
		want Decision
	}{
		{`"$TOOLS/bin/git" status`, Allow},
		{`"$TOOLS/bin/go" test ./...`, Allow},
		{`"$TOOLS/bin/git" push`, Ask},
		{`$TOOLS/bin/git status`, Ask}, // unquoted: may be more words than one
	} {
		if dec, _ := classify(r, tc.line); dec != tc.want {
			t.Errorf("classify(%q) = %v; want %v", tc.line, dec, tc.want)
		}
	}
}

// A wrapper with an option the guard's table does not hold runs a command
// that is not known: never allowed, and refused when a forbid entry exists.
// The table only lets more commands be read exactly.
func TestWrapperUnknownOption(t *testing.T) {
	open := Rules{Allow: []string{"*"}, Unlisted: Ask}
	guarded := Rules{Allow: []string{"*"}, Forbid: []string{"git push"}, Unlisted: Ask}
	for _, line := range []string{
		"xargs --frobnicate 1 ls",
		"env --frobnicate foo ls",
		"env --sp='ls x'", // a shortened --split-string
		"sudo --frobnicate ls",
		"sudo -h host ls", // sudo reads -h more than one way
		"/usr/bin/time --frobnicate x ls",
		"nice --frobnicate ls",
		"nohup -x ls",
		"timeout --frobnicate 60 ls",
		"timeout 0x10 ls",
		"env -S 'ls \"x\"'", // a quoted value env reads its own way
		"env $OPTS ls",
		"env FOO=$X ls", // the value may be more words than one
		"sudo -u $U ls", // the value may be more words than one
		"command $X ls",
	} {
		if dec, _ := classify(open, line); dec != Ask {
			t.Errorf("open: classify(%q) = %v; want Ask", line, dec)
		}
		if dec, _ := classify(guarded, line); dec != Refuse {
			t.Errorf("guarded: classify(%q) = %v; want Refuse", line, dec)
		}
	}
	// What the tables hold is read exactly.
	for _, line := range []string{
		"xargs -0 -n 1 ls",
		"xargs -I {} ls {}",
		"env -i PATH=/bin ls",
		"env - ls",
		"env -S 'ls -la'",
		"sudo -E -u root ls",
		"nice -n 10 ls",
		"nice -10 ls",
		"timeout -s KILL 5m ls",
		"time -p ls",
		"nohup ls",
		"command -p ls",
		`sudo -u "$U" ls`,
		`env FOO="$X" ls`,
	} {
		if dec, _ := classify(guarded, line); dec != Allow {
			t.Errorf("guarded: classify(%q) = %v; want Allow", line, dec)
		}
	}
}

// Brace expansion is done as the shell does it: a word becomes the words it
// expands to, in its place.
func TestBraceExpansion(t *testing.T) {
	r := Rules{Allow: []string{"*"}, Forbid: []string{"rm -rf", "git push"}, Unlisted: Ask}
	for _, tc := range []struct {
		line string
		want Decision
	}{
		{"{rm,-rf} x", Refuse},                   // rm -rf x
		{"rm {-rf,x}", Refuse},                   // rm -rf x
		{"git {push,origin}", Refuse},            // git push origin
		{"sudo {git,push}", Refuse},              // sudo git push
		{"rm {-r,-f} x", Allow},                  // rm -r -f x: the entry names -rf
		{"echo {a,b}{1..3}", Allow},              // ordinary
		{"'{rm,-rf}' x", Allow},                  // quoted: no expansion, a command named {rm,-rf}
		{"{rm} x", Allow},                        // no comma: no expansion
		{"git push{,}", Refuse},                  // git push push
		{"{git,} push", Refuse},                  // git push: the empty alternative is removed
		{"git {,} push", Refuse},                 // git push
		{"git -C . {,} push", Refuse},            // git -C . push
		{"bash -c '{git,} push'", Refuse},        // the inner line is read the same way
		{"{rm,} -rf x", Refuse},                   // rm -rf x
		{"echo {,}", Allow},                      // echo, with no argument left
		{`echo {"",x}`, Allow},                   // a quoted empty stays an argument
		{`git {"",push}`, Allow},                 // git "" push: no subcommand push
		{"echo {1..100}{1..100}{1..100}", Allow}, // too large to expand: an argument
		{"{1..100}{1..100}{1..100} x", Refuse},   // too many words to read what it may run
	} {
		if dec, _ := classify(r, tc.line); dec != tc.want {
			t.Errorf("classify(%q) = %v; want %v", tc.line, dec, tc.want)
		}
	}
}

// What a shell or find runs is read the same way, and a script built at run
// time is a command that is not known.
func TestInnerCommandsReadExactly(t *testing.T) {
	r := Rules{Allow: []string{"*"}, Forbid: []string{"rm"}, Unlisted: Ask}
	for _, tc := range []struct {
		line string
		want Decision
	}{
		{"find . -exec sudo rm {} \\;", Refuse}, // a wrapper inside -exec
		{"find . -exec {rm,x} \\;", Refuse},
		{"find . $ACTION rm {} \\;", Refuse}, // could be -exec
		{"find . -name *.o -delete", Allow},  // the glob cannot be -exec
		{"bash -c \"$S\"", Refuse},
		{"bash $OPTS 'rm x'", Refuse}, // could be -c
		{"bash <<EOF\n$X\nEOF", Refuse},
		{"eval $X", Refuse},
		{"find . -exec sh -c 'echo {}' \\;", Refuse}, // find puts a path in the script
		{"find . -exec {} \\;", Refuse},              // each path found is run
		{"find . -exec echo + rm \\;", Allow},        // + ends -exec only after {}
		{"find . -exec echo {} +", Allow},
		{"find . -exec ls $X -exec rm x \\;", Refuse}, // $X may end the first action
		{`find . -exec grep "$P" {} +`, Refuse},       // "$P" may be ;: not known, and could be rm
		{"find . -exec sh -c 'echo \"$1\"' _ {} \\;", Allow},
		{"env -S'-i rm x'", Refuse},    // env reads options again from -S
		{"env -S'-S -i rm x'", Refuse}, // and again
		{"env a-b=1 rm x", Refuse},     // any word with an = is env's assignment
		{"sudo a-b=1 rm x", Refuse},    // and sudo's
		{`env "x$Y" rm x`, Refuse},     // may be an assignment: not known
		{"env a-b=1 ls", Allow},
		{"nohup a=1 ls", Allow}, // nohup runs a=1: a command named so
		{"bash -c 'ls'", Allow},
		{"bash script.sh", Allow},
		{`bash -s arg <<< "$MSG"`, Refuse}, // -s reads it as commands
		{`bash - <<< "rm x"`, Refuse},      // so does a lone -
		{`bash <<< "$MSG"`, Refuse},
		{`bash ./read.sh <<< "rm x"`, Refuse}, // its data, read as commands too: never less
	} {
		if dec, _ := classify(r, tc.line); dec != tc.want {
			t.Errorf("classify(%q) = %v; want %v", tc.line, dec, tc.want)
		}
	}
}

// A stack of wrappers past the bound is a command that is not known.
func TestDeepWrapperStackUnderAllowAll(t *testing.T) {
	r := Rules{Allow: []string{"*"}, Forbid: []string{"rm"}, Unlisted: Ask}
	line := ""
	for range maxPrefixes + 5 {
		line += "env "
	}
	if dec, _ := classify(r, line+"rm x"); dec != Refuse {
		t.Errorf("a deep stack before rm decided %v; want Refuse", dec)
	}
}

func TestAnsiC(t *testing.T) {
	for in, want := range map[string]string{
		`\162m`:      "rm",
		`\x72m`:      "rm",
		`rm`:         "rm",
		`r\x00m`:     "r",
		`a\nb`:       "a\nb",
		`100%s`:      "100%s",
		`\q`:         `\q`,
		`\cA`:        "\x01",
		`\'quoted\'`: "'quoted'",
	} {
		if got := ansiC(in); got != want {
			t.Errorf("ansiC(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestWildMatch(t *testing.T) {
	for _, tc := range []struct {
		pattern, s string
		want       bool
	}{
		{"rm", "rm", true},
		{"rm", "rmx", false},
		{nonLiteral, "rm", true},
		{"r" + nonLiteral, "rm", true},
		{nonLiteral + ".o", "-rf", false},
		{"-r" + nonLiteral, "-rf", true},
		{"a" + nonLiteral + "b" + nonLiteral + "c", "axbyc", true},
		{"a" + nonLiteral + "b" + nonLiteral + "c", "axyc", false},
		{"ab" + nonLiteral + "ba", "aba", false},
	} {
		if got := wildMatch(tc.pattern, tc.s); got != tc.want {
			t.Errorf("wildMatch(%q, %q) = %v, want %v", tc.pattern, tc.s, got, tc.want)
		}
	}
}

// A glob stands for one word or more, each matching it: it may cover several
// of a rule's words.
func TestSeqCould(t *testing.T) {
	g := func(p string) word { return word{text: p, kind: globWord} }
	x := func(s string) word { return word{text: s} }
	many := word{text: nonLiteral, kind: anyWords}
	for _, tc := range []struct {
		want []string
		ws   []word
		ok   bool
	}{
		{[]string{"push", "origin", "x"}, []word{g(nonLiteral), x("x")}, true},
		{[]string{"push", "y"}, []word{g("p" + nonLiteral), x("x")}, false},
		{[]string{"push", "y"}, []word{g(nonLiteral), g(nonLiteral), g(nonLiteral), x("x")}, true},
		{[]string{"a", "b", "c"}, []word{g("a"), g("a"), g("a"), x("c")}, false},
		{[]string{"push"}, []word{x("pull"), many}, false},
		{[]string{"push", "x"}, []word{x("push"), many}, true},
		{nil, nil, true},
	} {
		if got := seqCould(tc.want, tc.ws); got != tc.ok {
			t.Errorf("seqCould(%q, %+v) = %v, want %v", tc.want, tc.ws, got, tc.ok)
		}
	}
}

// xargs fills in what it reads when it runs: appended after the command, or
// in place of its replace string. Those words are unknown (CodeRabbit,
// 2026-12-04).
func TestXargsFillsAtRunTime(t *testing.T) {
	r := Rules{Allow: []string{"*"}, Forbid: []string{"rm -rf", "git push"}, Unlisted: Ask}
	for _, tc := range []struct {
		line string
		want Decision
	}{
		{"echo -rf / | xargs rm", Refuse},                   // input appended: could be -rf
		{"echo 'rm -rf x' | xargs -I{} sh -c '{}'", Refuse}, // input as the script
		{"xargs -i sh -c '{}'", Refuse},                     // -i's replace string is {}
		{"xargs --replace=@ git @", Refuse},                 // could be push
		{"xargs -J % git %", Refuse},                        // every item in place of %
		{"xargs -I{} -n 2 git {}", Refuse},                  // -n undoes -I: items appended
		{"xargs -I {} ls {}", Allow},
		{"xargs ls -la", Allow},
		{"xargs rm", Refuse}, // stdin may add -rf
		{"xargs git", Refuse},
		{"xargs git status", Allow}, // the subcommand is read, items follow it
	} {
		if dec, _ := classify(r, tc.line); dec != tc.want {
			t.Errorf("classify(%q) = %v; want %v", tc.line, dec, tc.want)
		}
	}
}

// A program word that may become more words than one hides where a wrapper's
// inner command starts; find's {} before + is many paths at once
// (CodeRabbit, 2026-12-04).
func TestManyWordsWhereOneWasRead(t *testing.T) {
	r := Rules{Allow: []string{"*"}, Forbid: []string{"rm", "cp a b"}, Unlisted: Ask}
	for _, tc := range []struct {
		line string
		want Decision
	}{
		{"/usr/*/env rm x", Refuse}, // read as env: rm is its command
		{"/usr/*/env ls", Refuse},   // the glob's next name may be the command: not known
		{`"$D/env" ls`, Allow},      // one word: its next word is the command
		{"find . -exec cp {} +", Refuse},
		{"find . -exec cp {} \\;", Allow}, // one path at a time
	} {
		if dec, _ := classify(r, tc.line); dec != tc.want {
			t.Errorf("classify(%q) = %v; want %v", tc.line, dec, tc.want)
		}
	}
}

// find -exec inside find -exec is read to a bound, then not known.
func TestNestedFindBound(t *testing.T) {
	r := Rules{Allow: []string{"*"}, Forbid: []string{"git push"}, Unlisted: Ask}
	line := "find ."
	for range maxNesting + 2 {
		line += " -exec find ."
	}
	if dec, _ := classify(r, line+" -exec ls"); dec != Refuse {
		t.Errorf("a deep find stack decided %v; want Refuse (not known)", dec)
	}
	if dec, _ := classify(r, "find . -exec find . -exec ls \\;"); dec != Allow {
		t.Errorf("two finds decided %v; want Allow", dec)
	}
}

// An unclosed [ that crosses into a later word part truncates the rest of the
// word; when the discarded tail holds a slash, the base name is no longer
// known either.
func TestOpenClassAcrossPartsWithSlash(t *testing.T) {
	r := Rules{Allow: []string{"*"}, Forbid: []string{"rm"}, Unlisted: Ask}
	for _, tc := range []struct {
		line string
		want Decision
	}{
		{"/b[i'']n/rm -rf /", Refuse},
		{`/b[i""]n/rm -rf /`, Refuse},
		{`/b[i/x""]n/rm -rf /`, Refuse},
		{`ssh host '/b[i""]n/rm -rf /'`, Refuse},
		{`git -c core.pager='/b[i""]n/rm -rf /' log`, Refuse},
		{`r["m"] -rf build`, Refuse},
		{`/bin/l["s"] -la`, Ask}, // no slash after [: base is l*, cannot be rm
		{"/bin/l[s''] -la", Ask}, // slash only before [: base is l*, cannot be rm
	} {
		if dec, _ := classify(r, tc.line); dec != tc.want {
			t.Errorf("classify(%q) = %v; want %v", tc.line, dec, tc.want)
		}
	}
}

// POSIX sh, bash and zsh treat a lone - like -- as ending options: after -c,
// the next word is the inline script; before -c, -c is a script file name.
func TestShellLoneDashTerminator(t *testing.T) {
	forbid := Rules{Allow: []string{"*"}, Forbid: []string{"rm", "git push"}, Unlisted: Ask}
	for _, tc := range []struct {
		line string
		want Decision
	}{
		{"sh -c - 'rm -rf /tmp/x'", Refuse},
		{"bash -c - 'git push origin main'", Refuse},
		{"zsh -lc - 'rm</dev/null'", Refuse},
		{"sh -ec - 'ls'", Allow},
		{`sh -c - "$S"`, Refuse},
	} {
		if dec, _ := classify(forbid, tc.line); dec != tc.want {
			t.Errorf("forbid: classify(%q) = %v; want %v", tc.line, dec, tc.want)
		}
	}
	narrow := Rules{Allow: []string{"ls"}, Unlisted: Ask}
	for _, tc := range []struct {
		line string
		want Decision
	}{
		{"sh -c - 'ls'", Allow}, // inline script extracted
		{"sh - -c 'ls'", Ask},   // - ends options before -c: -c is a file
		{`sh -c - "$S"`, Ask},   // script after - is unknown at run time
	} {
		if dec, _ := classify(narrow, tc.line); dec != tc.want {
			t.Errorf("narrow: classify(%q) = %v; want %v", tc.line, dec, tc.want)
		}
	}
}

// Probes must parse whitespace-free shell syntax (redirections, subshells,
// command substitution, braces, quotes, $IFS) and single-word setting values,
// without false-positiving ordinary data arguments to non-inert tools.
func TestProbeShellSyntaxWithoutSpaces(t *testing.T) {
	// Keep git out of Forbid here so git -c settings are tested through their
	// probed values rather than git's opaque flag matching a git rule.
	r := Rules{Allow: []string{"*"}, Forbid: []string{"rm"}, Unlisted: Ask}
	for _, tc := range []struct {
		line string
		want Decision
	}{
		{"ssh host 'rm</dev/null'", Refuse},
		{"ssh host 'rm>/dev/null'", Refuse},
		{"ssh host '(rm)'", Refuse},
		{"ssh host '$(rm)'", Refuse},
		{"ssh host '`rm`'", Refuse},
		{"ssh host '{rm,-rf,/}'", Refuse},
		{"ssh host 'rm$IFS-rf'", Refuse},
		{"ssh host 'rm${IFS}-rf'", Refuse},
		{`ssh host 'r""m'`, Refuse},
		{`ssh host 'r\m'`, Refuse},
		{"su -c 'rm</dev/null' me", Refuse},
		{"flock /tmp/l -c 'rm</dev/null'", Refuse},
		{"git -c alias.x='!$(rm)' x", Refuse},
		{"git -c alias.x='!rm$IFS-rf' x", Refuse},
		{"git -c core.fsmonitor='$(rm)' status", Refuse},
		{"git -c core.pager='rm</dev/null' log", Refuse},
		{"git -c core.pager=rm log", Refuse},
		{"git -c alias.x='!rm' x", Refuse},
		{"EDITOR=rm frobnicate", Refuse},
		// Ordinary non-inert arguments stay allowed.
		{"curl 'https://example.com/a?b=1'", Allow},
		{"rg '$foo' file.txt", Allow},
		{"rg 'foo$' file.txt", Allow},
		{"rg '[a-z]+' file.txt", Allow},
		{"jq '{a:1}' file.json", Allow},
		{"jq '.items[]' file.json", Allow},
		{"sed 's/a/b/' file.txt", Allow},
		{"FOO='$X' frobnicate", Allow},
		{"git -c core.pager=less log", Allow},
		{"git -c alias.x='!echo /tmp/rm' x", Allow},
	} {
		if dec, _ := classify(r, tc.line); dec != tc.want {
			t.Errorf("classify(%q) = %v; want %v", tc.line, dec, tc.want)
		}
	}
	gitForbid := Rules{Allow: []string{"*"}, Forbid: []string{"git push"}, Unlisted: Ask}
	if dec, _ := classify(gitForbid, "ssh host '{git,push,origin,main}'"); dec != Refuse {
		t.Errorf("classify(brace git push) = %v; want Refuse", dec)
	}
}

// allocated is how many bytes f allocates.
func allocated(f func()) uint64 {
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	f()
	runtime.ReadMemStats(&after)
	return after.TotalAlloc - before.TotalAlloc
}

// The work of one decision is bounded, whatever the line: each of these fits
// the API's 16 KiB command line, and allocated from 1 GB to 1 TB when only an
// expansion and the nesting were bounded. What is past the bound is not known.
func TestWorkIsBounded(t *testing.T) {
	forbid := Rules{Allow: []string{"*"}, Forbid: []string{"rm"}, Unlisted: Ask}
	ask := Rules{Allow: []string{"*"}, Ask: []string{"git push"}, Unlisted: Ask}
	const limit = 512 << 20
	for _, tc := range []struct {
		name  string
		rules Rules
		line  string
		want  Decision
	}{
		{"many expansions in one command", forbid, "echo" + strings.Repeat(" {1..16384}", 1488), Allow},
		{"an expansion in each command", forbid, strings.Repeat("echo {1..16384};", 1000), Allow},
		{"many expansions in one word", forbid, "echo " + strings.Repeat("{1..9}", 2700), Allow},
		{"braces that expand to nothing", forbid, "echo " + strings.Repeat("{", 8000) + "x" + strings.Repeat("}", 8000), Allow},
		{"expansions as the name", forbid, strings.Repeat("{1..9}", 2700) + " x", Refuse},
		{"eval of eval", ask, strings.Repeat("eval ", 300) + "y", Ask},
		{"eval of comments", forbid, strings.Repeat(`eval \\# `, 500), Refuse},
		{"xargs of xargs", forbid, "a" + strings.Repeat(" xargs b", 22), Refuse},
		{"a long argument after xargs of xargs", ask, "a" + strings.Repeat(" xargs b", 14) + " '" + strings.Repeat("c", 15000) + ";'", Ask},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var dec Decision
			n := allocated(func() { dec, _ = classify(tc.rules, tc.line) })
			if dec != tc.want {
				t.Errorf("decided %v; want %v", dec, tc.want)
			}
			if n > limit {
				t.Errorf("allocated %d MiB; want at most %d", n>>20, limit>>20)
			}
		})
	}
}

// Once a walk's work is spent, the commands after it are not read, so the line
// is never allowed: not even when a probe, which alone never holds a line
// under these rules, spent it. Nor does such a line suggest a rule.
func TestSpentWorkNeverAllows(t *testing.T) {
	spent := "a" + strings.Repeat(" xargs b", 22)
	narrow := Rules{Allow: []string{"a"}, Unlisted: Ask}
	if dec, _ := classify(narrow, "a xargs b; a"); dec != Allow {
		t.Errorf("a short line decided %v; want Allow", dec)
	}
	if dec, _ := classify(narrow, spent+"; curl x"); dec != Ask {
		t.Errorf("an unlisted command after spent work decided %v; want Ask", dec)
	}
	narrow.Unlisted = Refuse
	if dec, _ := classify(narrow, spent+"; curl x"); dec != Refuse {
		t.Errorf("a command refused as unlisted after spent work decided %v; want Refuse", dec)
	}
	if parsedThrough(spent) {
		t.Error("a line not read to its end counts as parsed")
	}
}

// Once a walk's brace expansion is spent, an expansion is any words: held or
// refused in a place a rule compares, and nothing to the argument of a program
// that runs none (ls). TestUnreadBracesAreProbed has the programs that may.
func TestSpentBracesAreUnknownWords(t *testing.T) {
	spent := "echo" + strings.Repeat(" {1..16384}", 10) + "; "
	forbid := Rules{Allow: []string{"*"}, Forbid: []string{"rm -rf"}, Unlisted: Ask}
	narrow := Rules{Allow: []string{"echo", "git status"}, Unlisted: Ask}
	many := "{1..16384}" // costs more than is left
	for _, tc := range []struct {
		rules Rules
		line  string
		want  Decision
	}{
		{forbid, "rm {-rf,x}" + many, Refuse},
		{forbid, "rm " + many + " -rf", Refuse},
		{forbid, many + "{rm,-rf} x", Refuse},
		{forbid, "ls " + many, Allow},
		{narrow, "git status " + many, Allow},
		{narrow, "git {status,x}" + many, Ask},
	} {
		if dec, _ := classify(tc.rules, spent+tc.line); dec != tc.want {
			t.Errorf("after spent braces, %q decided %v; want %v", tc.line, dec, tc.want)
		}
	}
}

// A brace expansion the guard did not make is written in the line, and a
// program that runs its arguments may run it: it is probed as any command,
// as an argument the guard reads would be. A value known only at run time
// is still not probed.
func TestUnreadBracesAreProbed(t *testing.T) {
	spent := "echo" + strings.Repeat(" {1..16384}", 10) + "; "
	forbid := Rules{Allow: []string{"*"}, Forbid: []string{"rm"}, Unlisted: Ask}
	ask := Rules{Allow: []string{"*"}, Ask: []string{"git push"}, Unlisted: Ask}
	for _, tc := range []struct {
		rules Rules
		line  string
		want  Decision
	}{
		{forbid, spent + "ssh host {'rm -rf /',x}", Refuse},
		{ask, spent + "ssh host {'git push',x}", Ask},
		{forbid, spent + "su -c {'rm -rf /',x}", Refuse},
		{forbid, spent + "mytool --exec={rm,x}", Refuse},
		{forbid, spent + "git log {--exec=rm,x}", Refuse},
		{forbid, spent + "git -c {core.pager=rm,x} log", Refuse},
		{forbid, spent + "git log --grep {a,--exec=rm}", Refuse},
		{forbid, spent + "git commit -m {a,'rm -rf /'}", Refuse},
		{forbid, spent + "ls {'rm -rf /',x}", Allow}, // ls runs none of its arguments
		{forbid, "ssh host $X", Allow},
	} {
		if dec, _ := classify(tc.rules, tc.line); dec != tc.want {
			t.Errorf("%q decided %v; want %v", strings.TrimPrefix(tc.line, spent), dec, tc.want)
		}
	}
}

// The bounds leave room for long lines of ordinary commands.
func TestLongLinesAreReadWhole(t *testing.T) {
	r := Rules{Allow: []string{"*"}, Forbid: []string{"rm"}, Unlisted: Ask}
	for name, line := range map[string]string{
		"a long script":        strings.Repeat("go test ./gateway/... -run 'TestA|TestB' && mkdir -p out/{a,b,c}\n", 5000),
		"many arguments":       strings.Repeat("git add"+strings.Repeat(" a", 1000)+"\n", 8),
		"many options":         "cc" + strings.Repeat(" -Ia=b", 1000),
		"a long here-document": "cat > f <<'EOF'\n" + strings.Repeat("eval {1..9} $X\n", 50000) + "EOF\n",
		// Reading a run of [ is one pass: in a pass for each [, this would
		// not end before the test binary's -timeout.
		"a run of brackets": "echo " + strings.Repeat("[", 4<<20),
	} {
		if dec, rule := classify(r, line); dec != Allow {
			t.Errorf("%s decided %v (%q); want Allow", name, dec, rule)
		}
		if dec, _ := classify(r, line+"\nrm x"); dec != Refuse {
			t.Errorf("%s, then rm, decided %v; want Refuse", name, dec)
		}
	}
}
