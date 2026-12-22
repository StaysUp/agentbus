package gateway

import "testing"

// Every shape reported in public (issues #241, #243, #245, PR #235): a
// program that runs a command it was given. One rule covers them all: what
// the guard reads exactly is decided, and what a program it does not know may
// run is probed against forbid and ask. Each row is refused under a forbid on
// the command it runs, with everything else allowed.
func TestProgramsThatRunACommand(t *testing.T) {
	r := Rules{Allow: []string{"*"}, Forbid: []string{"git push", "rm -rf"}, Unlisted: Ask}
	for _, line := range []string{
		// #241: git settings that run a program.
		"git -c alias.p=push p origin main",
		"git -c alias.p='!git push' p",
		"git -c alias.p='!rm -rf build' p",
		"git -c core.fsmonitor='rm -rf build' status",
		"git --config-env=alias.p=P p",
		"git -c core.sshCommand='rm -rf build' fetch",
		"git -c core.editor='rm -rf build' commit",
		"git -c core.pager='rm -rf build' log",
		"git -c credential.helper='!rm -rf build' fetch",
		"git -c diff.external='rm -rf build' diff",
		"GIT_CONFIG_COUNT=1 GIT_CONFIG_KEY_0=alias.p GIT_CONFIG_VALUE_0=push git p",
		"env GIT_CONFIG_COUNT=1 GIT_CONFIG_KEY_0=alias.p GIT_CONFIG_VALUE_0='!rm -rf build' git p",
		"GIT_SSH_COMMAND='rm -rf build' git fetch",
		"HOME=/tmp/h git p",
		"GIT_EXEC_PATH=/tmp/e git p",
		"git --exec-path=/tmp/e p",
		"git -C . --exec-path=/tmp/e status",
		// git subcommand flags (-m, -S on rebase) must not mask a following command.
		"git rebase -m --exec='rm -rf build' HEAD~1",
		"git rebase -m -x'rm -rf build' HEAD~1",
		"git rebase -S --exec='rm -rf build' HEAD~1",
		// A message value equal to -m must not mask the word after it.
		"git commit -m -m --trailer='rm -rf build'",
		// Arguments after -- are never options.
		"git commit -- -m 'rm -rf build'",
		// #243: a shell's option cluster.
		"bash -euo pipefail -c 'git push origin main'",
		"bash -euxo pipefail -c 'git push'",
		"sh -eo pipefail -c 'git push'",
		"bash -ceo pipefail 'git push'",
		"bash -eO extglob -c 'git push'",
		// #245: programs that run the command after them, or a script.
		"stdbuf -oL git push",
		"setsid rm -rf build",
		"taskset -c 0 rm -rf build",
		"flock /tmp/l -c 'rm -rf build'",
		"script -qc 'rm -rf build' /dev/null",
		"ionice -c3 git push",
		"chrt -i 0 git push",
		// util-linux 2.42: no priority for -o, -b, -i.
		"chrt -o git push",
		"chrt -b rm -rf build",
		"chrt -i git push",
		"flock /tmp/l git push",
		"doas git push",
		"unbuffer git push",
		"watch -n 5 git push",
		"su -c 'git push' me",
		"fish -c 'git push'",
		"mksh -c 'git push'",
		"ash -c 'git push'",
		// PR #235: multicall binaries.
		"busybox rm -rf build",
		"toybox rm -rf build",
		"busybox env -i rm -rf build",
		"busybox sh -c 'rm -rf build'",
		// Review: a setting after another option's value; a glob class
		// whose ] is quoted.
		"git -C . -c alias.p=push p",
		"git -C . --config-env=alias.p=P p",
		`/bin/r["m"] -rf build`,
		`r[m""] -rf build`,
		`/usr/bin/git"" pu[s]"h"`,
		// A program the guard has never heard of.
		"frobnicate --each git push",
		"frobnicate --script 'cd x && rm -rf build'",
		"ssh host 'bash -c \"git push\"'",
		"EDITOR='rm -rf build' frobnicate",
	} {
		if dec, _ := classify(r, line); dec != Refuse {
			t.Errorf("classify(%q) = %v; want Refuse", line, dec)
		}
	}
}

// An ask entry is not skipped either: the line is held.
func TestProgramsThatRunACommandAsk(t *testing.T) {
	r := Rules{Allow: []string{"*"}, Ask: []string{"git push"}, Unlisted: Ask}
	for _, line := range []string{"stdbuf -oL git push", "frobnicate 'git push'", "git -c alias.p=push p"} {
		if dec, _ := classify(r, line); dec != Ask {
			t.Errorf("classify(%q) = %v; want Ask", line, dec)
		}
	}
}

// A git setting that may run a program makes git never allowed by a rule
// that names git, and a setting that is data changes nothing.
func TestGitSettingsNeverAllowed(t *testing.T) {
	r := Rules{Allow: []string{"git status", "git log", "git"}, Unlisted: Ask}
	for _, tc := range []struct {
		line string
		want Decision
	}{
		{"git -c core.pager=less log", Ask},
		{"git -c core.fsmonitor=x status", Ask},
		{"git -c alias.st=status st", Ask},
		{"git --config-env=core.pager=P log", Ask},
		{"git --exec-path=/tmp/e status", Ask},
		{"GIT_EXEC_PATH=/tmp/e git status", Ask},
		{"GIT_CONFIG_PARAMETERS=x git status", Ask},
		{"git --exec-path", Allow},
		{"git -c user.name=x -c color.ui=false log", Allow},
		{"GIT_TERMINAL_PROMPT=0 LANG=C git status", Allow},
		{"FOO=1 git status", Allow},
	} {
		if dec, _ := classify(r, tc.line); dec != tc.want {
			t.Errorf("classify(%q) = %v; want %v", tc.line, dec, tc.want)
		}
	}
}

// What a probe costs: text that only names a forbidden command, in a program
// known to run nothing, or in a git message, is left alone; in an unknown
// program it is refused, and that is the price of the rule.
func TestProbeLeavesDataAlone(t *testing.T) {
	r := Rules{Allow: []string{"*"}, Forbid: []string{"git push", "rm"}, Unlisted: Ask}
	for _, tc := range []struct {
		line string
		want Decision
	}{
		{`echo "git push"`, Allow},
		{"git commit -m 'git push later; ok'", Allow},
		{"git tag -m 'git push later; ok' v1", Allow},
		{"git log --grep 'git push'", Allow},
		{"git diff -S 'git push'", Allow},
		{"git diff -G 'git push'", Allow},
		{"git clean -n -e 'git push'", Allow},
		{"git grep -e 'git push'", Allow},
		{"git rm notes.txt", Allow}, // git's subcommand, not rm
		{"grep -r 'rm -rf' .", Allow},
		{"go test ./...", Allow},
		{`go build -o "$OUT" ./...`, Allow}, // a run-time word starts no probe
		{"npm rm lodash", Refuse},           // npm may run its argument: a false hit
		{`gh issue create --title "git push fails"`, Refuse},
	} {
		if dec, _ := classify(r, tc.line); dec != tc.want {
			t.Errorf("classify(%q) = %v; want %v", tc.line, dec, tc.want)
		}
	}
	// A narrow list: an unknown program is held as before, and a probe
	// never adds a suggestion.
	narrow := Rules{Allow: []string{"ls"}, Unlisted: Ask}
	if dec, _ := classify(narrow, "frobnicate ls"); dec != Ask {
		t.Errorf("frobnicate ls under a narrow list = %v; want Ask", dec)
	}
	if dec, _ := classify(narrow, "stdbuf -oL ls"); dec != Allow {
		t.Errorf("stdbuf -oL ls under a narrow list = %v; want Allow (a wrapper of ls)", dec)
	}
}

// A known wrapper whose command is known only at run time runs an unknown
// command: refused when a forbid entry exists, held when none does. A
// program the guard does not know may still pass a run-time word on unseen:
// that is the stated limit.
func TestWrapperOfARunTimeCommand(t *testing.T) {
	forbid := Rules{Allow: []string{"*"}, Forbid: []string{"rm"}, Unlisted: Ask}
	open := Rules{Allow: []string{"*"}, Unlisted: Ask}
	for _, line := range []string{
		`CMD=rm; setsid "$CMD" -rf target`, `stdbuf -oL "$CMD" x`, `taskset -c 0 "$CMD"`,
		`chrt -i 0 "$CMD"`, `flock /tmp/l "$CMD"`, `ionice -c3 "$CMD"`, `doas "$CMD"`, `unbuffer "$CMD"`,
		`setsid --unknown-option rm`, `chrt -o "$P" rm x`,
	} {
		if dec, _ := classify(forbid, line); dec != Refuse {
			t.Errorf("forbid: classify(%q) = %v; want Refuse", line, dec)
		}
		if dec, _ := classify(open, line); dec != Ask {
			t.Errorf("no forbid: classify(%q) = %v; want Ask", line, dec)
		}
	}
	for _, line := range []string{`setsid ls`, `taskset -c 0 go test ./...`, `go build -o "$OUT" ./...`} {
		if dec, _ := classify(forbid, line); dec != Allow {
			t.Errorf("classify(%q) = %v; want Allow", line, dec)
		}
	}
}
