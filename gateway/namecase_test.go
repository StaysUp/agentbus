package gateway

import (
	"regexp"
	"strings"
	"testing"
)

// macOS disks are case-insensitive by default, so the shell finds git for
// GIT and rm for RM. A forbid or ask entry must match the program however its
// name is cased.
func TestProgramNameCaseOnACaseInsensitiveDisk(t *testing.T) {
	r := Rules{Allow: []string{"*"}, Forbid: []string{"git push", "rm"}, Ask: []string{"curl"}, Unlisted: Ask}
	for _, tc := range []struct {
		line string
		want Decision
	}{
		{"GIT push origin main", Refuse},
		{"Git push origin main", Refuse},
		{"/usr/bin/GIT push", Refuse},
		{"RM -rf build", Refuse},
		{"CURL https://example.com", Ask},
	} {
		if dec, _ := classify(r, tc.line); dec != tc.want {
			t.Errorf("classify(%q) = %s; want %s", tc.line, decName[dec], decName[tc.want])
		}
	}
}

// A rule that spells git in capitals reads git's options as one spelled in
// lower case does: GIT push forbids git -C . push too.
func TestGitRuleInAnyCaseReadsGitOptions(t *testing.T) {
	r := Rules{Allow: []string{"*"}, Forbid: []string{"GIT push"}, Unlisted: Ask}
	for _, tc := range []struct {
		line string
		want Decision
	}{
		{"git push", Refuse},
		{"git -C . push", Refuse},
		{"GIT -C repo push origin main", Refuse},
		{"git -C . status", Allow},
	} {
		if dec, _ := classify(r, tc.line); dec != tc.want {
			t.Errorf("classify(%q) = %s; want %s", tc.line, decName[dec], decName[tc.want])
		}
	}
}

// An Allow rule that spells git in capitals matches its words as written:
// it reads no git options, so GIT -c alias.deploy=… deploy (which runs the
// alias, not deploy) is held, and so is GIT -C . deploy. git's settings still
// hold GIT, as they hold git.
func TestGitInCapitalsIsReadAsGit(t *testing.T) {
	r := Rules{Allow: []string{"GIT deploy"}, Unlisted: Ask}
	for _, tc := range []struct {
		line string
		want Decision
	}{
		{"GIT deploy", Allow},
		{"GIT -C . deploy", Ask},
		{"GIT -c alias.deploy=!./unapproved deploy", Ask},
		{"GIT_PAGER=./unapproved GIT deploy", Ask},
	} {
		if dec, _ := classify(r, tc.line); dec != tc.want {
			t.Errorf("classify(%q) = %s; want %s", tc.line, decName[dec], decName[tc.want])
		}
	}
}

// On a case-sensitive disk GIT may be another program, so GIT keeps the
// checks any program gets: a run of its words, a message and an environment
// value are probed as commands. git in lower case is git, and skips them.
func TestGitInCapitalsKeepsOtherProgramsChecks(t *testing.T) {
	r := Rules{Allow: []string{"*"}, Forbid: []string{"git push", "rm"}, Unlisted: Ask}
	for _, tc := range []struct {
		line string
		want Decision
	}{
		{"GIT git push", Refuse},
		{"GIT commit -m 'rm -rf build'", Refuse},
		{"GIT_AUTHOR_NAME='rm -rf x' GIT status", Refuse},
		{"FOO='rm -rf x' GIT status", Refuse},
		{"GIT -c core.pager='rm -rf x' log", Refuse},
		{"git git push", Allow},
		{"git commit -m 'rm -rf build'", Allow},
		{"GIT_AUTHOR_NAME='rm -rf x' git status", Allow},
	} {
		if dec, _ := classify(r, tc.line); dec != tc.want {
			t.Errorf("classify(%q) = %s; want %s", tc.line, decName[dec], decName[tc.want])
		}
	}
}

// A program's spelling may add a check, never drop one. GIT is git on a
// case-insensitive disk and may be another program on a case-sensitive one,
// so a line with GIT is decided at least as strictly as the same line read
// both ways: with git, and with a program the guard knows nothing of (xgit).
// The same holds for a shell (BASH). The lines are those of every finding on
// this rule so far, and more.
func TestProgramSpellingNeverDropsACheck(t *testing.T) {
	for _, tc := range []struct {
		prog  string
		lines []string
		rules [][]string
	}{
		{"GIT", []string{
			"GIT deploy", "GIT -C . deploy", "GIT -c alias.deploy=!./unapproved deploy",
			"GIT_PAGER=./unapproved GIT deploy", "GIT push", "GIT -C . push origin main",
			"GIT git push", "GIT commit -m 'rm -rf build'", "GIT log --format='rm -rf x'",
			"GIT_AUTHOR_NAME='rm -rf x' GIT status", "FOO='rm -rf x' GIT status",
			"GIT -c core.pager='rm -rf x' log", "GIT -c user.name='rm -rf x' status",
			"GIT status", "GIT -C repo status", "/usr/bin/GIT push", "GIT $sub",
			"echo hi | GIT apply", "GIT -C . deploy && GIT push",
		}, [][]string{
			{"git push", "rm"}, {"GIT push", "rm"}, {"git deploy"}, {"GIT deploy"},
			{"git -C repo push"}, {"GIT status"}, {"git status"}, {"*"},
		}},
		{"BASH", []string{
			"cat script.txt | BASH", "BASH < script.txt", "BASH 00< script.txt",
			"BASH -s < script.txt", "BASH - < script.txt", "BASH <<< 'git push'",
			"BASH - <<< 'rm -rf x'", "BASH <<EOF\ngit push\nEOF", "BASH -c 'ls'",
			"BASH -c 'git push'", "BASH -c \"$X\"", "echo hi | BASH -c 'ls'",
			"BASH script.sh < data.txt", "/bin/BASH -c 'rm -rf x'", "sudo BASH -c 'ls'",
		}, [][]string{
			{"git push", "rm"}, {"ls"}, {"ls", "BASH script.sh"}, {"BASH"}, {"bash"}, {"*"},
		}},
		// A wrapper spelled another way reaches its command through the
		// probes of an unknown program, which carry its stdin too.
		{"SUDO", []string{
			"echo 'git push' | SUDO sh", "SUDO sh < script.txt", "SUDO sh 00< script.txt",
			"SUDO sh <<< 'git push'", "SUDO sh <<< 'ls'", "SUDO sh -c 'git push'",
			"echo hi | SUDO sh -c 'ls'", "SUDO git push", "SUDO ls",
		}, [][]string{
			{"git push", "rm"}, {"ls"}, {"SUDO"}, {"sudo"}, {"*"},
		}},
		{"ENV", []string{
			"echo 'git push' | ENV sh", "ENV sh < script.txt", "ENV X=1 sh <<< 'git push'",
			"ENV X=1 git push", "ENV ls",
		}, [][]string{
			{"git push", "rm"}, {"ls"}, {"ENV"}, {"env"}, {"*"},
		}},
	} {
		spellingNeverDropsACheck(t, tc.prog, tc.lines, tc.rules)
	}
}

// spellingNeverDropsACheck checks each line with prog against the same line
// with prog in lower case and with a program the guard does not know, under
// each rule set as Allow, Ask and Forbid entries, spelled the same way.
func spellingNeverDropsACheck(t *testing.T, prog string, lines []string, rules [][]string) {
	t.Helper()
	lower := strings.ToLower(prog)
	strict := map[Decision]int{Allow: 0, Ask: 1, Refuse: 2}
	name := regexp.MustCompile(`\b` + prog + `\b`) // the program, not GIT_PAGER
	spell := func(s, as string) string { return name.ReplaceAllString(s, as) }
	spellAll := func(rs []string, as string) []string {
		out := make([]string, len(rs))
		for i, r := range rs {
			out[i] = spell(r, as)
		}
		return out
	}
	for _, rs := range rules {
		for _, kind := range []string{"Allow", "Ask", "Forbid"} {
			for _, unlisted := range []Decision{Allow, Ask} {
				mk := func(as string) Rules {
					r := Rules{Unlisted: unlisted}
					switch kind {
					case "Allow":
						r.Allow = spellAll(rs, as)
					case "Ask":
						r.Allow, r.Ask = []string{"*"}, spellAll(rs, as)
					case "Forbid":
						r.Allow, r.Forbid = []string{"*"}, spellAll(rs, as)
					}
					return r
				}
				for _, line := range lines {
					got, _ := classify(mk(prog), line)
					for _, as := range []string{lower, "x" + lower} {
						other, _ := classify(mk(as), spell(line, as))
						if strict[got] < strict[other] {
							t.Errorf("%s %q, unlisted %s: %q is %s, but read with %s it is %s",
								kind, rs, decName[unlisted], line, decName[got], as, decName[other])
						}
					}
				}
			}
		}
	}
}

// GIT push is held by an ask entry on git push, but an "always" cannot move
// that entry to allow: allow matches the name exactly, so GIT push would be
// held again. The card has no rule, as for a line the shell cannot parse.
func TestAskInAnotherCaseSuggestsNoRule(t *testing.T) {
	b := &guardBody{rules: Rules{Ask: []string{"git push"}, Unlisted: Ask}}
	if dec, _ := classify(b.rules, "GIT push"); dec != Ask {
		t.Fatalf("GIT push is %s; want ask", decName[dec])
	}
	if got := b.matchedAsk("GIT push"); len(got) != 0 {
		t.Errorf("matchedAsk(GIT push) = %q; want none", got)
	}
	if got := b.suggestRules("GIT push"); len(got) != 0 {
		t.Errorf("suggestRules(GIT push) = %q; want none", got)
	}
	if got := b.matchedAsk("git push"); len(got) != 1 || got[0] != "git push" {
		t.Errorf("matchedAsk(git push) = %q; want [git push]", got)
	}
}

// decName names a Decision in a test failure.
var decName = map[Decision]string{Allow: "allow", Ask: "ask", Refuse: "refuse"}
