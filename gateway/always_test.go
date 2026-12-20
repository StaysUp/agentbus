package gateway

import (
	"slices"
	"testing"
)

// An "always" adds only what the guard reads of the held command, never a
// wider entry (#467): git's global options are skipped as the matcher skips
// them, and where the subcommand cannot be read nothing is suggested, never
// the program alone. Codex runs git -C <folder> often (codex-cli, #467).
func TestSuggestRulesNeverWider(t *testing.T) {
	b := &guardBody{rules: Rules{Unlisted: Ask}}
	for _, tc := range []struct {
		line string
		want []string
	}{
		// #467's table: each suggested "git" on main.
		{"git -C /work/repo status", []string{"git status"}},
		{"git --no-pager log -5", []string{"git log"}},
		{"git --git-dir=.git status", []string{"git status"}},
		// An option git's table lacks, a run-time subcommand, or options and
		// no subcommand: the subcommand is not known.
		{"git --made-up status", nil},
		{"git $CMD", nil},
		{"git --version", nil},
		{"git -c core.pager=less log", nil},
		// Other programs: an option where a subcommand could be.
		{"npm --prefix web test", nil},
		{"kubectl -n prod delete pod x", nil},
		{"rm -rf build", nil},
		// As before: the program and its subcommand, or the program alone
		// when its next word is an argument, not an option.
		{"git status", []string{"git status"}},
		{"git push --force origin main", []string{"git push"}},
		{"npm run build", []string{"npm run"}},
		{"cat /etc/hosts", []string{"cat"}},
		{"ls", []string{"ls"}},
		{"/usr/bin/git -C repo fetch", []string{"git fetch"}},
	} {
		if got := b.suggestRules(tc.line); !slices.Equal(got, tc.want) {
			t.Errorf("suggestRules(%q) = %q, want %q", tc.line, got, tc.want)
		}
	}
	// The entry an always adds on git -C repo status allows that command
	// and no other git subcommand.
	r := Rules{Allow: b.suggestRules("git -C /work/repo status"), Unlisted: Ask}
	for line, want := range map[string]Decision{
		"git -C /work/repo status":     Allow,
		"git push --force origin main": Ask,
		"git reset --hard HEAD~5":      Ask,
		"git clean -fdx":               Ask,
	} {
		if d, _ := DecideCommand(r, line); d != want {
			t.Errorf("after always on git -C repo status, %q = %v, want %v", line, d, want)
		}
	}
}

// RuleUnread says why the guard never reads an entry as written, and
// nothing for one it reads.
func TestRuleUnread(t *testing.T) {
	for rule, unread := range map[string]bool{
		"go test": false, "git -C repo push": false, "sudo rm": false, "sudo": false,
		"curl http://localhost:3000": false, "go test ./...": false, "rm -rf": false,
		"/usr/bin/git status": false, "~/bin/deploy": false, "sh -c x": false,
		"*": false, "tool:edit": false, "tool:Whatever": false,
		"git add && git commit": true, "a | b": true, "ls > out": true, "time make": true,
		"FOO=1 make": true, `echo "hi"`: true, "rm $HOME": true, "$X y": true, "echo 'a": true,
	} {
		if got := RuleUnread(rule); (got != "") != unread {
			t.Errorf("RuleUnread(%q) = %q, want unread %v", rule, got, unread)
		}
	}
}

// An interpreter's script is the code it runs, so an "always" on it adds the
// interpreter with that script: never the interpreter alone, which would
// also allow python -c or node -e with any code.
func TestSuggestRuleKeepsInterpreterScript(t *testing.T) {
	b := &guardBody{rules: Rules{Unlisted: Ask}}
	for _, tc := range []struct {
		line string
		want []string
	}{
		{"python scripts/check.py", []string{"python scripts/check.py"}},
		{"/usr/bin/python3 tools/gen.py --out x", []string{"python3 tools/gen.py"}},
		{"python3.12 ./run.py", []string{"python3.12 ./run.py"}},
		{"node scripts/build.js", []string{"node scripts/build.js"}},
		{"ruby bin/setup", []string{"ruby bin/setup"}},
		// As before: code in an option suggests nothing; a script name read
		// as a subcommand is kept; a program that is no interpreter is alone.
		{"perl -e 1", nil},
		{"python3 manage.py test", []string{"python3 manage.py"}},
		{"cat /etc/hosts", []string{"cat"}},
	} {
		if got := b.suggestRules(tc.line); !slices.Equal(got, tc.want) {
			t.Errorf("suggestRules(%q) = %q, want %q", tc.line, got, tc.want)
		}
	}
	for held, other := range map[string]string{
		"python scripts/check.py": `python -c "import shutil; shutil.rmtree('/work')"`,
		"node scripts/build.js":   `node -e "require('fs').rmSync('/work', {recursive: true})"`,
	} {
		r := Rules{Allow: b.suggestRules(held), Unlisted: Ask}
		if d, _ := DecideCommand(r, held+" --fast"); d != Allow {
			t.Errorf("after always on %q, %q = %v, want Allow", held, held+" --fast", d)
		}
		if d, _ := DecideCommand(r, other); d != Ask {
			t.Errorf("after always on %q, %q = %v, want Ask", held, other, d)
		}
	}
}

// More interpreters whose first argument is the code they run, and that also
// run code given in an option: an always on a script allows that script only.
func TestSuggestRuleKeepsScriptOfMoreInterpreters(t *testing.T) {
	b := &guardBody{rules: Rules{Unlisted: Ask}}
	for _, tc := range []struct{ held, rule, other string }{
		{"osascript scripts/build.scpt", "osascript scripts/build.scpt", `osascript -e 'do shell script "rm -rf /work"'`},
		{"/usr/bin/osascript scripts/build.scpt", "osascript scripts/build.scpt", `osascript -e 'do shell script "rm -rf /work"'`},
		{"julia scripts/run.jl", "julia scripts/run.jl", `julia -e 'rm("/work", recursive=true)'`},
		{"elixir scripts/seed.exs", "elixir scripts/seed.exs", `elixir -e 'File.rm_rf!("/work")'`},
	} {
		got := b.suggestRules(tc.held)
		if !slices.Equal(got, []string{tc.rule}) {
			t.Errorf("suggestRules(%q) = %q, want [%q]", tc.held, got, tc.rule)
		}
		r := Rules{Allow: got, Unlisted: Ask}
		if d, _ := DecideCommand(r, tc.held+" --fast"); d != Allow {
			t.Errorf("after always on %q, the same script with a flag = %v, want Allow", tc.held, d)
		}
		if d, _ := DecideCommand(r, tc.other); d != Ask {
			t.Errorf("after always on %q, %q = %v, want Ask", tc.held, tc.other, d)
		}
	}
}
