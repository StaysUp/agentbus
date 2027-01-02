//go:build integration

package run

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/harness"
	"github.com/staysup/agentbus/notice"
	"github.com/staysup/agentbus/store"
	"github.com/staysup/agentbus/testwait"
)

// toldScript waits for go in the turn's folder when hold is there, then leaves what
// the child was given: its stdin and its arguments, one to a line of their own.
const toldScript = `while [ -e hold ] && [ ! -e go ]; do sleep 0.01; done
cat > stdin; for a in "$@"; do printf '%s\n' "$a"; done > args`

// toldTurn is one turn of a harness, as the cases below start it.
type toldTurn struct {
	harness, login string
	home           bool   // a home of the agent's own
	config         string // a .codex/config.toml in the folder
	rules          []Rules
	role, prompt   string
	files          map[string]string
}

func toldEngine(t *testing.T) (*Engine, *store.Store) {
	t.Helper()
	homes := t.TempDir()
	return scriptEngine(t, toldScript, func(c *Config) {
		c.Personal, c.AgentHomes, c.HomesMade = true, filepath.Join(homes, "agents"), filepath.Join(homes, "made")
	})
}

func (c toldTurn) start(t *testing.T, e *Engine, session, folder string) (*Turn, error) {
	t.Helper()
	if c.config != "" {
		if err := os.MkdirAll(filepath.Join(folder, ".codex"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(folder, ".codex", "config.toml"), []byte(c.config), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	r := Request{NewSession: session, Harness: c.harness, Folder: folder, Prompt: c.prompt, Access: harness.API, StandIn: "abs_test",
		AgentID: "a_0123456789abcdef", AgentName: "B", AgentDescription: c.role, Rules: c.rules, AgentHome: c.home, AgentLogin: c.login}
	ht := withFiles(homeTurn{}, c.files)
	r.Files, r.File = ht.files, ht.file
	if c.harness == "opencode" {
		r.Access, r.KeyEnv, r.Model = harness.OpenRouter, "OPENROUTER_API_KEY", "m/x"
	}
	return e.Start(r)
}

// got is what the child in folder was given, and what the record says of its turn.
func got(t *testing.T, st *store.Store, turn, folder string) (given string, began event.Event, added []event.Added) {
	t.Helper()
	for _, f := range []string{"stdin", "args"} {
		b, err := os.ReadFile(filepath.Join(folder, f))
		if err != nil {
			t.Fatalf("%v\n%s", err, turnRecord(t, st, turn))
		}
		given += string(b) + "\n"
	}
	_, began, added = record(t, st, turn)
	return given, began, added
}

// record is a turn's own run.started, turn.started and context.added.
func record(t *testing.T, st *store.Store, turn string) (ran, began event.Event, added []event.Added) {
	t.Helper()
	recs, err := st.After(0, store.Filter{Turn: turn}, 100)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range recs {
		var ev event.Event
		if err := json.Unmarshal(r.Data, &ev); err != nil {
			t.Fatal(err)
		}
		switch ev.Kind {
		case event.RunStarted:
			ran = ev
		case event.TurnStarted:
			began = ev
		case event.ContextAdded:
			added = ev.Added
		}
	}
	return ran, began, added
}

// A turn under rules is told them and its role, whatever its tool, its home and the
// person's own config, and its record holds the text it was given. Where the tool's
// instruction flag cannot carry them, they are at the head of the turn's message,
// and the prompt in the record stays the person's.
func TestEveryTurnIsToldItsRules(t *testing.T) {
	rules := []Rules{{"key_a", "Top rule."}, {"key_b", "Next rule."}}
	// 24,163 bytes of text, and 144,243 as codex's argument: six for each "<".
	wide := []Rules{{"key_a", strings.Repeat("<", 12000)}, {"key_b", strings.Repeat("<", 12000)}}
	own := "developer_instructions = \"mine\"\n"
	for name, c := range map[string]struct {
		turn    toldTurn
		message bool
	}{
		"codex":                           {toldTurn{harness: "codex", rules: rules}, false},
		"codex, its config has its own":   {toldTurn{harness: "codex", rules: rules, config: own}, true},
		"codex, too wide for an argument": {toldTurn{harness: "codex", rules: wide}, true},
		"opencode, the person's home":     {toldTurn{harness: "opencode", rules: rules}, true},
		"opencode, an old home":           {toldTurn{harness: "opencode", rules: rules, home: true}, true},
		"opencode, its own home":          {toldTurn{harness: "opencode", rules: rules, home: true, login: harness.AgentLoginNone}, true},
		"agy, the person's home":          {toldTurn{harness: "agy", rules: rules}, true},
		"agy, an old home":                {toldTurn{harness: "agy", rules: rules, home: true}, true},
		"agy, its own home":               {toldTurn{harness: "agy", rules: rules, home: true, login: harness.AgentLoginNone}, true},
	} {
		t.Run(name, func(t *testing.T) {
			e, st := toldEngine(t)
			folder := realDir(t)
			c.turn.role, c.turn.prompt = "Builds.", "do the work"
			turn, err := c.turn.start(t, e, "s1", folder)
			if err != nil {
				t.Fatal(err)
			}
			turn.Ended()
			given, began, added := got(t, st, turn.ID, folder)
			told := toldText(c.turn.rules, "B", "Builds.")
			if began.Text != "do the work" {
				t.Errorf("the record's prompt is %q", began.Text)
			}
			if !c.message {
				if began.Context != "" || !strings.Contains(given, "developer_instructions=") || len(added) != 1 || !strings.Contains(added[0].Text, told) {
					t.Errorf("not by the flag: context %q, added %+v", began.Context, added)
				}
				return
			}
			first := notice.Told(toldNow + "\n\n" + told)
			if began.Context != first || !strings.Contains(given, first+"do the work") {
				t.Errorf("the message is not what it is told, then the prompt: context %.200q, given %.400q", began.Context, given)
			}
			if n := len(added); n == 0 || added[n-1].Kind != event.AddedInstructions || added[n-1].Text != first || added[n-1].Bytes != len(first) {
				t.Errorf("context.added is not what it was given: %+v", added)
			}
			for _, a := range strings.Split(given, "\n") {
				if len(a) >= maxArg {
					t.Errorf("an argument of %d bytes", len(a))
				}
			}
		})
	}
}

// Two sessions of one agent at once, with the rules changed between their starts:
// each is told what its own record says. The first child reads what it was given
// only after the second has started.
func TestTwoSessionsAtOnceAreToldTheirOwn(t *testing.T) {
	for _, name := range []string{"opencode", "agy"} {
		t.Run(name, func(t *testing.T) {
			e, st := toldEngine(t)
			c := toldTurn{harness: name, home: true, login: harness.AgentLoginNone, prompt: "go on"}
			var turns []*Turn
			var folders []string
			for i, text := range []string{"Rule one.", "Rule two."} {
				folder := realDir(t)
				if err := os.WriteFile(filepath.Join(folder, "hold"), nil, 0o600); err != nil {
					t.Fatal(err)
				}
				c.rules = []Rules{{"key_a", text}}
				turn, err := c.start(t, e, []string{"s1", "s2"}[i], folder)
				if err != nil {
					t.Fatal(err)
				}
				turns, folders = append(turns, turn), append(folders, folder)
			}
			for i, text := range []string{"Rule one.", "Rule two."} {
				if err := os.WriteFile(filepath.Join(folders[i], "go"), nil, 0o600); err != nil {
					t.Fatal(err)
				}
				testwait.Recv(t, "the turn's end", turns[i].done)
				given, _, added := got(t, st, turns[i].ID, folders[i])
				if len(added) != 1 || !strings.Contains(added[0].Text, text) || !strings.Contains(given, added[0].Text+"go on") {
					t.Errorf("turn %d: recorded %+v, given %q", i+1, added, given)
				}
			}
		})
	}
}

// resumeScript is a tool that resumes a conversation as the real ones do: it keeps the
// instructions the conversation began with and drops the flag's (Claude Code 2.1.330 to
// 2.1.358, codex-cli 0.164.0, 2027-01-01). kept and messages are what a model call then
// holds.
const resumeScript = `#!/bin/sh
resumed=; last=; : > flag
for a in "$@"; do
  if [ "$last" = --append-system-prompt-file ]; then cat "$a" > flag; fi
  case "$a" in developer_instructions=*) printf %s "$a" > flag;; --resume|resume) resumed=1;; esac
  last=$a
done
if [ -z "$resumed" ]; then cat flag > kept; : > messages; fi
cat > message; cat message >> messages
echo '{"type":"thread.started","thread_id":"conv-1"}'
echo '{"type":"result","session_id":"conv-1"}'`

// A turn continued by its tool's own resume is told the rules that hold then, whether
// one was added, changed or taken away since the conversation began: its model call
// holds them after all it held before, with the role, where the turn works and who
// asked, and says that nothing told earlier holds. context.added names what that call
// holds and nothing else.
func TestAResumedTurnIsToldItsRules(t *testing.T) {
	for _, name := range []string{"claude", "codex"} {
		t.Run(name, func(t *testing.T) {
			homes := t.TempDir()
			tool := filepath.Join(homes, "tool")
			if err := os.WriteFile(tool, []byte(resumeScript), 0o700); err != nil {
				t.Fatal(err)
			}
			e, st := scriptEngine(t, "", func(c *Config) {
				c.Wire = func(string, string, Access) (Launch, error) { return Launch{Path: tool}, nil }
				c.Personal, c.AgentHomes, c.HomesMade = true, filepath.Join(homes, "agents"), filepath.Join(homes, "made")
			})
			folder := realDir(t)
			if err := os.WriteFile(filepath.Join(folder, "AGENTS.md"), []byte("Run the tests."), 0o600); err != nil {
				t.Fatal(err)
			}
			// With a CLAUDE.md there Claude Code does not read AGENTS.md, so it is told it.
			if err := os.WriteFile(filepath.Join(folder, "CLAUDE.md"), []byte("Be brief."), 0o600); err != nil {
				t.Fatal(err)
			}
			read := func(f string) string {
				t.Helper()
				b, err := os.ReadFile(filepath.Join(folder, f))
				if err != nil {
					t.Fatalf("%v: %s", err, turnRecord(t, st, ""))
				}
				return string(b)
			}
			r := Request{NewSession: "s1", Harness: name, Folder: folder, Access: harness.API, StandIn: "abs_test", Token: "abr_test-token", APIURL: "http://127.0.0.1:1",
				AgentID: "a_0123456789abcdef", AgentName: "B", AgentDescription: "Builds.", AgentHome: true, AgentLogin: harness.AgentLoginNone}
			ht := withFiles(homeTurn{}, map[string]string{"notes.md": "x"})
			r.Files, r.File = ht.files, ht.file
			for i, rule := range []string{"", "Rule one.", "Rule two.", ""} {
				if i > 0 {
					r.NewSession, r.Session, r.Folder = "", "s1", ""
					r.Origin = &event.Origin{Kind: event.OriginAsked, Session: "s0", Turn: "t_0"}
				}
				r.Rules, r.Prompt = nil, "work "+string(rune('0'+i))
				if rule != "" {
					r.Rules = []Rules{{"key_a", rule}}
				}
				turn, err := e.Start(r)
				if err != nil {
					t.Fatal(err)
				}
				turn.Ended()
				kept, message := read("kept"), read("message")
				if v, ok := strings.CutPrefix(kept, "developer_instructions="); ok {
					if kept, err = strconv.Unquote(v); err != nil {
						t.Fatal(err)
					}
				}
				_, began, added := record(t, st, turn.ID)
				call := kept + "\n" + read("messages")
				for _, p := range added {
					if p.Kind != event.AddedMCPInstructions && !strings.Contains(call, p.Text) {
						t.Errorf("turn %d: context.added says it was told what its model call does not hold: %q", i+1, p.Text)
					}
				}
				if i == 0 {
					if began.Context != "" || !strings.Contains(kept, "Builds.") || strings.Contains(kept, "Run the tests.") != (name == "claude") {
						t.Errorf("turn 1 is not told by the flag: context %q, %d pieces", began.Context, len(added))
					}
					continue
				}
				if began.Continuity != ByResume || began.Text != r.Prompt || message != began.Context+r.Prompt {
					t.Fatalf("turn %d: continuity %q, text %q, message %q", i+1, began.Continuity, began.Text, message)
				}
				want := []string{toldNow, noRulesNow, "Builds.", "notes.md", folder, "session s0"}
				if rule != "" {
					want[1] = rule
				}
				for _, w := range want {
					if !strings.Contains(began.Context, w) {
						t.Errorf("turn %d: its message does not hold %q: %q", i+1, w, began.Context)
					}
				}
				if strings.Count(began.Context, "Rule ") != len(r.Rules) || strings.Contains(began.Context, "Run the tests.") {
					t.Errorf("turn %d: told more than it needs: %q", i+1, began.Context)
				}
				// Claude Code is not given the tool server's instructions again; codex is.
				kinds := []string{event.AddedInstructions}
				if name == "codex" {
					kinds = append(kinds, event.AddedMCPInstructions)
				}
				var got []string
				for _, p := range added {
					got = append(got, p.Kind)
				}
				if !slices.Equal(got, kinds) || added[0].Text != began.Context {
					t.Errorf("turn %d: context.added holds %q, want %q: %+v", i+1, got, kinds, added)
				}
			}
			// A line that is a command of Claude Code's own goes as it is when no rule
			// holds, and the record says what the turn was not told.
			r.Prompt = "/review it"
			turn, err := e.Start(r)
			if err != nil {
				t.Fatal(err)
			}
			turn.Ended()
			_, began, _ := record(t, st, turn.ID)
			if plain := read("message") == "/review it"; plain != (name == "claude") || plain != (len(began.Unkept) == 1) {
				t.Errorf("a line with /: message %q, unkept %q", read("message"), began.Unkept)
			}
		})
	}
}

// With no rules no turn stops for what it is told: an agent whose files have one
// below AGENTS.md or GEMINI.md runs, its home holds its own files only, and a prompt
// that leaves no room for the role in agy's one argument, or is a command of agy's own,
// goes without it, which its record says.
func TestNoRulesStopNoTurn(t *testing.T) {
	for name, c := range map[string]toldTurn{
		"opencode":                  {harness: "opencode", files: map[string]string{"AGENTS.md/note.md": "x"}},
		"agy":                       {harness: "agy", files: map[string]string{"GEMINI.md/note.md": "x"}},
		"agy, a large file":         {harness: "agy", files: map[string]string{"GEMINI.md": strings.Repeat("x", 30000)}},
		"agy, a command of its own": {harness: "agy", role: "Builds.", prompt: "/plan it"},
		"agy, a long prompt":        {harness: "agy", role: strings.Repeat("r", 16000), prompt: strings.Repeat("p", 120000)},
	} {
		t.Run(name, func(t *testing.T) {
			e, st := toldEngine(t)
			folder := realDir(t)
			c.home, c.login = true, harness.AgentLoginNone
			long := c.prompt != ""
			if !long {
				c.role, c.prompt = "Builds.", "hi"
			}
			turn, err := c.start(t, e, "s1", folder)
			if err != nil {
				t.Fatal(err)
			}
			turn.Ended()
			given, began, added := got(t, st, turn.ID, folder)
			if told := strings.Contains(given, "You are the AgentBus agent"); told == long || (began.Context == "") != long || (len(added) == 0) != long {
				t.Errorf("told %v, context of %d bytes, added %d", told, len(began.Context), len(added))
			}
			h, _ := harness.Get(c.harness)
			notTold := slices.DeleteFunc(slices.Clone(began.Unkept), func(u string) bool { return slices.Contains(harness.Unkept(h), u) })
			if why := map[bool]string{true: "starts with /", false: "no room"}[strings.HasPrefix(c.prompt, "/")]; !long && len(notTold) != 0 ||
				long && (len(notTold) != 1 || !strings.Contains(notTold[0], why) || !strings.Contains(notTold[0], "not told its agent's role")) {
				t.Errorf("the record says it was not told: %q", notTold)
			}
			home, _, _ := e.ownAgentHome("a_0123456789abcdef")
			for p, text := range c.files {
				if b, err := os.ReadFile(filepath.Join(home, h.Info().ConfigDir, p)); err != nil || string(b) != text {
					t.Errorf("%s in the home: %d bytes, %v", p, len(b), err)
				}
			}
		})
	}
}
