//go:build integration

package run

import (
	"encoding/json"
	"os"
	"path/filepath"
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
	memory         map[string]string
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
		AgentID: "a_0123456789abcdef", AgentName: "B", AgentDescription: c.role, Rules: c.rules, AgentHome: c.home, AgentLogin: c.login, Memory: c.memory}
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
		case event.TurnStarted:
			began = ev
		case event.ContextAdded:
			added = ev.Added
		}
	}
	return given, began, added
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
			first := notice.Told(told)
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

// With no rules no turn stops for what it is told: an agent whose memory has a file
// below AGENTS.md or GEMINI.md runs, its home holds its own files only, and a prompt
// that leaves no room for the role in agy's one argument goes without it.
func TestNoRulesStopNoTurn(t *testing.T) {
	for name, c := range map[string]toldTurn{
		"opencode":                  {harness: "opencode", memory: map[string]string{"AGENTS.md/note.md": "x"}},
		"agy":                       {harness: "agy", memory: map[string]string{"GEMINI.md/note.md": "x"}},
		"agy, large memory":         {harness: "agy", memory: map[string]string{"GEMINI.md": strings.Repeat("x", 30000)}},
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
			home, _, _ := e.ownAgentHome("a_0123456789abcdef")
			for p, text := range c.memory {
				if b, err := os.ReadFile(filepath.Join(home, h.Info().ConfigDir, p)); err != nil || string(b) != text {
					t.Errorf("%s in the home: %d bytes, %v", p, len(b), err)
				}
			}
		})
	}
}
