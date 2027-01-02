//go:build integration

package main

// An edit moves an agent's home (0.8.3 slice 5), with control (agentbus server)
// and separate runner processes: either way in the middle of a session, between
// a turn's take and its start, while a turn runs, and back again, with the old
// home's own files still there. A turn runs in the home it was asked in, its
// run.started says which, and the next turn's conversation comes from the
// record: by own replay for Claude Code, as text for Antigravity, whose own
// resume lives in the home it ran in.

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/harness"
	"github.com/staysup/agentbus/jobs"
	"github.com/staysup/agentbus/packages/packagestest"
	engine "github.com/staysup/agentbus/run"
)

// movedAgent is an agent as an edit answers it.
type movedAgent struct {
	ID       string   `json:"id"`
	KeyID    string   `json:"key_id"`
	Home     string   `json:"home"`
	Login    string   `json:"login"`
	Warnings []string `json:"warnings"`
}

// moveHome edits agent, whose fields are name, harness and access, to home, and
// answers the agent as the edit's reply has it.
func (x *xproc) moveHome(agent, name, harnessName, home string) movedAgent {
	x.t.Helper()
	code, raw := x.do("PUT", "/api/v0/agents/"+agent, map[string]any{"name": name, "harness": harnessName, "access": "subscription", "home": home})
	var a movedAgent
	if code != 200 || json.Unmarshal(raw, &a) != nil || a.ID != agent || a.Home != home {
		x.t.Fatalf("moving %s to home %s: %d %s", agent, home, code, raw)
	}
	return a
}

// nextTurn runs prompt as the next turn of session, to its end, and answers it.
func (x *xproc) nextTurn(session, agent, prompt string) turnStart {
	x.t.Helper()
	code, st := x.startTurnX(map[string]any{"session": session, "agent": agent, "prompt": prompt})
	if code/100 != 2 || st.Turn == "" {
		x.t.Fatalf("turn %q: %d %+v", prompt, code, st)
	}
	x.waitTurnEnd(st.Turn, "completed")
	return st
}

// ranIn is the agent_home of each run.started of session, oldest first.
func (x *xproc) ranIn(session string) []string {
	x.t.Helper()
	var out []string
	for _, ev := range x.sessionEvents(session) {
		if ev.Kind == event.RunStarted {
			out = append(out, string(ev.AgentHome))
		}
	}
	return out
}

// report is what the stand-in agent wrote at out.
func report(t *testing.T, out string) fakeReport {
	t.Helper()
	b, err := os.ReadFile(out)
	if err != nil {
		t.Fatalf("the stand-in reported nothing: %v", err)
	}
	var rep fakeReport
	if err := json.Unmarshal(b, &rep); err != nil {
		t.Fatal(err)
	}
	return rep
}

// agentEnvOf is k's value in x's agents' environment.
func (x *xproc) agentEnvOf(k string) string {
	v, _ := envKV(x.agentEnv, k)
	return v
}

// A Claude Code agent moves from its own home to the person's and back in the
// middle of one session. Each turn runs in the home of its ask, as its
// run.started says, and each carries the earlier turns, which own replay reads
// from control's record, whichever home they ran in. In the person's home no
// file of the agent's is written, and its own home stays as it was: after the
// way back the agent finds there what its first turn left, and its file from
// control.
func TestXProcClaudeMovesHomeBothWaysMidSession(t *testing.T) {
	t.Parallel()
	v := newXVendor(t)
	x := startServerUpstream(t, v.srv.URL, "claude")
	out := filepath.Join(t.TempDir(), "report.json")
	bodies, _ := json.Marshal(map[string][]string{"*": {xFresh()}})
	x.setAgentEnv("ABTEST_FAKE_BODIES="+string(bodies), "ABTEST_FAKE_HOME=1", "ABTEST_FAKE_OUT="+out, "CLAUDE_CONFIG_DIR=",
		"ABTEST_FAKE_MACHINE_LOGIN="+fakeSubscription)
	x.addRunner("r", realTemp(t))
	f := x.folders()[0]
	person := x.agentEnvOf("HOME")
	agent := x.saveAgent(map[string]any{"name": "Mover", "harness": "claude", "access": "subscription", "files": map[string]string{"CLAUDE.md": "rules from control\n"}})
	conf := filepath.Join(x.runnerHomes["r"], "work", "homes", "agents", agent, ".claude")

	code, st := x.startTurnX(map[string]any{"folder_ref": f.Ref, "machine": f.Machine, "agent": agent, "prompt": "remember the word kiwi"})
	if code/100 != 2 {
		t.Fatalf("the first turn: %d %+v", code, st)
	}
	x.waitTurnEnd(st.Turn, "completed")
	session := st.Session
	if rep := report(t, out); !strings.HasSuffix(envOr(rep.Env, "CLAUDE_CONFIG_DIR"), filepath.Join(agent, ".claude")) {
		t.Fatalf("the first turn ran in %q, want the agent's own home", envOr(rep.Env, "CLAUDE_CONFIG_DIR"))
	}

	if got := v.with("remember the word kiwi"); len(got) != 1 {
		t.Fatalf("the first turn's call reached the vendor %d times", len(got))
	}
	if a := x.moveHome(agent, "Mover", "claude", "person"); a.Login != "" || len(a.Warnings) != 0 {
		t.Errorf("moved to person: %+v", a)
	}
	x.nextTurn(session, agent, "which word?")
	rep := report(t, out)
	if v := envOr(rep.Env, "CLAUDE_CONFIG_DIR"); strings.HasPrefix(v, x.runnerHomes["r"]) {
		t.Errorf("the turn after the move ran in %q, in the runner's folder", v)
	}
	if got := v.with("which word?"); len(got) == 0 || !strings.Contains(got[0], "remember the word kiwi") {
		t.Errorf("the turn in the person's home lacks the earlier turn: %q", got)
	}
	if _, err := os.Lstat(filepath.Join(person, ".claude", "CLAUDE.md")); err == nil {
		t.Error("the agent's file was written in the person's home")
	}
	if b, err := os.ReadFile(filepath.Join(conf, "transcript")); err != nil || strings.TrimSpace(string(b)) != "remember the word kiwi" {
		t.Errorf("the agent's own home changed while it was away: %q %v", b, err)
	}

	if a := x.moveHome(agent, "Mover", "claude", "agent"); a.Login != harness.AgentLoginMachine || len(a.Warnings) != 0 {
		t.Errorf("moved back: %+v", a)
	}
	x.nextTurn(session, agent, "and the word again?")
	rep = report(t, out)
	if v := envOr(rep.Env, "CLAUDE_CONFIG_DIR"); v != conf && !strings.HasSuffix(v, filepath.Join(agent, ".claude")) {
		t.Errorf("the turn after the way back ran in %q, want %q", v, conf)
	}
	if !slices.Contains(rep.Seen, "remember the word kiwi") {
		t.Errorf("after the way back the agent's home holds %q, want what its first turn left", rep.Seen)
	}
	if b, err := os.ReadFile(filepath.Join(conf, "CLAUDE.md")); err != nil || string(b) != "rules from control\n" {
		t.Errorf("after the way back its file: %q %v", b, err)
	}
	if got := v.with("and the word again?"); len(got) == 0 || !strings.Contains(got[0], "remember the word kiwi") || !strings.Contains(got[0], "which word?") {
		t.Errorf("the turn after the way back lacks the earlier turns: %q", got)
	}
	if got, want := x.ranIn(session), []string{agent, "", agent}; !slices.Equal(got, want) {
		t.Errorf("run.started agent_home %q, want %q", got, want)
	}
}

// envOr is k's value in env, "" when it is not set.
func envOr(env []string, k string) string {
	v, _ := envKV(env, k)
	return v
}

// An Antigravity agent, whose sessions go on by agy's own resume, moves to the
// person's home and back in the middle of a session. agy keeps its conversation
// in the home it ran in, so each turn after a move gets the earlier turns as
// text and resumes nothing; a turn in the same home as the last resumes it.
func TestXProcAgyMovesHomeBothWaysMidSession(t *testing.T) {
	t.Parallel()
	g := newHomeLoginRigEnv(t, "2000", []string{`ABTEST_FAKE_STDOUT={"conversation_id":"fake-conv-1","status":"SUCCESS","response":"pong"}` + "\n"})
	agent := g.agent(t, "Researcher", "agy", "agent")
	home := filepath.Join(g.root, "work", "homes", "agents", agent)
	g.waitHomeLogin(t, agent, "agy", "no")
	// Signed in another way than by its line: the login's own file in the home.
	login := filepath.Join(home, ".gemini", "antigravity-cli", "antigravity-oauth-token-unified")
	if err := os.MkdirAll(filepath.Dir(login), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(login, []byte("the home's own"), 0o600); err != nil {
		t.Fatal(err)
	}
	prompt := func(rep fakeReport) string {
		for _, a := range rep.Args {
			if p, ok := strings.CutPrefix(a, "--print="); ok {
				return p
			}
		}
		return ""
	}
	st, rep := g.turn(t, agent, "remember the word fig")
	session := st.Session
	if v := envOr(rep.Env, "HOME"); v != home {
		t.Fatalf("the first turn ran with HOME %q, want the agent's home %q", v, home)
	}
	resumes := func(rep fakeReport) bool { return slices.Contains(rep.Args, "--conversation") }

	g.x.moveHome(agent, "Researcher", "agy", "person")
	_ = os.Remove(g.out)
	g.x.nextTurn(session, agent, "which fruit?")
	rep = report(t, g.out)
	if v := envOr(rep.Env, "HOME"); v != g.person {
		t.Errorf("after the move HOME %q, want the person's %q", v, g.person)
	}
	if p := prompt(rep); resumes(rep) || !strings.Contains(p, "earlier turns follow as text") || !strings.Contains(p, "remember the word fig") || !strings.HasSuffix(p, "which fruit?") {
		t.Errorf("after the move: resumes %v, prompt %q", resumes(rep), p)
	}
	_ = os.Remove(g.out)
	g.x.nextTurn(session, agent, "still here?")
	if rep = report(t, g.out); !resumes(rep) || strings.Contains(prompt(rep), "earlier turns") {
		t.Errorf("a second turn in the same home: resumes %v, prompt %q", resumes(rep), prompt(rep))
	}

	g.x.moveHome(agent, "Researcher", "agy", "agent")
	_ = os.Remove(g.out)
	g.x.nextTurn(session, agent, "and now?")
	rep = report(t, g.out)
	if v := envOr(rep.Env, "HOME"); v != home {
		t.Errorf("after the way back HOME %q, want %q", v, home)
	}
	if p := prompt(rep); resumes(rep) || !strings.Contains(p, "remember the word fig") || !strings.Contains(p, "which fruit?") || !strings.Contains(p, "still here?") {
		t.Errorf("after the way back: resumes %v, prompt %q", resumes(rep), p)
	}
	if b, err := os.ReadFile(login); err != nil || string(b) != "the home's own" {
		t.Errorf("the home's own login after the way back: %q %v", b, err)
	}
	if got, want := g.x.ranIn(session), []string{agent, "", "", agent}; !slices.Equal(got, want) {
		t.Errorf("run.started agent_home %q, want %q", got, want)
	}
}

// An edit between a turn's take and its start, and one while a turn runs: each
// turn ends in the home it was asked in, and the next one asked runs in the new
// home.
func TestXProcAMoveReachesOnlyTheTurnsAskedAfterIt(t *testing.T) {
	t.Parallel()
	hold, wait := filepath.Join(t.TempDir(), "start"), filepath.Join(t.TempDir(), "wait")
	out := filepath.Join(t.TempDir(), "report.json")
	x := startServer(t, "claude")
	x.setAgentEnv("AGENTBUS_TEST_START_HOLD="+hold, "ABTEST_FAKE_WAIT="+wait, "ABTEST_FAKE_WAIT_PROMPT=long",
		"ABTEST_FAKE_STDOUT=done", "ABTEST_FAKE_OUT="+out, "CLAUDE_CONFIG_DIR=")
	x.addRunner("r", realTemp(t))
	f := x.folders()[0]
	agent := x.saveAgent(map[string]any{"name": "Mover", "harness": "claude", "access": "subscription"})

	code, st := x.startTurnX(map[string]any{"folder_ref": f.Ref, "machine": f.Machine, "agent": agent, "prompt": "taken"})
	if code/100 != 2 {
		t.Fatalf("the first turn: %d %+v", code, st)
	}
	session := st.Session
	waitFor(t, "the runner holds the taken turn before its start", func() bool {
		return strings.Contains(x.runnerLogOf("r"), "test.start_hold")
	})
	x.moveHome(agent, "Mover", "claude", "person")
	if err := os.WriteFile(hold, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	x.waitTurnEnd(st.Turn, "completed")
	if v := envOr(report(t, out).Env, "CLAUDE_CONFIG_DIR"); !strings.HasSuffix(v, filepath.Join(agent, ".claude")) {
		t.Errorf("the turn taken before the move ran in %q, want the agent's own home", v)
	}

	_ = os.Remove(out)
	code, st = x.startTurnX(map[string]any{"session": session, "agent": agent, "prompt": "long"})
	if code/100 != 2 {
		t.Fatalf("the long turn: %d %+v", code, st)
	}
	waitFor(t, "the long turn runs", func() bool { _, err := os.Stat(out); return err == nil })
	x.moveHome(agent, "Mover", "claude", "agent")
	if err := os.WriteFile(wait, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	x.waitTurnEnd(st.Turn, "completed")
	if v := envOr(report(t, out).Env, "CLAUDE_CONFIG_DIR"); strings.HasPrefix(v, x.runnerHomes["r"]) {
		t.Errorf("the turn that ran through the move ran in %q, want the person's home", v)
	}

	_ = os.Remove(out)
	x.nextTurn(session, agent, "after")
	if v := envOr(report(t, out).Env, "CLAUDE_CONFIG_DIR"); !strings.HasSuffix(v, filepath.Join(agent, ".claude")) {
		t.Errorf("the turn asked after the way back ran in %q", v)
	}
	if got, want := x.ranIn(session), []string{agent, "", agent}; !slices.Equal(got, want) {
		t.Errorf("run.started agent_home %q, want %q", got, want)
	}
}

// A Codex agent on two machines moves to the person's home and back. The replies
// say what login each machine lacks, in the words its turns end with: on the way
// to the person's home, the machine where codex is not logged in; on the way
// back, the machine where the agent's home was never signed in, and not the one
// where it was, whose home's login is used again. A turn on each machine ends as
// the reply said. A key that may not make an agent may not move one to the
// person's home.
func TestXProcCodexMovesHomeOnTwoMachines(t *testing.T) {
	t.Parallel()
	g := newHomeLoginRig(t, "2000")
	agent := g.agent(t, "Coder", "codex", "agent")
	codex, _ := harness.Get("codex")
	row := g.waitHomeLogin(t, agent, "codex", "no")
	if code, out := g.run(t, row.Line); code != 0 {
		t.Fatalf("%s: exit %d, %q", row.Line, code, out)
	}
	g.waitHomeLogin(t, agent, "codex", "yes")
	_, rep := g.turn(t, agent, "first")
	assertOnlyPins(t, "codex", filepath.Join(g.root, "work", "homes", "agents", agent), rep)

	// The second machine: codex on it is not logged in for the person, and the
	// agent's home there is not signed in.
	later := t.TempDir()
	t.Cleanup(func() { waitRunnerGoneAt(t, later) })
	g.x.setAgentEnv("CODEX_HOME=" + t.TempDir())
	g.x.startRunnerAt(g.x.base, "later", later, realTemp(t))
	g.runner = "later"
	g.waitHomeLogin(t, agent, "codex", "no")
	g.runner = "r"
	waitFor(t, "later to report codex not logged in", func() bool {
		r, ok := g.x.runnerNamed("later")
		login, _ := r.login("codex")
		return ok && login == "no"
	})
	var laterFolder xFolder
	for _, f := range g.x.folders() {
		if f.Ref != g.folderRef {
			laterFolder = f
		}
	}

	// A key that may not make an agent may not move its own agent to the
	// person's home, and may edit it as before.
	var maker struct{ Key, ID string }
	if code, raw := g.x.post("/api/v0/keys", map[string]any{"name": "maker"}); code != 201 || json.Unmarshal(raw, &maker) != nil {
		t.Fatalf("a key: %d %s", code, raw)
	}
	code, raw := doAs(t, g.x, maker.Key, "POST", "/api/v0/agents", packagestest.Fields(map[string]any{"name": "Its own", "harness": "codex", "access": "subscription", "mode": "direct"}))
	var its struct{ ID string }
	if code != 201 || json.Unmarshal(raw, &its) != nil {
		t.Fatalf("the key's agent: %d %s", code, raw)
	}
	if code, raw := g.x.do("PATCH", "/api/v0/keys/"+maker.ID, map[string]any{"version": 1, "policy": map[string]any{"forbid": []any{map[string]any{"action": "createAgent"}}}}); code != 200 {
		t.Fatalf("narrow the key: %d %s", code, raw)
	}
	if code, raw := doAs(t, g.x, maker.Key, "PUT", "/api/v0/agents/"+its.ID, map[string]any{"name": "Its own", "harness": "codex", "access": "subscription", "home": "person"}); code != 403 || !strings.Contains(string(raw), `"action":"createAgent"`) {
		t.Errorf("a key that may not make an agent moved one to the person's home: %d %s", code, raw)
	}
	if code, raw := doAs(t, g.x, maker.Key, "PUT", "/api/v0/agents/"+its.ID, map[string]any{"name": "Its own", "harness": "codex", "access": "subscription", "description": "still its own"}); code != 200 || !strings.Contains(string(raw), `"home":"agent"`) {
		t.Errorf("the same key's other edit: %d %s", code, raw)
	}

	a := g.x.moveHome(agent, "Coder", "codex", "person")
	if want := []string{jobs.NotLoggedIn(codex.Info(), "later")}; a.Login != "" || !slices.Equal(a.Warnings, want) {
		t.Errorf("to person: login %q warnings %q, want %q", a.Login, a.Warnings, want)
	}
	code, st := g.x.startTurnX(map[string]any{"folder_ref": laterFolder.Ref, "machine": laterFolder.Machine, "agent": agent, "prompt": "on later", "mode": "direct"})
	if code/100 != 2 {
		t.Fatalf("the turn on later: %d %+v", code, st)
	}
	g.x.waitTurnEnd(st.Turn, "failed")
	if _, why := g.x.turnOf(st.Turn); why != a.Warnings[0] {
		t.Errorf("the turn on later ended %q, the reply said %q", why, a.Warnings[0])
	}
	_, rep = g.turn(t, agent, "as the person")
	if v := envOr(rep.Env, "CODEX_HOME"); v != filepath.Join(g.person, ".codex") {
		t.Errorf("in the person's home CODEX_HOME %q, want the person's", v)
	}

	a = g.x.moveHome(agent, "Coder", "codex", "agent")
	if want := []string{engine.NotSignedInHome(codex.Info(), "later")}; a.Login != harness.AgentLoginHome || !slices.Equal(a.Warnings, want) {
		t.Errorf("back: login %q warnings %q, want %q", a.Login, a.Warnings, want)
	}
	_, rep = g.turn(t, agent, "back home")
	assertOnlyPins(t, "codex", filepath.Join(g.root, "work", "homes", "agents", agent), rep)
	code, st = g.x.startTurnX(map[string]any{"folder_ref": laterFolder.Ref, "machine": laterFolder.Machine, "agent": agent, "prompt": "on later again", "mode": "direct"})
	if code/100 != 2 {
		t.Fatalf("the turn on later: %d %+v", code, st)
	}
	g.x.waitTurnEnd(st.Turn, "failed")
	if _, why := g.x.turnOf(st.Turn); why != a.Warnings[0] {
		t.Errorf("the turn on later ended %q, the reply said %q", why, a.Warnings[0])
	}
}
