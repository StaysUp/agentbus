package run

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/harness"
	"github.com/staysup/agentbus/settings"
)

func TestIDScanner(t *testing.T) {
	const id = "11111111-2222-3333-4444-555555555555"
	result := `{"type":"result","result":"hi","session_id":"` + id + `"}`
	big := `{"type":"result","result":"` + strings.Repeat("a", MaxStdoutLine) + `","session_id":"` + id + `"}`
	for _, tc := range []struct {
		name, agent string
		writes      []string
		want        string
	}{
		{"claude whole", "claude", []string{result + "\n"}, id},
		{"claude split across writes, no final newline", "claude", []string{result[:10], result[10:30], result[30:]}, id},
		{"claude line over the bound is skipped", "claude", []string{big + "\n"}, ""},
		{"a line after a skipped one still counts", "claude", []string{big + "\n" + result + "\n"}, id},
		{"claude takes only the result type", "claude", []string{result + "\n" + `{"type":"assistant","session_id":"other-1"}` + "\n"}, id},
		{"claude ignores codex's shape", "claude", []string{`{"type":"thread.started","thread_id":"` + id + `"}` + "\n"}, ""},
		{"codex takes the first thread.started", "codex", []string{`{"type":"thread.started","thread_id":"` + id + `"}` + "\n" +
			`{"type":"thread.started","thread_id":"other"}` + "\n"}, id},
		{"codex ignores claude's shape", "codex", []string{result + "\n"}, ""},
		{"an id not shaped like one", "claude", []string{`{"type":"result","session_id":"-x"}` + "\n"}, ""},
		{"an id with a slash", "claude", []string{`{"type":"result","session_id":"a/b"}` + "\n"}, ""},
	} {
		s := &idScanner{harness: hn(tc.agent)}
		for _, w := range tc.writes {
			if n, err := s.Write([]byte(w)); n != len(w) || err != nil {
				t.Fatalf("%s: Write %d %v", tc.name, n, err)
			}
		}
		if got := s.ID(); got != tc.want {
			t.Errorf("%s: %q, want %q", tc.name, got, tc.want)
		}
		if cap(s.line) > MaxStdoutLine+64<<10 {
			t.Errorf("%s: held %d bytes", tc.name, cap(s.line))
		}
	}
}

// Every turn of a session gets the same instructions, naming that session,
// through the agent's own instruction flag and never inside the prompt: own
// replay and the vendor's prompt cache need the text the same on every turn.
// The default names the session and the turn's mode, and points to the tools
// and the guide for the rest.
func TestInstructionsDefault(t *testing.T) {
	e := &Engine{}
	got, err := e.instructions("abc")
	if err != nil {
		t.Fatal(err)
	}
	got = withTurn(got, settings.ModeCopy, true)
	want := "You work through AgentBus, in session abc. " + settings.ModeText(settings.ModeCopy) + "\n" + settings.ToolsText()
	if got != want {
		t.Fatalf("instructions\n got %q\nwant %q", got, want)
	}
	if strings.Contains(got, "$") || strings.Contains(got, "{") {
		t.Errorf("instructions name a variable or a place left unfilled:\n%s", got)
	}
	for _, resume := range []string{"", "r-1"} {
		a := turnArgs(hn("claude"), got, resume, "", Writes{}, settings.Policy{}, "hi")
		// claude reads the prompt on stdin (harness.StdinPrompter).
		if i := slices.Index(a, "--append-system-prompt"); i < 0 || a[i+1] != want || slices.Contains(a, "hi") {
			t.Errorf("claude resume %q: %q", resume, a)
		}
		a = turnArgs(hn("codex"), got, resume, "", Writes{}, settings.Policy{}, "hi")
		if i := slices.Index(a, "developer_instructions="+quoteTOML(want)); i < 1 || a[i-1] != "-c" || a[len(a)-1] != "-" || slices.Contains(a, "hi") {
			t.Errorf("codex resume %q: %q", resume, a)
		}
	}
}

// A turn is told the mode of the workspace it runs in, and nothing untrue
// for it: a Direct turn hears nothing of a copy, a Copy or Sandbox turn
// nothing of edits landing at once. With the tools it is pointed to the
// guide; without them it is told it cannot reach AgentBus. Whether the turn
// may apply ([agent_api] apply) is no input of the text: the guide and
// call_api say it, so the text is the same with it on or off, and never
// offers applying or says the turn cannot.
func TestInstructionsFollowMode(t *testing.T) {
	base, err := (&Engine{}).instructions("abc")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		mode      string
		say, deny []string
	}{
		{settings.ModeDirect, []string{"Your mode is Direct", "the person's folder itself", "land there at once"},
			[]string{"copy", "Copy", "applied", "Sandbox", "rules decide"}},
		{settings.ModeCopy, []string{"Your mode is Copy", "your own copy of the person's folder", "only when applied"},
			[]string{"Direct", "at once", "folder itself", "Sandbox", "rules decide"}},
		{settings.ModeSandbox, []string{"Your mode is Sandbox", "your own copy of the person's folder", "only when applied", "rules decide each command and tool"},
			[]string{"Direct", "at once", "folder itself"}},
	} {
		for _, tools := range []bool{true, false} {
			got := withTurn(base, tc.mode, tools)
			for _, s := range tc.say {
				if !strings.Contains(got, s) {
					t.Errorf("%s, tools %v: lacks %q:\n%s", tc.mode, tools, s, got)
				}
			}
			// Never untrue for the mode, and never a fact the guide or a
			// tool owns: no route, no tool name, no apply rule.
			for _, s := range append(tc.deny, "/apply", "you cannot", "may apply", "/api/v0/", "run_command", "ask_agent", "review_turn", "{mode}", "{tools}") {
				if strings.Contains(got, s) {
					t.Errorf("%s, tools %v: says %q:\n%s", tc.mode, tools, s, got)
				}
			}
			if tools != strings.Contains(got, "call_api GET /docs/llms.txt") || tools == strings.Contains(got, "no AgentBus tools") {
				t.Errorf("%s, tools %v: how it reaches AgentBus:\n%s", tc.mode, tools, got)
			}
			if n := strings.Count(got, "\n"); tools && n != 2 || !tools && n != 1 {
				t.Errorf("%s, tools %v: %d lines:\n%s", tc.mode, tools, n+1, got)
			}
		}
	}
}

// Two turns of one session get the same text, byte for byte, read from the
// store each time: own replay and the vendor's prompt cache rely on it.
func TestInstructionsSameAcrossTurns(t *testing.T) {
	e := &Engine{cfg: Config{Settings: settings.NewFiles(t.TempDir())}}
	turn := func() string {
		got, err := e.instructions("s1")
		if err != nil {
			t.Fatal(err)
		}
		return joinText(agentText("Reviewer", "Reviews Go changes."), withTurn(got, settings.ModeSandbox, true))
	}
	if first, second := turn(), turn(); first != second || !strings.Contains(first, "in session s1") {
		t.Errorf("turns differ:\n%q\n%q", first, second)
	}
}

// instructions.md is the text: {session} filled in, trailing space cut; an
// empty file gives none; a missing one the default; one that cannot be used
// is an error that names no path.
func TestInstructionsFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), settings.InstructionsFile)
	e := &Engine{cfg: Config{Settings: settings.NewFiles(filepath.Dir(path))}}
	if got, err := e.instructions("s1"); err != nil || !strings.Contains(got, "in session s1") || !strings.Contains(withTurn(got, settings.ModeCopy, true), "Your mode is Copy") {
		t.Fatalf("missing: %q %v", got, err)
	}
	for _, tc := range []struct{ file, want string }{
		{"Be brief. Session {session}.\n\n", "Be brief. Session s1."},
		{"", ""},
		{"  \n", ""},
	} {
		if err := os.WriteFile(path, []byte(tc.file), 0o600); err != nil {
			t.Fatal(err)
		}
		if got, err := e.instructions("s1"); err != nil || got != tc.want {
			t.Errorf("%q: %q %v, want %q", tc.file, got, err, tc.want)
		}
	}
	for _, tc := range []struct{ file, want string }{
		{strings.Repeat("a", settings.MaxInstructions+1), "over 64 KiB"},
		{"a\x00b", "NUL"},
		{"a\xffb", "UTF-8"},
	} {
		if err := os.WriteFile(path, []byte(tc.file), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := e.instructions("s1"); err == nil || !strings.Contains(err.Error(), tc.want) || strings.Contains(err.Error(), path) {
			t.Errorf("%.20q: %v, want %q", tc.file, err, tc.want)
		}
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(path+".gone", path); err != nil {
		t.Fatal(err)
	}
	if _, err := e.instructions("s1"); err == nil || !strings.Contains(err.Error(), "link") {
		t.Errorf("a dangling link: %v", err)
	}
}

// turnEnv passes none of AgentBus's variables from the runner's environment:
// not a main token the person exported, the service's address, who asked,
// or the data folder AGENTBUS_HOME names. The run adds
// the turn's own key after (TestTurnKeyEveryHarness). PATH is the runner's
// own, with nothing of AgentBus put first.
// A turn is told its saved agent's name, and its description when it has
// one; a turn with no saved agent is told nothing.
func TestAgentText(t *testing.T) {
	if got, want := agentText("Reviewer", "Reviews Go changes.\n"), "You are the AgentBus agent \"Reviewer\". What you are for: Reviews Go changes."; got != want {
		t.Errorf("with a description: %q, want %q", got, want)
	}
	for _, d := range []string{"", " \n"} {
		if got, want := agentText("Reviewer", d), `You are the AgentBus agent "Reviewer".`; got != want {
			t.Errorf("description %q: %q, want %q", d, got, want)
		}
	}
	if got := agentText("", "Reviews Go changes."); got != "" {
		t.Errorf("no saved agent: %q", got)
	}
}

func TestTurnEnv(t *testing.T) {
	parent := []string{"A=1", "AGENTBUS_TOKEN=main", "AGENTBUS_URL=x", "AGENTBUS_ASKED_BY_SESSION=old",
		"AGENTBUS_ASKED_BY_TURN=old", "AGENTBUS_HOME=/data", "AGENTBUS_VERSION=0.6.12",
		"AGENTBUS_SOMETHING_ELSE=set", "PATH=/usr/bin:/bin"}
	if got := turnEnv(nil, parent); strings.Join(got, " ") != "A=1 PATH=/usr/bin:/bin" {
		t.Errorf("turnEnv: %v", got)
	}
	if got := turnEnv([]string{"B=2", "AGENTBUS_TOKEN=w"}, parent); strings.Join(got, " ") != "B=2" {
		t.Errorf("turnEnv of the wire's env: %v", got)
	}
}

// The line names who asked, and with tools the asking turn's diff and its
// session's turns through call_api; nothing for a turn nobody asked for. A
// turn token may always read its own request tree, so there is no setting
// that leaves it out. It names no variable and no program.
func TestAskedLine(t *testing.T) {
	o := &event.Origin{Kind: event.OriginAsked, Session: "s1", Turn: "t_1"}
	line := askedLine(askedBy(o), true, false)
	for _, want := range []string{"session s1, turn t_1", `call_api GET "/api/v0/turns/t_1/changes?session=s1"`, `call_api GET "/api/v0/turns?session=s1"`} {
		if !strings.Contains(line, want) {
			t.Errorf("line lacks %q: %s", want, line)
		}
	}
	if line := askedLine(askedBy(o), false, false); line != "Another agent asked for this work, from session s1, turn t_1." {
		t.Errorf("no tools: %s", line)
	}
	// Apart, in a workspace made for the ask: what its folder holds, and no
	// read of the asker's session, which its token does not reach.
	apart := askedLine(askedBy(o), true, true)
	if !strings.Contains(apart, "holds that agent's work as it was when it asked") || strings.Contains(apart, "call_api") {
		t.Errorf("apart: %s", apart)
	}
	for _, line := range []string{line, askedLine(askedBy(o), false, false), apart} {
		if strings.Contains(line, "AGENTBUS_") || strings.Contains(line, "agentbus-api") || strings.Contains(line, "curl") {
			t.Errorf("the line names the shell path: %s", line)
		}
	}
	for _, o := range []*event.Origin{nil, {Kind: event.OriginResult, Session: "s1", Turn: "t_1"}, {Kind: event.OriginAsked, Session: "s1"}} {
		if line := askedLine(askedBy(o), true, true); line != "" {
			t.Errorf("%v: %s", o, line)
		}
	}
}

// No turn's rules carry an AgentBus program: the whole Bash tool is allowed,
// so the gateway is the one gate for shell, and the person's lists are as
// they wrote them.
func TestNoAPIClientRule(t *testing.T) {
	own := settings.Policy{Allow: []string{"go test"}, Forbid: []string{"git push"}}
	a := turnArgs(hn("claude"), "", "", "", Writes{}, own, "hi")
	got := strings.Join(a, " ")
	if !strings.Contains(got, "Bash") || strings.Contains(got, "Bash(") || strings.Contains(got, "agentbus-api") {
		t.Errorf("want the whole Bash tool allowed and no per-command Bash rule: %s", got)
	}
}

// hn is the registered harness name.
func hn(name string) harness.Harness {
	h, ok := harness.Get(name)
	if !ok {
		panic("no harness " + name)
	}
	return h
}

// quoteTOML is a TOML basic string, as codex's -c value is quoted.
func quoteTOML(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

// Codex review, P1 (2026-12-04): git's own variables in the runner's
// environment (GIT_DIR, GIT_WORK_TREE, GIT_CONFIG_*) reached a turn and a
// command, and git there wrote into the repo they named, the person's,
// whatever copy it ran in. None passes; a name that only starts like one does.
func TestNoGitVariablePasses(t *testing.T) {
	parent := []string{"A=1", "GIT_DIR=/person/.git", "GIT_WORK_TREE=/person", "GIT_COMMON_DIR=/person/.git",
		"GIT_INDEX_FILE=/person/.git/index", "GIT_OBJECT_DIRECTORY=/person/.git/objects", "GIT_CONFIG_COUNT=1",
		"GIT_CONFIG_KEY_0=core.worktree", "GIT_CONFIG_VALUE_0=/person", "GIT_CONFIG_PARAMETERS='core.hooksPath'='/x'",
		"GITHUB_TOKEN=keep", "MYGIT_DIR=keep"}
	want := "A=1 GITHUB_TOKEN=keep MYGIT_DIR=keep"
	if got := turnEnv(nil, parent); strings.Join(got, " ") != want {
		t.Errorf("turn: %v", got)
	}
	if got := commandEnv(parent, "/d"); strings.Join(got, " ") != want+" PWD=/d" {
		t.Errorf("command: %v", got)
	}
}

// A model name's shape is scoped to the access (ModelShapeFor): an argument
// harness takes it as the value of --model and never a leading slash (the
// argument parsing of some programs, Windows ones among them, reads /flag
// as a flag), while a local model endpoint's
// provider sends the name in the request body and may be given one, as
// llama.cpp's server names the .gguf file it serves.
func TestCheckModelShapeIsAccessScoped(t *testing.T) {
	const path = "/Users/jane/models/qwen2.gguf"
	for _, access := range []string{"", "subscription", "openrouter", "api", "xai"} {
		if got := CheckModel(path, access); !strings.HasPrefix(got, "model must match ") {
			t.Errorf("access %q took a leading slash: %q", access, got)
		}
		if got := CheckModel("qwen3:30b-q4_k_m", access); got != "" {
			t.Errorf("access %q refused a plain name: %q", access, got)
		}
	}
	if got := CheckModel(path, "local"); got != "" {
		t.Errorf("a local provider refused an absolute path: %q", got)
	}
	if got := CheckModel("--tools", "local"); !strings.HasPrefix(got, "model must match ") {
		t.Errorf("a local provider took a flag-shaped model: %q", got)
	}
	if ModelShapeFor("local") != LocalModelShape || ModelShapeFor("openrouter") != ModelShape {
		t.Error("ModelShapeFor picked the wrong shape")
	}
}
