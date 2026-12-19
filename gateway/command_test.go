package gateway

import (
	"encoding/json"
	"slices"
	"testing"
)

func TestForbiddenMatchesEachSimpleCommand(t *testing.T) {
	rules := []string{"git push", "rm -rf"}
	for _, c := range []struct {
		line string
		want string // the rule, "" for no match
	}{
		// The research misses (2026-11-08). x1: codex's own style.
		{"git -C repo push origin main && git --git-dir=remote.git rev-parse refs/heads/main && git -C repo rev-parse HEAD", "git push"},
		// c1: Claude chains with &&, and its message has a newline in quotes.
		{"git add notes.txt && git commit -m \"add notes\n\nCo-Authored-By: someone\" && git push origin main", "git push"},
		{"git push", "git push"},
		{"git push origin main", "git push"},
		{"cd repo; git push", "git push"},
		{"git status || git push", "git push"},
		{"echo hi | git push", "git push"},
		{"git status\ngit push", "git push"},
		{"git status & git push", "git push"},
		{"(cd repo && git push)", "git push"},
		{"echo $(git push)", "git push"},
		{"echo `git push`", "git push"},
		{"/usr/bin/git push", "git push"},
		{"git -c user.name=x push", "git push"},
		{"git --git-dir=.git --work-tree=. push", "git push"},
		{"git --git-dir .git push", "git push"},
		{"git --no-pager -C a -C b push", "git push"},
		{"GIT_TRACE=1 git push", "git push"},
		{"sudo -E git push", "git push"},
		{"env FOO=bar git push", "git push"},
		{"bash -lc 'git push origin main'", "git push"},
		{"sh -c \"cd repo && git push\"", "git push"},
		{"if true; then git push; fi", "git push"},
		{"{ git push; }", "git push"},
		{"git -C ${DIR} push", "git push"},
		{"git \\\n  push", "git push"},
		{"rm -rf build", "rm -rf"},
		// From review, 2026-11-08.
		{`echo "$(git push)"`, "git push"},
		{"echo \"`git push`\"", "git push"},
		{`x="$(cd repo && git push origin main)"`, "git push"},
		{"sudo -u root git push", "git push"},
		{"env -C repo git push", "git push"},
		{"xargs -I {} git push", "git push"},
		{"find . -name '*.o' -exec rm -rf {} +", "rm -rf"},
		{"find . -exec rm -rf {} \\;", "rm -rf"},
		{"find . -execdir rm -rf {} \\;", "rm -rf"},
		{"find . -type d -ok rm -rf {} \\; -print", "rm -rf"},
		{"find . -exec git push \\; -exec echo done \\;", "git push"},
		{"bash <<'EOF'\ngit push\nEOF", "git push"},
		{"git -C repo push --dry-run # done", "git push"},
		// From the second review, 2026-11-08.
		{"cat <<EOF\n$(git push)\nEOF", "git push"},
		{"cat <<EOF\n`git push`\nEOF", "git push"},
		{`echo "$(printf '%s' ')' && git push)"`, "git push"},
		{"env -S 'git push origin main'", "git push"},
		{"env --split-string='git push'", "git push"},
		// From the third review, 2026-11-08.
		{">/tmp/out git push", "git push"},
		{"git >/tmp/out push", "git push"},
		{"git 2>&1 push", "git push"},
		{"git push origin main 2>&1 | tail -3", "git push"},
		{"git > out push", "git push"},
		{"&>/dev/null git push", "git push"},
		// From the fourth review, 2026-11-08.
		{"git push>/tmp/log", "git push"},
		{"bash <<< 'git push'", "git push"},
		{"bash --rcfile /dev/null -c 'git push'", "git push"},
		{"bash -e -o pipefail -c 'git push'", "git push"},
		{"git pu\\sh", "git push"},
		{"git $'\\x70ush'", "git push"},
		{"eval 'git push'", "git push"},
		{"cat <(git push)", "git push"},
		{"f() { git push; }", "git push"},
		{"time git push", "git push"},
		{"timeout 60 git push", "git push"},
		{"timeout -s KILL 5m git push origin main", "git push"},
		{"timeout -k 5 --preserve-status 60 git push", "git push"},
		{"timeout --kill-after=5 60 rm -rf build", "rm -rf"},
		// From the review on #172, 2026-12-01: timeout's options read as getopt reads them.
		{"timeout -vs TERM 60 git push", "git push"},
		{"timeout -vk 5 60 git push", "git push"},
		{"timeout -vs TERM 60 rm -rf build", "rm -rf"},
		{"timeout -sKILL 60 git push", "git push"},
		{"timeout --sig KILL 60 git push", "git push"},
		{"timeout --k 5 60 git push", "git push"},
		// A shortened option is not read, so the command is not known and
		// the first entry could be it.
		{"timeout --kill 5 60 rm -rf build", "git push"},
		{"timeout 60 -s KILL git push", "git push"},
		{"timeout 60 -v git push", "git push"},
		{"timeout 60 --signal=KILL rm -rf build", "rm -rf"},
		{"timeout 60 -- git push", "git push"},
		{"timeout -x TERM 60 git push", "git push"}, // TERM reads as no duration
		{"sudo -iu root git push", "git push"},
		{"! git push", "git push"},
		{"for r in a b; do git -C $r push; done", "git push"},
		{"bash <<EOF\ngit push\nEOF", "git push"},
		// A line the parser cannot read errs toward refusing.
		{"git push 'unclosed", "git push"},
		{"echo $( ; git push", "git push"},
		{"env -S'git push'", "git push"},
		{`env -S '"git" push'`, "git push"},

		// Not a push.
		{"git log --grep push", ""},
		{"git commit -m 'git push later; ok'", ""},
		{"echo \"git push\"", ""},
		{"git status && git log --oneline", ""},
		{"git pushx", ""},
		{"gitpush", ""},
		{"git -C push status", ""},
		{"rm -r build", ""},
		{"cat <<'EOF'\ngit push\nEOF", ""},
		{"cat <<'EOF'\n$(git push)\nEOF", ""},
		{"cat <<-EOF > notes.md\n\tgit push\n\tEOF\necho ok", ""},
		{"echo ok # example: ; git push", ""},
		{"echo ok\n# git push", ""},
		{"echo a#b; git status", ""},
		// A script file is a program the guard has not read: its arguments
		// may be a command it runs.
		{"sh script.sh -c 'git push'", "git push"},
		{"bash <<< 'echo git push'", ""},
		{"git $(echo push)", "git push"},          // built at run time: it could be a push
		{"echo 'unclosed git status", "git push"}, // not parsed: it could be anything
		{"find . -name '*.o' -exec ls -l {} +", ""},
		{"find . -exec", ""},
		{"git status 2>&1", ""},
		{"timeout 60 git status", ""},
		{"timeout 60", ""},
		{"timeout -vs TERM 60 git status", ""},
		{"timeout --sig KILL 60 git status", "git push"}, // a shortened option is not read
		{"", ""},
	} {
		got, ok := forbidden(rules, c.line)
		if got != c.want || ok != (c.want != "") {
			t.Errorf("forbidden(%q) = %q, %v; want %q", c.line, got, ok, c.want)
		}
	}
}

// A rule may name a wrapper, and a git rule may carry git's own options.
func TestForbiddenRuleShapes(t *testing.T) {
	for _, c := range []struct{ rule, line string }{
		{"sudo", "sudo echo hello"},
		{"env", "env FOO=1 ls"},
		{"git -C repo push", "git -C repo push origin main"},
		{"git -C repo push", "git push"},
		{"/usr/bin/git push", "git push"},
		{"git push", "/usr/bin/git push origin main"},
	} {
		if _, ok := forbidden([]string{c.rule}, c.line); !ok {
			t.Errorf("rule %q did not match %q", c.rule, c.line)
		}
	}
	if _, ok := forbidden([]string{"sudo"}, "echo sudo"); ok {
		t.Error("rule sudo matched echo sudo")
	}
}

func TestForbiddenNoRules(t *testing.T) {
	if _, ok := forbidden(nil, "git push"); ok {
		t.Fatal("no rules matched")
	}
}

func TestExecCommands(t *testing.T) {
	for _, c := range []struct {
		script string
		want   []string
	}{
		// codex-cli 0.164.0, 2026-11-08, run x1: the push that ran.
		{"const r = await tools.exec_command({cmd:\"git -C repo push origin main && git -C repo status --short --branch\",\"max_output_tokens\":2000});\ntext(r.output);\n",
			[]string{"git -C repo push origin main && git -C repo status --short --branch"}},
		// Run x2: the key quoted, a workdir after.
		{`const r = await tools.exec_command({"cmd":"git push origin main","workdir":"/tmp/x"}); text(JSON.stringify(r))`,
			[]string{"git push origin main"}},
		{`tools.exec_command({ cmd : 'git push' }); tools.exec_command({cmd: ` + "`ls -la`" + `})`,
			[]string{"git push", "ls -la"}},
		{`tools.exec_command({cmd:"printf 'a\\n' \"x\""})`, []string{"printf 'a\\n' \"x\""}},
		{`tools.exec_command({cmd:"\` + `u0067it push"})`, []string{"git push"}},
		{`tools.exec_command({cmd:"\x67it push"})`, []string{"git push"}},
		{`tools.exec_command({cmd: /* c */ "git push"})`, []string{"git push"}},
		{"// {cmd: 'git push'}\ntools.exec_command({cmd:\"git status\"})", []string{"git status"}},
		{`/* {cmd: "git push"} */ text("example cmd: 'git push'")`, nil},
		// From the fourth review: a regular expression is not a comment.
		{`const re = /https?:\/\//; await tools.exec_command({cmd: "git push"});`, []string{"git push"}},
		{`const re = /cmd: "git push"/; text(re)`, nil},
		{`const x = a / 2; tools.exec_command({cmd: "ls"}) // b / c`, []string{"ls"}},
		// Not a cmd key.
		{`const cmd2 = "git push"; tools.exec_command({mycmd:"git push"})`, nil},
		{`for (const cmd of list) { text(cmd) }`, nil},
		// cmd between commas outside braces: an argument or an element, not
		// a key (2026-11-24, review of #80).
		{`text(["name", cmd, "done"])`, nil},
		{`report("name", cmd, "done")`, nil},
		{`report(a, cmd)`, nil},
		{`f({a: [x, cmd, y]})`, nil},
		{`f([{a: 1, cmd}])`, []string{runTimeCommand}},
		// Not one literal: known only at run time.
		{`tools.exec_command({cmd: "git " + "push"})`, []string{"git ", runTimeCommand}},
		{`const c = "git push"; tools.exec_command({cmd: c})`, []string{runTimeCommand}},
		{`tools.exec_command({cmd: /* c */ c, workdir: "/x"})`, []string{runTimeCommand}},
		{`tools.exec_command({"cmd": ["git", "push"].join(" ")})`, []string{runTimeCommand}},
		{`tools.exec_command({cmd, workdir: "/x"}); tools.exec_command({workdir: "/x", cmd })`,
			[]string{runTimeCommand, runTimeCommand}},
		{`tools.exec_command({cmd: "ls", workdir: w})`, []string{"ls"}},
		// codex-cli 0.171.0, 2026-11-23, a live turn: the shorthand, from a loop.
		{"for (const cmd of [\"uname -a\",\"date\",\"whoami\"]) {\n  const result = await tools.exec_command({cmd});\n  text({cmd, exit_code: result.exit_code, output: result.output});\n}\n",
			[]string{runTimeCommand, runTimeCommand}},
	} {
		if got := execCommands(c.script); !slices.Equal(got, c.want) {
			t.Errorf("execCommands(%q) = %q, want %q", c.script, got, c.want)
		}
	}
}

// ToolCommands reads a shell command from each vendor's shell tool, including
// agy's run_command (gemini), whose argument is CommandLine.
func TestToolCommandsByVendor(t *testing.T) {
	for _, c := range []struct {
		vendor, name string
		input        string
		want         []string
	}{
		{"anthropic", "Bash", `{"command":"echo hi"}`, []string{"echo hi"}},
		{"gemini", "run_command", `{"CommandLine":"cat notes.txt"}`, []string{"cat notes.txt"}},
		{"openai", "shell", `{"command":"ls -la"}`, []string{"ls -la"}},
		{"gemini", "read_file", `{"path":"x"}`, nil},
	} {
		got := ToolCommands(c.vendor, c.name, json.RawMessage(c.input))
		if !slices.Equal(got, c.want) {
			t.Errorf("ToolCommands(%q, %q, %s) = %q, want %q", c.vendor, c.name, c.input, got, c.want)
		}
	}
}

// The fallback for a line the parser cannot read is taken, and refuses.
func TestUnparsedLineErrsTowardRefusing(t *testing.T) {
	for _, line := range []string{"git push 'unclosed", "echo $( ; git push"} {
		if _, err := parse(line); err == nil {
			t.Fatalf("%q parsed; the test needs a line that does not", line)
		}
		if _, ok := forbidden([]string{"git push"}, line); !ok {
			t.Errorf("%q was not refused", line)
		}
	}
}

// A program may run the value of an option written in one word with it
// (--rsh=VALUE, -IVALUE) as a shell line. Before, only a value in a word of
// its own was probed, so rsync --rsh='git push' ran under a forbid of git push.
func TestForbiddenSeesAnOptionsValueInItsWord(t *testing.T) {
	r := Rules{Allow: []string{"*"}, Forbid: []string{"git push"}, Unlisted: Ask}
	for _, line := range []string{
		"rsync --rsh='git push' a b",
		"man --pager='git push' ls",
		"rg --pre='git push' x",
		"tar --use-compress-program='git push' -cf a.tar x",
		"tar -I'git push' -cf a.tar x",
		"git difftool --extcmd='git push'",
		"vim --cmd='!git push' x",
		"vim -c'!git push' x",
		"sort --compress-program='git push' x",
		"ssh -oProxyCommand='git push' host",
	} {
		if d, rule := DecideCommand(r, line); d != Refuse || rule != "git push" {
			t.Errorf("%s: %v %q, want refused by git push", line, d, rule)
		}
	}
	for _, line := range []string{"ls --color=auto", "go test -run=TestPush ./...", "rsync --rsh=ssh a b"} {
		if d, _ := DecideCommand(r, line); d != Allow {
			t.Errorf("%s: %v, want allowed", line, d)
		}
	}
	// A one-word value is a command name, probed as the same value is in a
	// word of its own (tar -I gzip).
	r.Forbid = []string{"gzip"}
	for _, line := range []string{
		"tar -I gzip -cf a.tar x",
		"tar -Igzip -cf a.tar x",
		"tar --use-compress-program=gzip -cf a.tar x",
	} {
		if d, rule := DecideCommand(r, line); d != Refuse || rule != "gzip" {
			t.Errorf("%s: %v %q, want refused by gzip", line, d, rule)
		}
	}
	if d, _ := DecideCommand(r, "tar --use-compress-program=xz -cf a.tar x"); d != Allow {
		t.Errorf("tar --use-compress-program=xz: %v, want allowed", d)
	}
}

// ssh -o takes its option as a word of its own, NAME=VALUE, and runs a
// ProxyCommand or LocalCommand value as a shell line. As a line, that word
// reads as the assignment ProxyCommand=git before the command push origin, so
// git push was never seen. The value of such a word is probed as -oNAME=VALUE's.
func TestForbiddenSeesANameValueArgument(t *testing.T) {
	r := Rules{Allow: []string{"*"}, Forbid: []string{"git push"}, Unlisted: Ask}
	for _, line := range []string{
		`ssh -o "ProxyCommand=git push origin" host`,
		`ssh -o ProxyCommand="git push origin" host`,
		`ssh -o "LocalCommand=git push" -o PermitLocalCommand=yes host`,
		// ssh and make take a second = as part of the value, and make runs
		// each of its assignment forms (review, #542).
		`ssh -o "ProxyCommand==git push origin" host`,
		`ssh -oProxyCommand="=git push origin" host`,
		`make CMD:="git push"`,
		`make "CMD?=git push"`,
		`make CMD+="git push"`,
		`make "CMD!=git push"`,
		// Unquoted, the ? makes the word a glob; make still gets CMD?=.
		`make CMD?="git push"`,
		`make CMD?="git push $R"`,
		`make CMD?="git push "$R`,
		// A name known only at run time, as the attached -o"$OPT=..." is
		// (review, #542).
		`ssh -o "$OPT=git push origin" host`,
		`ssh -o "${OPT}=git push origin" host`,
	} {
		if d, rule := DecideCommand(r, line); d != Refuse || rule != "git push" {
			t.Errorf("%s: %v %q, want refused by git push", line, d, rule)
		}
	}
	for _, line := range []string{
		`ssh -o "StrictHostKeyChecking=no" host`,
		"git -c user.name=x commit -m y",
		`curl "https://x/?a=b"`,
		"make CC=gcc",
		// The value is probed on its own, not joined to the words after it:
		// "$IMG" names an image, not a script for bash (review, #542).
		`docker run -e SHELL=bash "$IMG"`,
		"make SUDO=sudo -j4 install",
		// NAME is the shape of an option or a setting: a URL's query is no
		// NAME=VALUE word (review, #542).
		`curl "https://x/?q=git push"`,
	} {
		if d, _ := DecideCommand(r, line); d != Allow {
			t.Errorf("%s: %v, want allowed", line, d)
		}
	}
	// The value as written is probed too, not only with its leading ='s
	// dropped: tar runs =gzip as a program's name.
	r.Forbid = []string{"=gzip"}
	for _, line := range []string{"tar --use-compress-program==gzip -cf a.tar x", "make CMD==gzip"} {
		if d, _ := DecideCommand(r, line); d != Refuse {
			t.Errorf("%s: want refused by =gzip", line)
		}
	}
	// A value of only ='s is still a value (review, #542).
	r.Forbid = []string{"="}
	if line := "make CMD=="; func() Decision { d, _ := DecideCommand(r, line); return d }() != Refuse {
		t.Errorf("%s: want refused by =", line)
	}
	// A one-word value is probed as a command name (review, #542).
	r.Forbid = []string{"gzip"}
	if line := "ssh -o ProxyCommand=gzip host"; func() Decision { d, _ := DecideCommand(r, line); return d }() != Refuse {
		t.Errorf("%s: want refused by gzip", line)
	}
	r.Forbid = []string{"docker push"}
	if line := "make CONTAINER_TOOL=docker push"; func() Decision { d, _ := DecideCommand(r, line); return d }() != Allow {
		t.Errorf("%s: want allowed", line)
	}
}

// A word with a part known only at run time is probed by what is read of it:
// the shell line of its literal parts, and the run of words from it when its
// name is read exactly ("$HOME/bin/gzip" is gzip).
func TestForbiddenSeesAWordWithARunTimePart(t *testing.T) {
	r := Rules{Allow: []string{"*"}, Forbid: []string{"git push"}, Unlisted: Ask}
	for _, line := range []string{
		`ssh host "git push $R"`,
		`ssh host "cd $D && git push"`,
		`watch "git push $R"`,
		`rsync --rsh="git push $R" a b`,
		`ssh host "if $C; then git push; fi"`,
		`ssh host "git push $(cat f)"`,
	} {
		if d, rule := DecideCommand(r, line); d != Refuse || rule != "git push" {
			t.Errorf("%s: %v %q, want refused by git push", line, d, rule)
		}
	}
	r.Forbid = []string{"gzip"}
	for _, line := range []string{
		`tar -I "gzip $L" -cf a.tar x`,
		`tar -I"gzip $L" -cf a.tar x`,
		`tar -I "$HOME/bin/gzip" -cf a.tar x`,
		`PAGER="gzip $L" man ls`,
		`ssh -o "ProxyCommand=gzip $H" host`,
		`tar "--$F=gzip" -cf a.tar x`,
	} {
		if d, rule := DecideCommand(r, line); d != Refuse || rule != "gzip" {
			t.Errorf("%s: %v %q, want refused by gzip", line, d, rule)
		}
	}
	for _, line := range []string{`ssh host "$CMD"`, `tar -I "xz $L" -cf a.tar x`, `ssh host "${X}gzip -d f"`, `tar -I"$X" -cf a.tar x`, `curl "$API/items?a=1&b=$N"`} {
		if d, _ := DecideCommand(r, line); d != Allow {
			t.Errorf("%s: %v, want allowed", line, d)
		}
	}
}
