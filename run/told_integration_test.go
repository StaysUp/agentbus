//go:build integration

package run

import (
	"encoding/json"
	"errors"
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
		if text, ok := agyText(b); ok {
			b = []byte(text)
		}
		given += string(b) + "\n"
	}
	_, began, added = record(t, st, turn)
	return given, began, added
}

// agyText is the message in the JSON line agy reads on its stdin, and whether in is one.
func agyText(in []byte) (string, bool) {
	var v struct {
		Message struct{ Content []struct{ Text string } }
	}
	if json.Unmarshal(in, &v) != nil || len(v.Message.Content) != 1 {
		return "", false
	}
	return v.Message.Content[0].Text, true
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
				if began.Context != "" || !strings.Contains(given, "developer_instructions=") || len(added) != 2 || added[0].Text != contextText(told) || !strings.Contains(given, strings.Trim(strconv.Quote(added[0].Text+"\n\n"+added[1].Text), `"`)) {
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

// resumeScript is a tool that resumes its conversations as the real ones do (Claude Code
// 2.1.358, codex-cli 0.164.0, 2027-01-02). A conversation keeps the instructions of its
// first model call and ignores the flag's of each later one, until it loses them: the
// next call then takes the flag's. It loses them on /compact, and when the tool compacts
// it itself, here at the end of a turn with a file compacts in the folder, which drops
// its messages too. /clear begins another conversation under a new id. /clear, /compact
// and /cost make no model call. call is what the turn's call holds, and resumed the
// conversation it went on with; "/go to <id>" ends the turn on a conversation of before.
const resumeScript = `#!/bin/sh
id=; last=; : > flag; : > resumed; : > call
for a in "$@"; do
  if [ "$last" = --append-system-prompt-file ]; then cat "$a" > flag; fi
  case "$a" in developer_instructions=*) printf %s "$a" > flag;; conv-*) id=$a; printf %s "$a" > resumed;; esac
  last=$a
done
fresh() { n=$(ls | grep -c '^said-'); id=conv-$((n+1)); : > "said-$id"; }
compact() { rm -f "kept-$id"; echo "a summary" > "said-$id"; }
if [ -z "$id" ]; then fresh; fi
cat > message; l=$(tail -n 1 message)
case "$(cat message)" in /clear|/compact|/cost) l=$(cat message)-alone;; esac
case "$l" in
  /clear-alone) fresh;;
  /compact-alone) compact;;
  /cost-alone) ;;
  "/go to "*) id=${l#"/go to "};;
  *) [ -e "kept-$id" ] || cat flag > "kept-$id"
    cat message >> "said-$id"; cat "kept-$id" "said-$id" > call;;
esac
if [ -e compacts ]; then rm compacts; compact; fi
echo '{"type":"thread.started","thread_id":"'$id'"}'
echo '{"type":"result","session_id":"'$id'"}'`

// A tool that keeps the instructions its conversation began with resumes it only while
// what it was given as it began is what a turn is given now: the rules, the role, the
// turn's own facts and the folder's AGENTS.md. Else the turn starts a fresh child, with
// the earlier turns as text. Either way the turn is given it all in the same way, so its
// model call holds what holds now, once, whether or not the tool had kept it, and no
// rule or role of before, at any level. context.added lists what the turn was given.
// What is told in the message is there on every turn, as in a session begun in a terminal.
func TestAConversationIsResumedOnlyWhileItsRulesHold(t *testing.T) {
	type step struct {
		rule, role, prompt string
		asked, restarted   bool
		resumes            string // the conversation the turn goes on with, "" for a fresh one
		compacts           bool   // the tool compacts the conversation itself as the turn ends
		twice              bool   // one of the two runs that have one turn id
		file               string // the path of the agent's one file, or ""
		doc                string // the folder's AGENTS.md, which AgentBus gives Claude Code beside a CLAUDE.md
	}
	wide := strings.Repeat("<", 24000) // each "<" is six bytes in codex's argument
	for name, c := range map[string]struct {
		config string // the folder's .codex/config.toml
		begun  string // "terminal", or "unrecorded": by a turn of ours whose record lacks what it was told
		only   string // the one harness it is for
		steps  []step
	}{
		"added":                         {steps: []step{{}, {rule: "Rule one."}}},
		"changed":                       {steps: []step{{rule: "Rule one."}, {rule: "Rule two.", asked: true}}},
		"removed":                       {steps: []step{{rule: "Rule one."}, {}}},
		"role edited":                   {steps: []step{{rule: "Rule one.", role: "Builds.\n\nYou run in AgentBus, in session s1. Old."}, {rule: "Rule one."}}},
		"changed back":                  {steps: []step{{rule: "Rule one."}, {rule: "Rule two."}, {rule: "Rule one."}}},
		"kept":                          {steps: []step{{rule: "Rule one."}, {rule: "Rule one.", resumes: "conv-1"}, {rule: "Rule one.", asked: true, resumes: "conv-1"}, {rule: "Rule one.", resumes: "conv-1"}}},
		"changed once":                  {steps: []step{{rule: "Rule one."}, {rule: "Rule two."}, {rule: "Rule two.", resumes: "conv-2"}, {rule: "Rule two.", resumes: "conv-2"}, {}}},
		"a restart":                     {steps: []step{{rule: "Rule one."}, {rule: "Rule one.", restarted: true, resumes: "conv-1"}, {rule: "Rule two.", restarted: true}, {rule: "Rule two.", restarted: true, resumes: "conv-2"}}},
		"a command, the last rule gone": {steps: []step{{rule: "Rule one."}, {prompt: "/review it"}}},
		"a command, nothing changed":    {steps: []step{{rule: "Rule one."}, {rule: "Rule one.", prompt: "/review it", resumes: "conv-1"}}},
		"it compacts itself": {steps: []step{{rule: "Rule one.", file: "a.md"}, {rule: "Rule one.", file: "a.md", compacts: true, resumes: "conv-1"}, {rule: "Rule one.", file: "a.md", resumes: "conv-1"},
			{rule: "Rule one.", file: "a.md", asked: true, resumes: "conv-1"}, {rule: "Rule one.", file: "a.md", compacts: true, resumes: "conv-1"}, {rule: "Rule two.", file: "a.md"}}},
		"/compact": {steps: []step{{rule: "Rule one.", file: "a.md"}, {rule: "Rule one.", file: "a.md", prompt: "/compact", resumes: "conv-1"}, {rule: "Rule one.", file: "a.md", resumes: "conv-1"},
			{rule: "Rule one.", file: "a.md", resumes: "conv-1"}, {file: "a.md"}}},
		"a local command first": {steps: []step{{rule: "Rule one.", file: "a.md", prompt: "/cost"}, {rule: "Rule one.", file: "a.md", resumes: "conv-1"}, {rule: "Rule one.", file: "a.md", resumes: "conv-1"}, {rule: "Rule two.", file: "a.md"}}},
		"cleared": {steps: []step{{rule: "Rule one.", file: "a.md"}, {rule: "Rule one.", file: "a.md", prompt: "/clear", resumes: "conv-1"}, {rule: "Rule one.", file: "a.md", resumes: "conv-2"},
			{rule: "Rule one.", file: "a.md", resumes: "conv-2", asked: true}, {rule: "Rule two.", file: "a.md"}, {rule: "Rule two.", file: "a.md", resumes: "conv-3"}}},
		"cleared, then changed": {steps: []step{{rule: "Rule one."}, {rule: "Rule one.", prompt: "/clear", resumes: "conv-1"}, {rule: "Rule two."}}},
		"its AGENTS.md": {only: "claude", steps: []step{{rule: "Rule one.", doc: "Doc one."}, {rule: "Rule one.", doc: "Doc one.", compacts: true, resumes: "conv-1"}, {rule: "Rule one.", doc: "Doc one.", resumes: "conv-1"},
			{rule: "Rule one.", doc: "Doc two."}, {rule: "Rule one.", doc: "Doc two.", resumes: "conv-2"}}},
		"two ids, back and forth": {steps: []step{{rule: "Rule one."}, {rule: "Rule one.", prompt: "/clear", resumes: "conv-1"}, {rule: "Rule one.", prompt: "/go to conv-1", resumes: "conv-2"},
			{rule: "Rule one.", resumes: "conv-1"}, {rule: "Rule one.", prompt: "/go to conv-2", resumes: "conv-1"}, {rule: "Rule one.", resumes: "conv-2"},
			{rule: "Rule one.", prompt: "/go to conv-1", resumes: "conv-2"}, {rule: "Rule two."}}},
		"one turn id, two runs":               {steps: []step{{rule: "Rule one."}, {rule: "Rule one.", twice: true, resumes: "conv-1"}, {rule: "Rule two.", twice: true}, {rule: "Rule one."}, {rule: "Rule one.", resumes: "conv-3"}}},
		"begun in a terminal":                 {begun: "terminal", steps: []step{{rule: "Rule one.", resumes: "conv-1"}, {rule: "Rule two.", resumes: "conv-1"}, {resumes: "conv-1"}}},
		"begun in a terminal, then compacted": {begun: "terminal", steps: []step{{rule: "Rule one.", compacts: true, resumes: "conv-1"}, {rule: "Rule one.", resumes: "conv-1"}, {rule: "Rule two.", resumes: "conv-1"}}},
		"begun in a terminal, then cleared": {begun: "terminal", only: "claude", steps: []step{{rule: "Rule one.", resumes: "conv-1"},
			{prompt: "/clear", resumes: "conv-1"}, {resumes: "conv-2"}, {rule: "Rule one.", resumes: "conv-2"}}},
		"an incomplete record":           {begun: "unrecorded", steps: []step{{rule: "Rule two."}, {rule: "Rule two.", resumes: "conv-2"}}},
		"a file of the agent's renamed":  {steps: []step{{rule: "Rule one.", file: "old.md"}, {rule: "Rule one.", file: "new.md"}, {rule: "Rule one.", file: "new.md", resumes: "conv-2"}}},
		"a file of the agent's added":    {steps: []step{{rule: "Rule one."}, {rule: "Rule one.", file: "new.md"}}},
		"a file of the agent's removed":  {steps: []step{{rule: "Rule one.", file: "old.md"}, {rule: "Rule one."}}},
		"the same facts after a restart": {steps: []step{{rule: "Rule one.", file: "old.md"}, {rule: "Rule one.", file: "old.md", restarted: true, resumes: "conv-1"}}},
		"its config has its own": {config: "developer_instructions = \"mine\"\n", only: "codex", steps: []step{
			{rule: "Rule one."}, {rule: "Rule one.", asked: true, resumes: "conv-1"}, {rule: "Rule two."}, {rule: "Rule two.", resumes: "conv-2"}, {}, {resumes: "conv-3"}}},
		"its config has its own, compacted": {config: "developer_instructions = \"mine\"\n", only: "codex", steps: []step{
			{rule: "Rule one."}, {rule: "Rule one.", compacts: true, resumes: "conv-1"}, {rule: "Rule one.", resumes: "conv-1"}, {rule: "Rule one.", asked: true, resumes: "conv-1"}}},
		"too wide for an argument": {only: "codex", steps: []step{
			{rule: "Rule one." + wide}, {rule: "Rule one." + wide, resumes: "conv-1"}, {rule: "Rule one." + wide, compacts: true, resumes: "conv-1"}, {rule: "Rule one." + wide, resumes: "conv-1"}, {rule: "Rule two." + wide}, {rule: "Rule three."}}},
	} {
		for _, h := range []string{"claude", "codex"} {
			if c.only != "" && c.only != h {
				continue
			}
			t.Run(name+"/"+h, func(t *testing.T) {
				t.Parallel()
				homes := t.TempDir()
				tool := filepath.Join(homes, "tool")
				if err := os.WriteFile(tool, []byte(resumeScript), 0o700); err != nil {
					t.Fatal(err)
				}
				var cfg Config
				e, st := scriptEngine(t, "", func(c *Config) {
					c.Wire = func(string, string, Access) (Launch, error) { return Launch{Path: tool}, nil }
					c.Personal, c.AgentHomes, c.HomesMade = true, filepath.Join(homes, "agents"), filepath.Join(homes, "made")
					cfg = *c
				})
				folder := realDir(t)
				read := func(f string) string {
					t.Helper()
					b, err := os.ReadFile(filepath.Join(folder, f))
					if err != nil {
						t.Fatalf("%v: %s", err, turnRecord(t, st, ""))
					}
					return string(b)
				}
				if c.config != "" {
					if err := os.MkdirAll(filepath.Join(folder, ".codex"), 0o700); err != nil {
						t.Fatal(err)
					}
					if err := os.WriteFile(filepath.Join(folder, ".codex", "config.toml"), []byte(c.config), 0o600); err != nil {
						t.Fatal(err)
					}
				}
				r := Request{NewSession: "s1", Made: c.begun == "", Harness: h, Folder: folder, Access: harness.API, StandIn: "abs_test", Token: "abr_test-token", APIURL: "http://127.0.0.1:1",
					AgentID: "a_0123456789abcdef", AgentName: "B", AgentHome: true, AgentLogin: harness.AgentLoginNone}
				if c.begun != "" {
					turn, said := "", "Rule one. You are the AgentBus agent"
					if c.begun == "terminal" {
						said = ""
					} else {
						turn = "t_first"
						if _, _, err := st.Append(event.Event{ID: "e2", Kind: event.TurnStarted, Session: "s1", Turn: turn, Harness: h, Folder: folder, Text: "work 0"}); err != nil {
							t.Fatal(err)
						}
					}
					for _, ev := range []event.Event{
						{ID: "e1", Kind: event.RunStarted, Session: "s1", Turn: turn, Hold: "hold_1", Harness: h, Folder: folder, AgentHome: r.AgentID},
						{ID: "e3", Kind: event.RunEnded, Session: "s1", Turn: turn, Hold: "hold_1", ResumeID: "conv-1"},
					} {
						if _, _, err := st.Append(ev); err != nil {
							t.Fatal(err)
						}
					}
					for f, text := range map[string]string{"kept-conv-1": said, "said-conv-1": "work 0"} {
						if err := os.WriteFile(filepath.Join(folder, f), []byte(text), 0o600); err != nil {
							t.Fatal(err)
						}
					}
				}
				// A run's end stops every process on the machine that carries its turn's id
				// (ending.finish), so no other test's child may have this one: not the
				// other harness's beside it, nor one of another run of the tests.
				twice := "t_" + randomHex(8)
				for i, s := range c.steps {
					if i > 0 || c.begun != "" {
						r.NewSession, r.Session, r.Folder = "", "s1", ""
					}
					if s.restarted {
						e.StopAll()
						var err error
						if e, err = New(cfg); err != nil {
							t.Fatal(err)
						}
						t.Cleanup(e.StopAll)
					}
					r.AgentDescription, r.Prompt, r.Rules, r.Origin, r.Turn, r.Files = "Builds.", "work "+strconv.Itoa(i), nil, nil, "", nil
					if s.twice {
						r.Turn = twice
					}
					if s.file != "" {
						ht := withFiles(homeTurn{}, map[string]string{s.file: "x"})
						r.Files, r.File = ht.files, ht.file
					}
					files := map[string]string{}
					if s.compacts {
						files["compacts"] = ""
					}
					if s.doc != "" {
						files[FolderDoc], files["CLAUDE.md"] = s.doc, "The person's."
					}
					for f, text := range files {
						if err := os.WriteFile(filepath.Join(folder, f), []byte(text), 0o600); err != nil {
							t.Fatal(err)
						}
					}
					if s.role != "" {
						r.AgentDescription = s.role
					}
					if s.prompt != "" {
						r.Prompt = s.prompt
					}
					if s.rule != "" {
						r.Rules = []Rules{{"key_a", s.rule}}
					}
					if s.asked {
						r.Origin = &event.Origin{Kind: event.OriginAsked, Session: "s0", Turn: "t_0"}
					}
					turn, err := e.Start(r)
					if err != nil {
						t.Fatal(err)
					}
					if end := turn.Ended(); end.ExitCode != 0 {
						t.Fatalf("turn %d: the tool ended with %d: %s", i+1, end.ExitCode, turnRecord(t, st, turn.ID))
					}
					_, began, added := record(t, st, turn.ID)
					message, call := read("message"), read("call")
					if s.twice && began.Text != r.Prompt { // its second run: the record keeps the first one's turn.started
						began.Continuity, began.Text, began.Context = "", r.Prompt, strings.TrimSuffix(message, r.Prompt)
						if s.resumes == "" {
							began.Continuity = ByTranscript
						}
					}
					if v, ok := strings.CutPrefix(call, "developer_instructions="); ok {
						q, err := strconv.QuotedPrefix(v)
						if err != nil {
							t.Fatal(err)
						}
						text, _ := strconv.Unquote(q)
						call = text + "\n" + v[len(q):]
					}
					at := "turn " + strconv.Itoa(i+1)
					if got := read("resumed"); got != s.resumes || (began.Continuity == ByResume) != (s.resumes != "") {
						t.Fatalf("%s: goes on with %q by %q, want %q", at, got, began.Continuity, s.resumes)
					}
					if began.Text != r.Prompt || message != began.Context+r.Prompt {
						t.Errorf("%s: text %q, message %.300q", at, began.Text, message)
					}
					kinds := map[string]int{}
					for _, p := range added {
						kinds[p.Kind]++
						// The tool server's own are not the fake's to give.
						if p.Kind != event.AddedMCPInstructions && call != "" && !strings.Contains(call, p.Text) {
							t.Errorf("%s: context.added names what its call does not hold: %q", at, p.Text)
						}
					}
					terminal := c.begun == "terminal"
					// A turn is given the same as it was at the conversation's start. Only a
					// bare command in a terminal's session, under no rules, goes without.
					if untold := terminal && call == ""; (kinds[event.AddedInstructions] == 0) != untold || (kinds[event.AddedAgentsMD] == 1) != (s.doc != "") || kinds[event.AddedMCPInstructions] != 1 ||
						!terminal && (kinds[event.AddedAskedBy] == 1) != s.asked {
						t.Errorf("%s: added %+v", at, added)
					}
					if call == "" {
						if began.Context != "" {
							t.Errorf("%s: a command of the tool's own, told %q", at, began.Context)
						}
						continue
					}
					told := toldText(r.Rules, "B", r.AgentDescription)
					byMessage := terminal || c.config != "" || strings.Contains(s.rule, wide)
					where, text := "its call", call
					if byMessage { // earlier messages stay in the call, so each tells it once
						where, text = "its message", message
						if len(r.Rules) == 0 {
							told = noRulesNow + "\n\n" + told
						}
						if !strings.HasPrefix(message, contextText(toldNow+"\n\n"+told)) {
							t.Errorf("%s: its message does not open with what holds now: %.300q", at, message)
						}
					}
					if strings.Count(text, told) != 1 || strings.Count(text, "You are the AgentBus agent") != 1 || strings.Count(text, "Rule ") != len(r.Rules) ||
						strings.Contains(text, "Old.") != strings.Contains(s.role, "Old.") {
						t.Errorf("%s: %s does not hold what holds now, once and alone: %.2000q", at, where, text)
					}
					if strings.Count(call, "Your files") != len(r.Files) || !strings.Contains(call, s.file) || strings.Count(call, "Doc ") != kinds[event.AddedAgentsMD] || !strings.Contains(call, s.doc) {
						t.Errorf("%s: its call does not name the files it has: %.2000q", at, call)
					}
					if !byMessage && strings.Count(call, "You run in AgentBus, in session s1. Your") != 1 || terminal && read("flag") != "" {
						t.Errorf("%s: its call does not hold its own facts once, or a terminal's got the flag: %.2000q", at, call)
					}
					if s.resumes == "" {
						if i > 0 && (began.Continuity != ByTranscript || !strings.Contains(message, "Turn 1, the person to")) {
							t.Errorf("%s: the earlier turns are not in its message, by %q: %.300q", at, began.Continuity, message)
						}
						continue
					}
					if strings.Contains(message, "session s0") != s.asked || !byMessage && (began.Context == "") == s.asked {
						t.Errorf("%s: resumed, its message tells %q", at, began.Context)
					}
				}
			})
		}
	}
}

// A session begun in a terminal holds its conversation in the tool's own resume alone,
// and AgentBus told it nothing as it began. So it goes on by that resume, and each turn
// is told what holds now in its message, also after a change.
func TestASessionBegunOutsideGoesOnAndIsTold(t *testing.T) {
	for _, h := range []string{"claude", "codex"} {
		t.Run(h, func(t *testing.T) {
			e, st := scriptEngine(t, `cat > message; echo "$@" > args`, func(c *Config) { c.Personal = true })
			folder := realDir(t)
			for _, ev := range []event.Event{
				{ID: "e1", Kind: event.RunStarted, Session: "term", Hold: "hold_1", Harness: h, Folder: folder},
				{ID: "e2", Kind: event.RunEnded, Session: "term", Hold: "hold_1", ResumeID: "conv-1"},
			} {
				if _, _, err := st.Append(ev); err != nil {
					t.Fatal(err)
				}
			}
			for _, rule := range []string{"Rule one.", "Rule two.", ""} {
				r := Request{Session: "term", Harness: h, Prompt: "go on", AgentID: "a_0123456789abcdef", AgentName: "B", AgentDescription: "Builds."}
				held := noRulesNow
				if rule != "" {
					r.Rules, held = []Rules{{"key_a", rule}}, rule
				}
				turn, err := e.Start(r)
				if err != nil {
					t.Fatal(err)
				}
				turn.Ended()
				_, began, added := record(t, st, turn.ID)
				message, _ := os.ReadFile(filepath.Join(folder, "message"))
				args, _ := os.ReadFile(filepath.Join(folder, "args"))
				if began.Continuity != ByResume || !strings.Contains(string(args), "conv-1") || string(message) != began.Context+"go on" {
					t.Fatalf("%q: by %q, args %s, message %q", rule, began.Continuity, args, message)
				}
				for _, w := range []string{toldNow, held, "Builds.", folder} {
					if !strings.Contains(began.Context, w) {
						t.Errorf("%q: not told %q: %q", rule, w, began.Context)
					}
				}
				if len(added) != 1 || added[0].Text != began.Context {
					t.Errorf("%q: context.added is %+v", rule, added)
				}
			}
		})
	}
}

// A line that is a command of Claude Code's own stays one on a resume: who asked is
// not put before it, and the record says so.
func TestAnAskedCommandOnAResume(t *testing.T) {
	c, _ := harness.Get("claude")
	if first, why := askedFirst(c, "Another agent asked.", "/review it"); first != "" || !strings.Contains(why, "not told who asked") {
		t.Errorf("first %q, why %q", first, why)
	}
	if first, why := askedFirst(c, "", "/review it"); first != "" || why != "" {
		t.Errorf("with nothing to tell: first %q, why %q", first, why)
	}
}

// An Antigravity turn that goes without its role says too that rules told earlier may
// seem to hold still, when its conversation had earlier turns.
func TestAntigravityNotToldThatRulesEnded(t *testing.T) {
	e, st := scriptEngine(t, `echo '{"event":"result","result":{"conversation_id":"cid-1","status":"SUCCESS"}}'`, func(c *Config) { c.Personal = true })
	r := Request{NewSession: "s1", Harness: "agy", Folder: realDir(t), Access: harness.API, StandIn: "abs_test",
		AgentID: "a_0123456789abcdef", AgentName: "B", AgentDescription: "Builds.", Prompt: "/plan it"}
	const ended = "nor that any rules it was told earlier in this conversation have ended"
	for i, rules := range [][]Rules{nil, {{"key_a", "Rule one."}}, nil} {
		r.Rules = rules
		turn, err := e.Start(r)
		if err != nil {
			t.Fatal(err)
		}
		turn.Ended()
		_, began, _ := record(t, st, turn.ID)
		said := strings.Join(began.Unkept, "\n")
		if strings.Contains(said, "not told its agent's role") != (rules == nil) || strings.Contains(said, ended) != (i == 2) {
			t.Errorf("turn %d, continuity %q: unkept %q", i+1, began.Continuity, began.Unkept)
		}
		r.NewSession, r.Session, r.Folder = "", "s1", ""
	}
}

// The limit of agy's message counts all of it, the rules and the role ahead of the
// prompt too: a turn at the limit gets it whole, and one byte more starts no agy.
func TestAntigravityLimitCountsTheWholeMessage(t *testing.T) {
	const limit = 190_000
	c := toldTurn{harness: "agy", rules: []Rules{{"key_a", "Top rule."}}, role: "Builds."}
	first := notice.Told(toldNow + "\n\n" + toldText(c.rules, "B", c.role))
	for _, over := range []int{0, 1} {
		e, st := toldEngine(t)
		folder := realDir(t)
		c.prompt = strings.Repeat("p", limit+over-len(first))
		turn, err := c.start(t, e, "s1", folder)
		if over == 0 {
			if err != nil {
				t.Fatal(err)
			}
			turn.Ended()
			b, err := os.ReadFile(filepath.Join(folder, "stdin"))
			if text, _ := agyText(b); err != nil || text != first+c.prompt {
				t.Errorf("at the limit agy got %d bytes, %v", len(text), err)
			}
			continue
		}
		var no *Refusal
		if !errors.As(err, &no) || !strings.Contains(no.Msg, "190001 bytes") || !strings.Contains(no.Msg, "at most 190000") || !strings.Contains(no.Msg, "the rules") {
			t.Errorf("a prompt of %d bytes, 190001 with what comes before it: %v", len(c.prompt), err)
		}
		if _, err := os.Stat(filepath.Join(folder, "args")); err == nil {
			t.Error("the refused turn started agy")
		}
		if recs, err := st.After(0, store.Filter{}, 1); err != nil || len(recs) != 0 {
			t.Errorf("the refused turn is in the record: %d, %v", len(recs), err)
		}
	}
}

// With no rules no turn stops for what it is told: an agent with a file
// below AGENTS.md or GEMINI.md runs, its home holds its own files only, and a prompt
// that leaves no room for the role in agy's message, or is a command of agy's own,
// goes without it, which its record says.
func TestNoRulesStopNoTurn(t *testing.T) {
	for name, c := range map[string]toldTurn{
		"opencode":                  {harness: "opencode", files: map[string]string{"AGENTS.md/note.md": "x"}},
		"agy":                       {harness: "agy", files: map[string]string{"GEMINI.md/note.md": "x"}},
		"agy, a large file":         {harness: "agy", files: map[string]string{"GEMINI.md": strings.Repeat("x", 30000)}},
		"agy, a command of its own": {harness: "agy", role: "Builds.", prompt: "/plan it"},
		"agy, a long prompt":        {harness: "agy", role: strings.Repeat("r", 16000), prompt: strings.Repeat("p", 180000)},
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
