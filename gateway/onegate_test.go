package gateway

import (
	"context"
	"encoding/json"
	"io"
	"net/url"
	"strings"
	"testing"

	"github.com/staysup/agentbus/adapter"
	"github.com/staysup/agentbus/adapter/anthropic"
	"github.com/staysup/agentbus/adapter/openai"
	"github.com/staysup/agentbus/event"
)

// decider builds a guardBody for one reply with the given rules and allow-once
// list, so decide can be driven directly.
func decider(t *testing.T, a adapter.Adapter, rules Rules, allowOnce []string) *guardBody {
	t.Helper()
	g := New(&url.URL{}, a, &event.Memory{})
	return g.guardReply(context.Background(), &exchange{id: "x1", session: "s1", turn: "t_1"}, rules, allowOnce,
		io.NopCloser(strings.NewReader("")), func(error) {}).(*guardBody)
}

func bashItem(cmd string) map[string]any {
	return map[string]any{"name": "Bash", "input": map[string]any{"command": cmd}}
}

func execItem(cmd string) map[string]any {
	return map[string]any{"type": "custom_tool_call", "name": "exec",
		"input": `await tools.exec_command({cmd:"` + cmd + `"});`}
}

// A command on none of the lists is held for a person: the one gate's ask
// default. For claude (Bash) and codex (exec) alike — codex parity.
func TestUnlistedRaisesCard(t *testing.T) {
	for _, tc := range []struct {
		name   string
		a      adapter.Adapter
		item   map[string]any
		cmdKey string
	}{
		{"claude", anthropic.Adapter{}, bashItem("make deploy"), "0"},
		{"codex", openai.Adapter{}, execItem("make deploy"), "c1"},
	} {
		b := decider(t, tc.a, Rules{Allow: []string{"ls"}, Unlisted: Ask}, nil)
		b.decide(tc.cmdKey, tc.cmdKey, "exec", json.RawMessage(`"x"`), tc.item)
		if len(b.asked) != 1 || b.asked[0].command != "make deploy" {
			t.Fatalf("%s: unlisted command was not held: %+v", tc.name, b.asked)
		}
		if _, ok := b.refused[tc.cmdKey]; !ok {
			t.Errorf("%s: the call was not refused to the agent", tc.name)
		}
	}
}

// An allowed command runs: it is not held.
func TestAllowedRuns(t *testing.T) {
	b := decider(t, anthropic.Adapter{}, Rules{Allow: []string{"ls"}, Unlisted: Ask}, nil)
	b.decide("0", "t1", "Bash", json.RawMessage(`{}`), bashItem("ls -la"))
	if len(b.asked) != 0 || len(b.refused) != 0 {
		t.Fatalf("an allowed command was held: asked=%+v refused=%v", b.asked, b.refused)
	}
}

// Allow once lets exactly the approved command line through for this turn, and
// nothing else: a different command still asks. It is per-turn, so a turn
// without it (the next one) asks again — nothing is written to any list.
func TestAllowOnce(t *testing.T) {
	rules := Rules{Allow: []string{"ls"}, Unlisted: Ask}
	// This turn: the exact command line is allowed once.
	b := decider(t, anthropic.Adapter{}, rules, []string{"make deploy"})
	b.decide("0", "t1", "Bash", json.RawMessage(`{}`), bashItem("make deploy"))
	if len(b.asked) != 0 || len(b.refused) != 0 {
		t.Fatalf("the allowed-once command was held: asked=%+v", b.asked)
	}
	// A different command is not covered.
	b2 := decider(t, anthropic.Adapter{}, rules, []string{"make deploy"})
	b2.decide("0", "t1", "Bash", json.RawMessage(`{}`), bashItem("make deploy --prod"))
	if len(b2.asked) != 1 {
		t.Fatalf("a command not allowed once was not held: %+v", b2.asked)
	}
	// The next turn has no allow-once (none persisted): the same command asks.
	b3 := decider(t, anthropic.Adapter{}, rules, nil)
	b3.decide("0", "t1", "Bash", json.RawMessage(`{}`), bashItem("make deploy"))
	if len(b3.asked) != 1 {
		t.Fatalf("allow once leaked to a turn without it: %+v", b3.asked)
	}
	// Allow once never overrides a forbid: the hard boundary wins.
	fb := decider(t, anthropic.Adapter{}, Rules{Forbid: []string{"rm -rf"}, Unlisted: Ask}, []string{"rm -rf /"})
	fb.decide("0", "t1", "Bash", json.RawMessage(`{}`), bashItem("rm -rf /"))
	if _, ok := fb.refused["0"]; !ok || len(fb.asked) != 0 {
		t.Fatalf("allow once overrode a forbid: refused=%v asked=%+v", fb.refused, fb.asked)
	}
}

// An unlisted command's approval suggests a program+subcommand rule, so an
// "always allow" has a clean entry to add to the allow list.
func TestUnlistedSuggestsRule(t *testing.T) {
	b := decider(t, anthropic.Adapter{}, Rules{Unlisted: Ask}, nil)
	b.decide("0", "t1", "Bash", json.RawMessage(`{}`), bashItem("npm run build"))
	if len(b.asked) != 1 || b.asked[0].rule != "npm run" {
		t.Fatalf("suggested rule = %+v; want npm run", b.asked)
	}
}

// rulesHeld is the distinct non-empty rules collected for a held call.
func rulesHeld(b *guardBody) []string {
	var out []string
	for _, h := range b.asked {
		if h.rule != "" && !contains(out, h.rule) {
			out = append(out, h.rule)
		}
	}
	return out
}

func contains(s []string, v string) bool {
	for _, x := range s {
		if x == v {
			return true
		}
	}
	return false
}

// The suggested rule is the HELD part of a chain, never an earlier allowed part
// or a wrapper: "always allow" must add the command that was held, or it loops.
func TestSuggestsHeldPartNotWrapperOrAllowed(t *testing.T) {
	for _, tc := range []struct {
		line string
		rule string
	}{
		{"git status && make test", "make test"}, // not "git status"
		{"env FOO=1 make deploy", "make deploy"}, // not "env"
		{"sudo make deploy", "make deploy"},      // not "sudo make"
	} {
		b := decider(t, anthropic.Adapter{}, Rules{Allow: []string{"git status"}, Unlisted: Ask}, nil)
		b.decide("0", "t1", "Bash", json.RawMessage(`{}`), bashItem(tc.line))
		if got := rulesHeld(b); len(got) != 1 || got[0] != tc.rule {
			t.Errorf("%q suggested %v; want [%q]", tc.line, got, tc.rule)
		}
	}
}

// A held command with no clean rule (built at run time) is shown but records no
// rule, so "always allow" adds nothing instead of a 500 on an empty command.
func TestHeldRunTimeCommandHasNoRule(t *testing.T) {
	b := decider(t, anthropic.Adapter{}, Rules{Unlisted: Ask}, nil)
	b.decide("0", "t1", "Bash", json.RawMessage(`{}`), bashItem(`$CMD --flag`))
	if len(b.asked) != 1 {
		t.Fatalf("the run-time command was not held: %+v", b.asked)
	}
	if r := rulesHeld(b); len(r) != 0 {
		t.Errorf("a run-time command suggested a rule: %v", r)
	}
}

// A forbidden command behind wrappers is still refused, and a deep stack of
// wrappers is never silently allowed (it is held, not let through).
func TestForbidBehindWrappersAndDeepStack(t *testing.T) {
	r := Rules{Forbid: []string{"rm -rf"}, Unlisted: Ask}
	if dec, _ := classify(r, "env A=1 sudo env B=2 rm -rf /"); dec != Refuse {
		t.Errorf("forbid behind wrappers was not refused")
	}
	// 300 env prefixes before a forbidden command: past the strip bound it is
	// held, never Allow.
	deep := strings.Repeat("env ", 300) + "rm -rf /"
	if dec, _ := classify(r, deep); dec == Allow {
		t.Errorf("a deeply wrapped command was silently allowed")
	}
}

// A line the shell parser cannot read still holds, but suggests no rule: the
// fallback cuts it into runs of words to decide it, and those runs are not
// commands a person chose. Seen live (codex-cli 0.171.0, 2026-11-23): the model
// left a stray quote at the end of this line, and one "always allow" wrote 21
// entries such as "import", "if isinstance" and "in" to the allow list.
func TestUnparsedLineSuggestsNoRule(t *testing.T) {
	line := `curl -sS 'https://api.github.com/repos/StaysUp/agentbus/issues?state=open&per_page=50' | python3 -c 'import json,sys; d=json.load(sys.stdin); print(d if isinstance(d,dict) else [(i["number"],i["title"],i["html_url"],len(i["assignees"])) for i in d if "pull_request" not in i])'; head -100 ROADMAP.md'`
	if _, err := parse(line); err == nil {
		t.Fatal("the line parsed; the test needs one the parser rejects")
	}
	rules := Rules{Allow: []string{"ls"}, Unlisted: Ask}
	if dec, _ := classify(rules, line); dec != Ask {
		t.Fatalf("the unparsed line decided %v; want it held (Ask)", dec)
	}
	b := decider(t, anthropic.Adapter{}, rules, nil)
	b.decide("0", "t1", "Bash", json.RawMessage(`{}`), bashItem(line))
	if r := rulesHeld(b); len(r) != 0 {
		t.Fatalf("an unparsed line suggested %d rules: %q", len(r), r)
	}
	if len(b.asked) != 1 || b.asked[0].command != line {
		t.Fatalf("the unparsed line was not held once: %d held", len(b.asked))
	}
	if _, ok := b.refused["0"]; !ok {
		t.Error("the call was not refused to the agent")
	}
}

// A line that parses but hands a shell a script the parser cannot read
// suggests no rule either: the inner fallback's runs of words are not
// commands (2026-11-24, review of #79). Deciding is unchanged: it is held.
func TestUnparsedInnerScriptSuggestsNoRule(t *testing.T) {
	rules := Rules{Allow: []string{"ls"}, Unlisted: Ask}
	for _, line := range []string{
		`bash -c "echo hi; import sys'"`,
		`sudo sh -c "ls; bash -c \"echo x; import y'\""`,
	} {
		if _, err := parse(line); err != nil {
			t.Fatalf("%s: the outer line must parse: %v", line, err)
		}
		if dec, _ := classify(rules, line); dec != Ask {
			t.Fatalf("%s: decided %v; want it held (Ask)", line, dec)
		}
		b := decider(t, anthropic.Adapter{}, rules, nil)
		b.decide("0", "t1", "Bash", json.RawMessage(`{}`), bashItem(line))
		if r := rulesHeld(b); len(r) != 0 {
			t.Errorf("%s: suggested %q", line, r)
		}
	}
	// A nested script that parses still suggests its command.
	b := decider(t, anthropic.Adapter{}, rules, nil)
	b.decide("0", "t1", "Bash", json.RawMessage(`{}`), bashItem(`bash -c "echo hi"`))
	if r := rulesHeld(b); len(r) == 0 {
		t.Error("a parsed nested script suggested no rule")
	}
}

// A codex exec script whose cmd is known only at run time is decided as a
// shell line's $cmd: held, with no rule to suggest, even when "*" allows every
// command, since a command whose name is not read is never allowed; refused
// when a forbid entry exists, of any length, since it could be any command
// line (CodeRabbit, 2026-12-04: as one word it could not be "git push", so it
// was only held, and a person could let it run). Before,
// the guard read no command from it, so the script ran whatever the lists
// said. The script is the one codex-cli 0.171.0 wrote in a live turn,
// 2026-11-23.
func TestExecRunTimeCmdIsDecided(t *testing.T) {
	loop := "for (const cmd of [\"uname -a\",\"date\",\"whoami\"]) {\n  const result = await tools.exec_command({cmd});\n" +
		"  text({cmd, exit_code: result.exit_code, output: result.output});\n}\n"
	hidden := `const c = "git push"; await tools.exec_command({cmd: c});`
	for _, c := range []struct {
		name   string
		rules  Rules
		script string
		want   Decision
	}{
		{"loop, narrowed lists", Rules{Allow: []string{"ls"}, Unlisted: Ask}, loop, Ask},
		{"loop, every command allowed", Rules{Allow: []string{"*"}, Unlisted: Ask}, loop, Ask},
		{"a forbidden command in a variable", Rules{Allow: []string{"ls"}, Forbid: []string{"git push"}, Unlisted: Ask}, hidden, Refuse},
		{"a forbidden command, everything allowed", Rules{Allow: []string{"*"}, Forbid: []string{"git push"}, Unlisted: Ask}, hidden, Refuse},
	} {
		b := decider(t, openai.Adapter{}, c.rules, nil)
		item := map[string]any{"type": "custom_tool_call", "name": "exec", "input": c.script}
		b.decide("c1", "c1", "exec", json.RawMessage(`"x"`), item)
		_, refused := b.refused["c1"]
		if held := len(b.asked) > 0; held != (c.want == Ask) || !refused {
			t.Errorf("%s: held %v, refused %v, want %v (asked %+v)", c.name, held, refused, c.want, b.asked)
		}
		if r := rulesHeld(b); len(r) != 0 {
			t.Errorf("%s: suggested rules %v for a command known only at run time", c.name, r)
		}
	}
}

// A command held only by a wildcard ask entry gets an entry of its own on its
// card, and the wildcard is never one of the rules an "always" writes.
func TestWildcardAskSuggestsTheHeldCommandNotTheWildcard(t *testing.T) {
	for _, ask := range [][]string{{"*"}, {"*", "git push"}} {
		b := decider(t, anthropic.Adapter{}, Rules{Ask: ask, Unlisted: Allow}, nil)
		b.decide("0", "t1", "Bash", json.RawMessage(`{}`), bashItem("git push origin main"))
		got := rulesHeld(b)
		if len(got) != 1 || got[0] != "git push" {
			t.Errorf("ask %q: rules %v; want [git push]", ask, got)
		}
	}
}

// A named allow entry wins over a wildcard ask, so the entry an "always" adds
// under ask * runs next time. Every other command is still asked, a forbid
// still wins, and a wildcard allow does not beat a wildcard ask.
func TestNamedAllowWinsOverAWildcardAsk(t *testing.T) {
	r := Rules{Ask: []string{"*"}, Allow: []string{"git push"}, Forbid: []string{"rm -rf"}, Unlisted: Allow}
	for _, tc := range []struct {
		line string
		want Decision
	}{
		{"git push origin main", Allow},
		{"git status", Ask},
		{"make deploy", Ask},
		{"rm -rf /", Refuse},
		{"xargs rm -rf /", Refuse},
		{"git push origin main && git status", Ask},
	} {
		if dec, _ := classify(r, tc.line); dec != tc.want {
			t.Errorf("%q decided %v, want %v", tc.line, dec, tc.want)
		}
	}
	if dec, _ := classify(Rules{Ask: []string{"*"}, Allow: []string{"*"}, Unlisted: Allow}, "git status"); dec != Ask {
		t.Errorf("allow * beat ask *: %v", dec)
	}
}

// An exact tool:<name> allow wins over a bare-name ask, which still holds the
// shell command; a forbid in any form still wins.
func TestExactToolAllowWinsOverABareAsk(t *testing.T) {
	r := Rules{Ask: []string{"ask_agent"}, Allow: []string{"*", "tool:*", "tool:ask_agent"}, Unlisted: Ask}
	if dec, _ := DecideTool(r, "ask_agent"); dec != Allow {
		t.Errorf("the tool decided %v, want Allow", dec)
	}
	if dec, _ := classify(r, "ask_agent"); dec != Ask {
		t.Errorf("the shell command decided %v, want Ask", dec)
	}
	r.Forbid = []string{"ask_agent"}
	if dec, _ := DecideTool(r, "ask_agent"); dec != Refuse {
		t.Errorf("a bare forbid lost to tool:ask_agent: %v", dec)
	}
	r = Rules{Ask: []string{"tool:ask_agent"}, Allow: []string{"ask_agent"}}
	if dec, _ := DecideTool(r, "ask_agent"); dec != Ask {
		t.Errorf("a bare allow beat tool:ask_agent in ask: %v", dec)
	}
}
