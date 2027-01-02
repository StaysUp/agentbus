//go:build integration

package main

// The launch golden pins what each harness's child is started with: its
// arguments, its environment, its folder, how the turn continues its session,
// the resume id read back from its output, and the refusals. It drives the
// engine through the service's own Wire, so it pins the whole path from a
// request to the child, whichever package holds each part.
// Run with -update-launch to rewrite testdata/launch.golden.

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/harness"
	"github.com/staysup/agentbus/homefiles"
	"github.com/staysup/agentbus/notice"
	"github.com/staysup/agentbus/proctag"
	"github.com/staysup/agentbus/racetest"
	engine "github.com/staysup/agentbus/run"
	"github.com/staysup/agentbus/settings"
	"github.com/staysup/agentbus/store"
)

var updateLaunch = flag.Bool("update-launch", false, "rewrite testdata/launch.golden")

// launchDirEnv, set, makes the test binary a fake agent that records how it
// was started (fakeLaunch).
const launchDirEnv = "ABTEST_LAUNCH_DIR"

// fakeLaunch writes its arguments, environment and folder to the next free
// <dir>/<n>.json, prints a resume id in each harness's shape, and exits 0.
func fakeLaunch(dir string) {
	n := 0
	for ; ; n++ {
		if _, err := os.Stat(filepath.Join(dir, strconv.Itoa(n)+".json")); err != nil {
			break
		}
	}
	cwd, _ := os.Getwd()
	in, _ := io.ReadAll(os.Stdin)
	b, _ := json.Marshal(fakeReport{Args: os.Args[1:], Env: os.Environ(), Cwd: cwd, Stdin: string(in), Files: argFiles(os.Args[1:]), Got: fakeConversation(dir, n, os.Args[1:], string(in))})
	p := filepath.Join(dir, strconv.Itoa(n)+".json")
	os.WriteFile(p+".tmp", b, 0o600)
	os.Rename(p+".tmp", p)
	fmt.Printf(`{"type":"thread.started","thread_id":"tid-%d"}`+"\n", n)
	fmt.Printf(`{"type":"result","session_id":"sid-%d"}`+"\n", n)
	fmt.Printf(`{"event":"result","result":{"conversation_id":"cid-%d","status":"SUCCESS"}}`+"\n", n)
	fmt.Printf(`{"type":"step_start","sessionID":"ses_%012xLaunchFake%04d"}`+"\n", n, n)
	os.Exit(0)
}

// fakeModelCall is what a model call of a turn holds of what it was told: the
// instructions, and the conversation's messages, the turn's own last.
type fakeModelCall struct {
	Instructions string
	Messages     []string
}

// fakeConversation is the model call of turn n, and keeps it for a later turn that
// resumes it. As the real tools do, a resumed conversation keeps the instructions it
// began with, whatever the flag says now (Claude Code 2.1.330 to 2.1.358 and codex-cli
// 0.164.0, 2027-01-01).
func fakeConversation(dir string, n int, args []string, stdin string) (c fakeModelCall) {
	file := func(id string) string { return filepath.Join(dir, "conversation-"+id) }
	message, resumed := stdin, ""
	for i, a := range args {
		if id := regexp.MustCompile(`^(?:[st]id-|cid-|ses_[0-9a-f]{12}LaunchFake0*)([0-9]+)$`).FindStringSubmatch(a); id != nil {
			resumed = id[1]
		}
		if v, ok := strings.CutPrefix(a, "developer_instructions="); ok {
			c.Instructions, _ = strconv.Unquote(v)
		}
		if i > 0 && args[i-1] == "--append-system-prompt-file" {
			b, _ := os.ReadFile(a)
			c.Instructions = string(b)
		}
		if a == "--input-format" {
			message = agyText(stdin)
		}
	}
	if resumed != "" {
		c = fakeModelCall{}
		b, err := os.ReadFile(file(resumed))
		if err != nil || json.Unmarshal(b, &c) != nil {
			panic("no conversation " + resumed)
		}
	}
	c.Messages = append(c.Messages, message)
	b, _ := json.Marshal(c)
	os.WriteFile(file(strconv.Itoa(n)), b, 0o600)
	return c
}

type launchCase struct {
	name        string
	env         []string // more of the service's environment
	missing     bool     // no binary on PATH
	replay      bool     // own replay on (a stub ReplayBase)
	oddFolder   bool     // a folder with a comma in its name
	dataInside  bool     // the turn's folder holds the data folder
	codexConfig bool     // developer_instructions in ~/.codex/config.toml
	homes       bool     // each session in a home of its own (engine.Config.Homes)
	agentsMD    bool     // the folder has an AGENTS.md
	claudeMD    string   // and a CLAUDE.md: "link" to AGENTS.md, or "own" text
	agentHomes  bool     // the runner keeps agents' homes (engine.Config.AgentHomes)
	turns       []engine.Request
}

func TestLaunchGolden(t *testing.T) {
	t.Parallel()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	// Every turn carries the token control made for its job (jobs/tokens.go);
	// the engine makes none, and a turn with no token gets no AgentBus tools.
	// No control answers here: the tools an opencode turn outside the wall
	// allows by name (harness.ToolNamer).
	listed := func() ([]string, error) { return []string{"ask_agent", "call_api"}, nil }
	first := func(h string) engine.Request {
		return engine.Request{Harness: h, NewSession: "s1", Turn: "t_1", Prompt: "one", Token: "abr_test-token", APIURL: "http://127.0.0.1:8787", ToolNames: listed}
	}
	next := func(turn string) engine.Request {
		return engine.Request{Session: "s1", Turn: turn, Prompt: "next " + turn, Token: "abr_test-token", APIURL: "http://127.0.0.1:8787", ToolNames: listed}
	}
	with := func(r engine.Request, f func(*engine.Request)) engine.Request { f(&r); return r }
	asked := &event.Origin{Kind: event.OriginAsked, Session: "s0", Turn: "t_0"}
	or := func(r *engine.Request) { r.Access, r.KeyEnv = "openrouter", "OPENROUTER_API_KEY" }
	// A runner that holds no secret: the child's credential is the turn's
	// stand-in, and control's relay swaps in the real one. The turn token
	// is for control's API only, and never in a credential's place
	// (checkStandIn).
	relayed := func(r *engine.Request) { r.Token, r.StandIn = "abr_test-token", "abs_test-standin" }
	// A plan turn on a runner (0.6.11): no stand-in, the tool's own login on
	// the runner's machine, in its real home and never a session's own.
	ownLogin := func(r *engine.Request) { r.Token, r.OwnLogin = "abr_test-token", true }
	// access api there: control's relay adds the key set in Settings.
	apiKey := func(r *engine.Request) { relayed(r); r.Access = "api" }
	// An agent whose home is its own (agents' home agent), made from 0.7.8
	// on when login is set: its home is built from its own fields, with its
	// files, and holds nothing of the person's.
	agentHome := func(login string, texts map[string]string) func(*engine.Request) {
		files, bytes := map[string]homefiles.File{}, map[string]string{}
		for p, text := range texts {
			files[p] = homefiles.FileOf([]byte(text))
			bytes[files[p].Hash] = text
		}
		return func(r *engine.Request) {
			r.AgentID, r.AgentName, r.AgentHome, r.AgentLogin, r.Files = "a_0123456789abcdef", "Builder", true, login, files
			r.File = func(hash string) ([]byte, error) { return []byte(bytes[hash]), nil }
		}
	}
	both := func(fs ...func(*engine.Request)) func(*engine.Request) {
		return func(r *engine.Request) {
			for _, f := range fs {
				f(r)
			}
		}
	}
	files := map[string]string{"CLAUDE.md": "Package rules.\n", "memory/MEMORY.md": "- notes\n"}
	var cases []launchCase
	for _, h := range []string{"claude", "codex"} {
		cases = append(cases,
			launchCase{name: h + " subscription, then resume", turns: []engine.Request{first(h), next("t_2")}},
			launchCase{name: h + " model",
				turns: []engine.Request{with(first(h), func(r *engine.Request) { r.Model = "opus" })}},
			launchCase{name: h + " openrouter", env: []string{"OPENROUTER_API_KEY=test-key"},
				turns: []engine.Request{with(first(h), func(r *engine.Request) { or(r); r.Model = "deepseek/deepseek-v4.1-flash" })}},
			launchCase{name: h + " openrouter without a model", env: []string{"OPENROUTER_API_KEY=test-key"},
				turns: []engine.Request{with(first(h), or)}},
			launchCase{name: h + " openrouter, key not set", turns: []engine.Request{with(first(h), or)}},
			launchCase{name: h + " own endpoint", env: []string{"ANTHROPIC_BASE_URL=http://elsewhere", "OPENAI_BASE_URL=http://elsewhere"},
				turns: []engine.Request{first(h)}},
			launchCase{name: h + " missing", missing: true, turns: []engine.Request{first(h)}},
			launchCase{name: h + " odd folder", oddFolder: true, turns: []engine.Request{first(h)}},
			launchCase{name: h + " folder holds the data folder", dataInside: true, turns: []engine.Request{first(h)}},
			launchCase{name: h + " codex config sets developer_instructions", codexConfig: true, turns: []engine.Request{first(h)}},
			launchCase{name: h + " replay", replay: true, turns: []engine.Request{first(h), next("t_2")}},
			launchCase{name: h + " openrouter replay", replay: true, env: []string{"OPENROUTER_API_KEY=test-key"},
				turns: []engine.Request{with(first(h), func(r *engine.Request) { or(r); r.Model = "m/x" }), next("t_2")}},
			launchCase{name: h + " access unknown", turns: []engine.Request{with(first(h), func(r *engine.Request) { r.Access = "local" })}},
			launchCase{name: h + " api key, not relayed", turns: []engine.Request{with(first(h), func(r *engine.Request) { r.Access = "api" })}},
			launchCase{name: h + " api key, relayed, then resume", turns: []engine.Request{with(first(h), apiKey), with(next("t_2"), apiKey)}},
			launchCase{name: h + " subscription, own login on a runner, then resume", turns: []engine.Request{with(first(h), ownLogin), with(next("t_2"), ownLogin)}},
			launchCase{name: h + " api key, relayed, with a model", turns: []engine.Request{with(first(h), func(r *engine.Request) { apiKey(r); r.Model = "opus" })}},
			launchCase{name: h + " in a home of its own, then resume", homes: true, codexConfig: true,
				env:   []string{"CLAUDE_CONFIG_DIR=<home>/.claude", "CODEX_HOME=<home>/.codex", "XDG_CONFIG_HOME=<home>/.config"},
				turns: []engine.Request{first(h), next("t_2")}},
			launchCase{name: h + " folder with AGENTS.md only, asked by another agent", agentsMD: true,
				turns: []engine.Request{with(first(h), func(r *engine.Request) { r.Origin = asked })}},
			launchCase{name: h + " folder with AGENTS.md and a CLAUDE.md of its own, asked", agentsMD: true, claudeMD: "own",
				turns: []engine.Request{with(first(h), func(r *engine.Request) { r.Origin = asked })}},
			launchCase{name: h + " folder with AGENTS.md and CLAUDE.md linked to it", agentsMD: true, claudeMD: "link",
				turns: []engine.Request{first(h)}},
		)
	}
	cases = append(cases,
		launchCase{name: "agy subscription, then resume", turns: []engine.Request{first("agy"), next("t_2")}},
		launchCase{name: "agy model",
			turns: []engine.Request{with(first("agy"), func(r *engine.Request) { r.Model = "gemini-3.8-flash-medium" })}},
		launchCase{name: "agy openrouter", env: []string{"OPENROUTER_API_KEY=test-key"},
			turns: []engine.Request{with(first("agy"), func(r *engine.Request) { or(r); r.Model = "deepseek/deepseek-v4.1-flash" })}},
		launchCase{name: "agy own endpoint", env: []string{"CLOUD_CODE_URL=http://elsewhere"}, turns: []engine.Request{first("agy")}},
		launchCase{name: "agy missing", missing: true, turns: []engine.Request{first("agy")}},
		launchCase{name: "agy odd folder", oddFolder: true, turns: []engine.Request{first("agy")}},
		launchCase{name: "agy folder holds the data folder", dataInside: true, turns: []engine.Request{first("agy")}},
		launchCase{name: "agy in a home of its own, then resume", homes: true, turns: []engine.Request{first("agy"), next("t_2")}},
		launchCase{name: "agy folder with AGENTS.md, asked by another agent", agentsMD: true,
			turns: []engine.Request{with(first("agy"), func(r *engine.Request) { r.Origin = asked })}},
		launchCase{name: "agy subscription, own login on a runner with homes", homes: true,
			turns: []engine.Request{with(first("agy"), ownLogin)}},
		launchCase{name: "agy api key, not relayed", turns: []engine.Request{with(first("agy"), func(r *engine.Request) { r.Access = "api" })}},
		launchCase{name: "agy api key, relayed, with a model", turns: []engine.Request{with(first("agy"), func(r *engine.Request) {
			apiKey(r)
			r.Model = "gemini-3.1-pro-preview"
		})}},
		launchCase{name: "switch claude to agy, transcript",
			turns: []engine.Request{first("claude"), with(next("t_2"), func(r *engine.Request) { r.Harness = "agy" })}},
		launchCase{name: "switch claude to codex, replay", replay: true,
			turns: []engine.Request{first("claude"), with(next("t_2"), func(r *engine.Request) { r.Harness = "codex" })}},
		launchCase{name: "switch codex to claude, resume",
			turns: []engine.Request{first("codex"), with(next("t_2"), func(r *engine.Request) { r.Harness = "claude"; r.AgentModel = "sonnet" })}},
		launchCase{name: "unknown harness", turns: []engine.Request{first("gemini")}},
		launchCase{name: "unknown harness on a next turn", turns: []engine.Request{first("claude"),
			with(next("t_2"), func(r *engine.Request) { r.Harness = "gemini" })}},
	)
	// opencode runs on an OpenRouter key only.
	ocOR := func(r *engine.Request) { or(r); r.Model = "z-ai/glm-5.3-flash" }
	orKey := []string{"OPENROUTER_API_KEY=test-key"}
	cases = append(cases,
		launchCase{name: "opencode subscription", turns: []engine.Request{first("opencode")}},
		launchCase{name: "opencode api key, relayed", turns: []engine.Request{with(first("opencode"), apiKey)}},
		launchCase{name: "opencode openrouter, then resume", env: orKey,
			turns: []engine.Request{with(first("opencode"), ocOR), next("t_2")}},
		launchCase{name: "opencode openrouter replay", replay: true, env: orKey,
			turns: []engine.Request{with(first("opencode"), ocOR), next("t_2")}},
		launchCase{name: "opencode openrouter, key not set", turns: []engine.Request{with(first("opencode"), ocOR)}},
		launchCase{name: "opencode openrouter, relayed, then resume", turns: []engine.Request{
			with(first("opencode"), func(r *engine.Request) { relayed(r); ocOR(r) }), with(next("t_2"), relayed)}},
		launchCase{name: "opencode own endpoint", env: append([]string{`OPENCODE_CONFIG_CONTENT={"model":"x/y"}`}, orKey...),
			turns: []engine.Request{with(first("opencode"), ocOR)}},
		launchCase{name: "opencode missing", missing: true, env: orKey, turns: []engine.Request{with(first("opencode"), ocOR)}},
		launchCase{name: "opencode folder holds the data folder", dataInside: true, env: orKey,
			turns: []engine.Request{with(first("opencode"), ocOR)}},
		launchCase{name: "opencode in a home of its own, then resume", homes: true, env: orKey,
			turns: []engine.Request{with(first("opencode"), ocOR), next("t_2")}},
		launchCase{name: "opencode folder with AGENTS.md", agentsMD: true, env: orKey,
			turns: []engine.Request{with(first("opencode"), ocOR)}},
		launchCase{name: "switch claude to opencode, resume", env: orKey,
			turns: []engine.Request{with(first("claude"), or), with(next("t_2"), func(r *engine.Request) { r.Harness = "opencode"; ocOR(r) })}},
	)
	// A turn of a saved agent is told the agent's name and description, at
	// the head of AgentBus's instructions: wherever those reach the agent,
	// it does. A next turn takes them from its own request, as control read
	// them at that turn's start, so an edit shows from the next turn. With
	// no description, only the name.
	saved := func(desc string) func(*engine.Request) {
		return func(r *engine.Request) { r.AgentName, r.AgentDescription = "Reviewer", desc }
	}
	ruled := func(r *engine.Request) {
		r.Rules = []engine.Rules{{Key: "key_0000000000000001", Text: "The root's rules."}, {Key: "key_0000000000000002", Text: "The next key's rules."}}
		r.AgentDescription = "Reviews Go changes."
	}
	lastRule := func(r *engine.Request) { r.Rules = r.Rules[1:] }
	cases = append(cases,
		launchCase{name: "claude saved agent, then its description edited", turns: []engine.Request{
			with(first("claude"), saved("Reviews Go changes.")), with(next("t_2"), saved("Reviews Go and SQL changes."))}},
		launchCase{name: "claude saved agent, no description", turns: []engine.Request{with(first("claude"), saved(""))}},
		launchCase{name: "codex saved agent", turns: []engine.Request{with(first("codex"), saved("Reviews Go changes."))}},
		launchCase{name: "codex saved agent, codex config sets developer_instructions", codexConfig: true,
			turns: []engine.Request{with(first("codex"), saved("Reviews Go changes."))}},
		launchCase{name: "agy saved agent", turns: []engine.Request{with(first("agy"), saved("Reviews Go changes."))}},
		launchCase{name: "opencode saved agent", env: orKey,
			turns: []engine.Request{with(first("opencode"), func(r *engine.Request) { ocOR(r); saved("Reviews Go changes.")(r) })}},
		launchCase{name: "claude agent made from 0.7.8, its home on the machine's login, then resume", agentHomes: true, claudeMD: "own",
			env:   []string{"CLAUDE_SECURESTORAGE_CONFIG_DIR=/elsewhere", "CLAUDE_CODE_OAUTH_TOKEN=machine-token"},
			turns: []engine.Request{with(first("claude"), both(ownLogin, agentHome("machine", files))), with(next("t_2"), both(ownLogin, agentHome("machine", files)))}},
		launchCase{name: "claude agent made from 0.7.8, its home on a key", agentHomes: true,
			env:   []string{"CLAUDE_SECURESTORAGE_CONFIG_DIR=", "CLAUDE_CODE_OAUTH_TOKEN=machine-token"},
			turns: []engine.Request{with(first("claude"), both(apiKey, agentHome("none", nil)))}},
		launchCase{name: "codex agent made from 0.7.8, its home on a key", agentHomes: true,
			env:   []string{"CODEX_API_KEY=machine-key"},
			turns: []engine.Request{with(first("codex"), both(apiKey, agentHome("none", map[string]string{"AGENTS.md": "Package rules.\n"})))}},
		launchCase{name: "claude agent saved before 0.7.8, its own home on a key", agentHomes: true,
			turns: []engine.Request{with(first("claude"), both(apiKey, agentHome("", nil)))}},
		// With no box, a new agent runs with its harness's own limits off, but in a
		// folder that holds the data folder. The claude and codex cases above on a
		// key are two of them.
		launchCase{name: "codex agent made from 0.7.8, no box, on a key, then resume", agentHomes: true,
			turns: []engine.Request{with(first("codex"), both(apiKey, agentHome("none", nil))), with(next("t_2"), both(apiKey, agentHome("none", nil)))}},
		launchCase{name: "agy agent made from 0.7.8, no box, on a key", agentHomes: true,
			turns: []engine.Request{with(first("agy"), both(apiKey, agentHome("none", nil)))}},
		launchCase{name: "opencode agent made from 0.7.8, no box, on a key", agentHomes: true,
			turns: []engine.Request{with(first("opencode"), both(relayed, ocOR, agentHome("none", nil)))}},
		launchCase{name: "claude agent made from 0.7.8, no box, folder holds the data folder", agentHomes: true, dataInside: true,
			turns: []engine.Request{with(first("claude"), both(apiKey, agentHome("none", nil)))}},
		launchCase{name: "codex agent made from 0.7.8, no box, folder holds the data folder", agentHomes: true, dataInside: true,
			turns: []engine.Request{with(first("codex"), both(apiKey, agentHome("none", nil)))}},
		launchCase{name: "opencode agent made from 0.7.8, no box, folder holds the data folder", agentHomes: true, dataInside: true,
			turns: []engine.Request{with(first("opencode"), both(relayed, ocOR, agentHome("none", nil)))}},
		launchCase{name: "agy agent made from 0.7.8, no box, folder holds the data folder", agentHomes: true, dataInside: true,
			turns: []engine.Request{with(first("agy"), both(apiKey, agentHome("none", nil)))}},
		// Under rules, with a role, and a file of the tool's own. The next turn
		// is told those that hold then.
		launchCase{name: "claude agent made from 0.7.8, under rules", agentHomes: true,
			turns: []engine.Request{with(first("claude"), both(apiKey, agentHome("none", nil), ruled)), with(next("t_2"), both(apiKey, agentHome("none", nil), ruled, lastRule))}},
		launchCase{name: "codex agent made from 0.7.8, under rules", agentHomes: true,
			turns: []engine.Request{with(first("codex"), both(apiKey, agentHome("none", nil), ruled)), with(next("t_2"), both(apiKey, agentHome("none", nil), ruled, lastRule))}},
		launchCase{name: "opencode agent made from 0.7.8, under rules", agentHomes: true,
			turns: []engine.Request{with(first("opencode"), both(relayed, ocOR, agentHome("none", map[string]string{"AGENTS.md": "Package rules.\n"}), ruled))}},
		launchCase{name: "agy agent made from 0.7.8, under rules", agentHomes: true,
			turns: []engine.Request{with(first("agy"), both(apiKey, agentHome("none", map[string]string{"GEMINI.md": "Package rules.\n"}), ruled)),
				with(next("t_2"), both(apiKey, agentHome("none", map[string]string{"GEMINI.md": "Package rules.\n"}), ruled))}},
	)

	var out strings.Builder
	for _, c := range cases {
		out.WriteString(runLaunchCase(t, self, c))
	}
	golden := filepath.Join("testdata", "launch.golden")
	if *updateLaunch {
		if err := os.MkdirAll("testdata", 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(golden, []byte(out.String()), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatalf("%v (run with -update-launch to write it)", err)
	}
	if got := out.String(); got != string(want) {
		gl, wl := strings.Split(got, "\n"), strings.Split(string(want), "\n")
		for i := 0; i < len(gl) || i < len(wl); i++ {
			var g, w string
			if i < len(gl) {
				g = gl[i]
			}
			if i < len(wl) {
				w = wl[i]
			}
			if g != w {
				t.Fatalf("launch golden differs at line %d:\n got %s\nwant %s", i+1, g, w)
			}
		}
	}
}

func realTemp(t *testing.T) string {
	t.Helper()
	d, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return d
}

// checkStandIn: a turn whose model credential is a stand-in carries it in
// its credential's place (an argument, a variable or a file in its home),
// and its turn token in no argument, no home file and no variable but
// harness.ToolsKeyEnv, which every agent's CLI gets for control's tool
// server. An agent
// sends its sign-in to its vendor directly too (Claude Code to
// api.anthropic.com, agy to www.googleapis.com, measured 2026-11-15).
func checkStandIn(t *testing.T, name string, req engine.Request, rep fakeReport, home string) {
	t.Helper()
	if req.StandIn == "" {
		return
	}
	seen := false
	for _, a := range rep.Args {
		// Neither is on the command line: the stand-in goes in a file of the
		// turn's own (harness.ArgFiler) or the environment.
		if strings.Contains(a, req.Token) || strings.Contains(a, req.StandIn) {
			t.Errorf("%s: an argument holds the turn token or the stand-in: %q", name, a)
		}
	}
	for _, v := range rep.Files {
		if strings.Contains(v, req.Token) {
			t.Errorf("%s: an argument file holds the turn token", name)
		}
		seen = seen || strings.Contains(v, req.StandIn)
	}
	for _, kv := range rep.Env {
		if strings.HasPrefix(kv, harness.ToolsKeyEnv+"=") {
			continue
		}
		if strings.Contains(kv, req.Token) {
			t.Errorf("%s: a variable holds the turn token: %q", name, kv)
		}
		seen = seen || strings.Contains(kv, req.StandIn)
	}
	filepath.WalkDir(home, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return nil
		}
		if strings.Contains(string(b), req.Token) {
			t.Errorf("%s: the home's %s holds the turn token", name, path)
		}
		seen = seen || strings.Contains(string(b), req.StandIn)
		return nil
	})
	if !seen {
		t.Errorf("%s: the stand-in is in no argument, variable or home file", name)
	}
}

var tokenValue = regexp.MustCompile(`(AGENTBUS_TOKEN)=\S+`)

// toolsFolder is a turn's own folder for its tool server files
// (harness.ToolsFiler) and its argument files (harness.ArgFiler), random per
// turn.
var toolsFolder = regexp.MustCompile(`agentbus-tools-[0-9a-f]+`)

// turnTempName is a walled turn's own temp folder, a random name in the
// runner's folder of them (engine.TurnTemps).
var turnTempName = regexp.MustCompile(`<turntemps>/[0-9a-f]{8}`)

// checkNoTurnVars fails when a turn's environment holds a variable AgentBus
// once gave a turn but its key (harness.ToolsKeyEnv, which every agent's CLI
// gets) and control's address (harness.URLEnv, since 2026-12-21), or its
// PATH a folder of AgentBus's: an agent reaches AgentBus through tools
// (0.6.12).
func checkNoTurnVars(t *testing.T, name string, env []string, data string) {
	t.Helper()
	for _, kv := range env {
		k, v, _ := strings.Cut(kv, "=")
		switch {
		case k == "AGENTBUS_HOME" || strings.HasPrefix(k, "AGENTBUS_ASKED_BY"):
			t.Errorf("%s: the turn's environment holds %s", name, k)
		case k == "PATH" && (strings.Contains(v, data) || strings.Contains(v, "agentbus")):
			t.Errorf("%s: the turn's PATH holds a folder of AgentBus's: %s", name, v)
		}
	}
}

func runLaunchCase(t *testing.T, self string, c launchCase) string {
	t.Helper()
	home, launch, readFolder := realTemp(t), realTemp(t), realTemp(t)
	folder := realTemp(t)
	data := filepath.Join(realTemp(t), "data")
	if c.dataInside {
		folder = filepath.Dir(data)
	}
	if c.oddFolder {
		folder = filepath.Join(folder, "a,b")
	}
	for _, d := range []string{folder, data, filepath.Join(data, "bin")} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	permPath := filepath.Join(data, "permissions.toml")
	if c.codexConfig {
		if err := os.MkdirAll(filepath.Join(home, ".codex"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(home, ".codex", "config.toml"), []byte("developer_instructions = \"mine\"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if c.agentsMD {
		if err := os.WriteFile(filepath.Join(folder, "AGENTS.md"), []byte("Run make test before you finish.\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	switch c.claudeMD {
	case "link":
		if err := os.Symlink("AGENTS.md", filepath.Join(folder, "CLAUDE.md")); err != nil {
			t.Fatal(err)
		}
	case "own":
		if err := os.WriteFile(filepath.Join(folder, "CLAUDE.md"), []byte("Be brief.\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	var envs []string
	for _, kv := range c.env {
		envs = append(envs, strings.ReplaceAll(kv, "<home>", home))
	}
	// The fakes skip the race exit pause (racetest): this environment is
	// built by hand and inherits nothing. Each fake is checked for it, and
	// it is left out of the golden.
	environ := racetest.Env(append([]string{"PATH=/usr/bin:/bin", "HOME=" + home, launchDirEnv + "=" + launch}, envs...))
	getenv := func(k string) string {
		for _, kv := range environ {
			if n, v, _ := strings.Cut(kv, "="); n == k {
				return v
			}
		}
		return ""
	}
	lookPath := func(name string) (string, error) {
		if c.missing {
			return "", errors.New("not found")
		}
		return self, nil
	}
	// The runner's folder of walled turns' temp folders (engine.TurnTemps):
	// each turn's is a random name in it, masked as <turn>.
	turnTempRoot := filepath.Join(realTemp(t), "ab")
	turnTemps := engine.TurnTempsFor(turnTempRoot, data)
	st, err := store.Open(filepath.Join(realTemp(t), "events.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	var mu sync.Mutex
	var logs, replayAsked []string
	lastTurn := map[string]string{}
	cfg := engine.Config{Store: st, BaseURL: "http://127.0.0.1:8787", Wire: runWire(getenv, func() []string { return environ }, lookPath, func(string) string { return "2.0.0" }),
		Settings: settings.NewFiles(data), ToolsFiles: filepath.Join(data, "tools"), TurnTempRoot: turnTempRoot, TurnTempOwner: data,
		Protect: []string{permPath, filepath.Join(data, "agents.json")},
		Logf: func(f string, a ...any) {
			l := fmt.Sprintf(f, a...)
			if strings.HasPrefix(l, "run.edit") || strings.HasPrefix(l, "run.hint") || strings.HasPrefix(l, "run.refused") || strings.HasPrefix(l, "run.doc") {
				mu.Lock()
				logs = append(logs, l)
				mu.Unlock()
			}
		}}
	homes := filepath.Join(realTemp(t), "homes")
	agentHomes := filepath.Join(realTemp(t), "agenthomes")
	if c.agentHomes {
		cfg.AgentHomes, cfg.HomesMade = filepath.Join(agentHomes, "agents"), filepath.Join(agentHomes, "made")
	}
	if c.homes {
		cfg.Homes = homes
	} else {
		// agentbus up: the personal runner, whose ordinary turns run in the
		// person's home, with homes for the sessions that need one.
		cfg.Personal, cfg.Homes = true, homes
	}
	if c.replay {
		cfg.ReplayBase = func(agent, session, _ string) (engine.ReplayPlan, error) {
			replayAsked = append(replayAsked, agent)
			return engine.ReplayPlan{Turn: lastTurn[session]}, nil
		}
	}
	eng, err := engine.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	// Each turn id carries this run's suffix (turnSuffix), masked out below.
	uniq := turnSuffix(t)
	mask := func(s string) string {
		s = strings.ReplaceAll(s, uniq, "")
		s = tokenValue.ReplaceAllString(s, "$1=<token>")
		s = turnTempName.ReplaceAllString(strings.ReplaceAll(s, turnTemps+"/", "<turntemps>/"), "<turntemps>/<turn>")
		for _, r := range [][2]string{{self, "<bin>"}, {data, "<data>"}, {folder, "<folder>"}, {homes, "<homes>"}, {agentHomes, "<agenthomes>"}, {home, "<home>"},
			{launch, "<launch>"}, {readFolder, "<readfolder>"},
			// Paths under the temp folder only: on Linux it is /tmp itself, and a bare
			// /tmp (CLAUDE_CODE_TMPDIR) is a value, the same on every machine.
			{filepath.Clean(os.TempDir()) + "/", "<tmp>/"}} {
			s = strings.ReplaceAll(s, r[0], r[1])
		}
		return toolsFolder.ReplaceAllString(s, "agentbus-tools-<n>")
	}
	var b strings.Builder
	fmt.Fprintf(&b, "=== %s\n", c.name)
	n := 0
	var prev engine.Request
	for _, req := range c.turns {
		if req.Session == "" {
			req.Folder = folder
		}
		fmt.Fprintf(&b, "--- turn %s harness=%q access=%q model=%q\n", req.Turn, req.Harness, req.Access, req.Model)
		// Every turn names its agent: a next turn that names none here runs
		// on the agent the turn before named, with its model, as control
		// fills it in from the saved agent the cockpit sends.
		if req.Session != "" && req.Harness == "" {
			req.Harness, req.AgentID, req.Access, req.KeyEnv = prev.Harness, prev.AgentID, prev.Access, prev.KeyEnv
			if req.AgentModel == "" {
				req.AgentModel = prev.Model
			}
		}
		prev = req
		logs, replayAsked = nil, nil
		req.Turn += uniq
		tn, err := eng.Start(req)
		if err != nil {
			var r *engine.Refusal
			if errors.As(err, &r) {
				fmt.Fprintf(&b, "refused %d %s\n", r.Status, mask(r.Msg))
			} else {
				fmt.Fprintf(&b, "error %v\n", err)
			}
		} else {
			<-tn.Done()
			lastTurn["s1"] = tn.ID
			raw, err := os.ReadFile(filepath.Join(launch, strconv.Itoa(n)+".json"))
			if err != nil {
				t.Fatalf("%s: the child left no report: %v", c.name, err)
			}
			n++
			var rep fakeReport
			if err := json.Unmarshal(raw, &rep); err != nil {
				t.Fatal(err)
			}
			checkStandIn(t, c.name, req, rep, filepath.Join(homes, "s1"))
			checkNoTurnVars(t, c.name, rep.Env, data)
			for _, a := range rep.Args {
				fmt.Fprintf(&b, "arg %s\n", mask(strconv.Quote(a)))
			}
			if rep.Stdin != "" {
				fmt.Fprintf(&b, "stdin %s\n", mask(strconv.Quote(rep.Stdin)))
			}
			// What the harness keeps off its command line (harness.ArgFiler),
			// by the argument that names each file.
			for _, a := range rep.Args {
				if v, ok := rep.Files[a]; ok {
					fmt.Fprintf(&b, "file %s %s\n", mask(a), mask(strconv.Quote(v)))
				}
			}
			env := append([]string(nil), rep.Env...)
			sort.Strings(env)
			hasRaceEnv := false
			for _, kv := range env {
				// AGENTBUS_WITHIN is set only when this test itself runs
				// inside a turn (a gate started by run_command): the outer
				// turn's tag, which the golden must not depend on.
				if strings.HasPrefix(kv, proctag.Within+"=") {
					continue
				}
				if v, ok := strings.CutPrefix(kv, racetest.Var+"="); ok {
					hasRaceEnv = racetest.Off(v)
					continue
				}
				fmt.Fprintf(&b, "env %s\n", mask(strconv.Quote(kv)))
			}
			if !hasRaceEnv {
				t.Errorf("%s: the fake agent did not get %s with atexit_sleep_ms=0", c.name, racetest.Var)
			}
			fmt.Fprintf(&b, "cwd %s\n", mask(rep.Cwd))
			recs, err := st.After(0, store.Filter{}, 10000)
			if err != nil {
				t.Fatal(err)
			}
			for _, rec := range recs {
				var ev event.Event
				if err := json.Unmarshal(rec.Data, &ev); err != nil {
					t.Fatal(err)
				}
				if ev.Turn != tn.ID {
					continue
				}
				switch ev.Kind {
				case event.TurnStarted:
					fmt.Fprintf(&b, "turn.started agent=%q continuity=%q replay_from=%q model=%q context=%s\n",
						ev.Harness, ev.Continuity, mask(ev.ReplayFrom), ev.Model, mask(strconv.Quote(ev.Context)))
					// What the agent cannot turn off of what every turn has off
					// (harness.Info.AlwaysOff), on its own line.
					for _, u := range ev.Unkept {
						fmt.Fprintf(&b, "turn.started unkept %s\n", strconv.Quote(u))
					}
				case event.RunStarted:
					// Only the cases of agents' homes print it: the lines of every
					// other case stay as they were.
					if c.agentHomes {
						fmt.Fprintf(&b, "run.started agent_home=%q own_login=%v login=%q home_written=%q home_kept=%q\n", ev.AgentHome, ev.OwnLogin, ev.Login, ev.HomeWritten, ev.HomeKept)
					}
				case event.RunEnded:
					fmt.Fprintf(&b, "run.ended resume_id=%q\n", ev.ResumeID)
				case event.ContextAdded:
					fmt.Fprintf(&b, "context.added")
					for _, p := range ev.Added {
						// The masked text's size: the turn is told its folder, whose
						// name here is as long as the temp folder's is.
						fmt.Fprintf(&b, " %s=%d", p.Kind, len(mask(p.Text)))
					}
					b.WriteString("\n")
					checkAdded(t, c.name, ev.Added, rep.Got)
				}
			}
		}
		if len(replayAsked) > 0 {
			fmt.Fprintf(&b, "replay_base %s\n", strings.Join(replayAsked, ","))
		}
		mu.Lock()
		for _, l := range logs {
			fmt.Fprintf(&b, "log %s\n", mask(l))
		}
		mu.Unlock()
	}
	// What the runner left in the agents' homes and its records of them: each
	// file's path, and the text of an .md file or a record.
	if c.agentHomes {
		var files []string
		filepath.WalkDir(agentHomes, func(p string, d os.DirEntry, err error) error {
			if err == nil && !d.IsDir() {
				files = append(files, p)
			}
			return nil
		})
		sort.Strings(files)
		for _, p := range files {
			text := ""
			if strings.HasSuffix(p, ".md") || strings.HasSuffix(p, ".memory") {
				raw, _ := os.ReadFile(p)
				text = " " + strconv.Quote(string(raw))
			}
			fmt.Fprintf(&b, "home %s%s\n", mask(p), text)
		}
	}
	return b.String()
}

// checkAdded fails unless context.added says what the model got: what the turn's
// message told it is at the head of its message, its other pieces, joined as the engine
// joins them, are the instructions, and each piece's bytes is its text's size.
func checkAdded(t *testing.T, name string, added []event.Added, got fakeModelCall) {
	t.Helper()
	var hint []string
	for _, p := range added {
		if p.Bytes != len(p.Text) || p.Text == "" {
			t.Errorf("%s: context.added %s: bytes %d for %d bytes of text", name, p.Kind, p.Bytes, len(p.Text))
		}
		switch {
		case strings.HasSuffix(p.Text, notice.Told("")):
			if m := got.Messages[len(got.Messages)-1]; !strings.HasPrefix(m, p.Text) {
				t.Errorf("%s: the message does not start with what context.added says it was told: %q", name, m)
			}
		case p.Kind != event.AddedMCPInstructions:
			hint = append(hint, p.Text)
		}
	}
	if want := strings.Join(hint, "\n\n"); want != "" && got.Instructions != want {
		t.Errorf("%s: context.added's pieces are not the instructions the model got: %q, want %q", name, got.Instructions, want)
	}
}
