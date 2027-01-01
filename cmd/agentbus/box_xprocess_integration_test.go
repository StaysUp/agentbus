//go:build integration

package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/ids"
	"github.com/staysup/agentbus/jobs"
	"github.com/staysup/agentbus/packages/packagestest"
	"github.com/staysup/agentbus/queue"
)

// claudeAgent saves a claude agent on the person's own login and home, and
// answers its id.
func claudeAgent(t *testing.T, x *xproc, name string) string {
	t.Helper()
	return agentOf(t, x, map[string]any{"name": name, "harness": "claude", "access": "subscription"})
}

// agentOf saves body as an agent, in the person's home unless body says, and
// answers its id.
func agentOf(t *testing.T, x *xproc, body map[string]any) string {
	t.Helper()
	body["mode"] = "direct"
	if _, ok := body["home"]; !ok {
		body["home"] = "person"
	}
	code, raw := x.post("/api/v0/agents", packagestest.Fields(body))
	var a struct{ ID string }
	if code != 201 || json.Unmarshal(raw, &a) != nil || a.ID == "" {
		t.Fatalf("save agent %v: %d %s", body, code, raw)
	}
	return a.ID
}

// wallLevelOf is the level of the wall turn's start records, "" for a turn that
// never started.
func wallLevelOf(t *testing.T, x *xproc, session, turn string) string {
	t.Helper()
	for _, e := range x.sessionEvents(session) {
		if e.Kind == event.TurnStarted && e.Turn == turn && e.Wall != nil {
			return e.Wall.Level
		}
	}
	return ""
}

// What an upgrade from 0.7.8 finds, with control and a runner a process each: an
// agent stored with the box, whose home is its own, and its scratch, marked as one
// that only boxed turns run in. The agent keeps its id, its key and its home, and
// answers with no box. Its session's next turn runs with no wall, in the scratch with
// its file, and goes on from the turn before.
func TestXProcABoxedAgentAndItsScratchGoOn(t *testing.T) {
	t.Parallel()
	out := filepath.Join(t.TempDir(), "report")
	x := startServerEnv(t, nil, "claude")
	x.setAgentEnv("ABTEST_FAKE_OUT="+out, "ABTEST_FAKE_WRITE_PROMPT=first", "ABTEST_FAKE_WRITE=kept.txt=x",
		`ABTEST_FAKE_STDOUT={"type":"result","subtype":"success","result":"the first answer","session_id":"fake-resume-1"}`)
	x.addRunner("one")
	agent := agentOf(t, x, map[string]any{"name": "Builder", "harness": "claude", "access": "subscription", "home": "agent"})
	key := agentKeyOf(t, x, agent)
	turn := func(st turnStart) fakeReport {
		t.Helper()
		if state, why := waitEndedState(t, x, st.Turn); state != queue.TurnCompleted {
			t.Fatalf("turn %s: %s %q", st.Turn, state, why)
		}
		if l := wallLevelOf(t, x, st.Session, st.Turn); l != "direct" {
			t.Errorf("turn %s: wall %q, want direct", st.Turn, l)
		}
		return readReport(t, out)
	}
	code, raw := x.post("/api/v0/turns", map[string]any{"agent": agent, "prompt": "first", "scratch": "own"})
	var own turnStart
	if code != 202 || json.Unmarshal(raw, &own) != nil || own.Turn == "" {
		t.Fatalf("scratch own: %d %s", code, raw)
	}
	before := turn(own)

	x.leaveAsEarlier(&leftByEarlier{boxed: []ids.AgentID{ids.AgentID(agent)}})
	x.whileStopped(func() {
		db, err := queue.OpenFile(filepath.Join(x.serverHome, "jobs.db"), false)
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		res, err := db.Exec(`UPDATE copies SET boxed = 1 WHERE kind = 'scratch'`)
		if err != nil {
			t.Fatal(err)
		}
		if n, _ := res.RowsAffected(); n != 1 {
			t.Fatalf("%d scratches marked, want 1", n)
		}
	})

	var a struct{ ID, Home string }
	if code, raw := x.get("/api/v0/agents/" + agent); code != 200 || json.Unmarshal(raw, &a) != nil || a.ID != agent || strings.Contains(string(raw), `"box"`) || a.Home != "agent" || agentKeyOf(t, x, agent) != key {
		t.Fatalf("the agent after the upgrade: %d %s", code, raw)
	}
	after := turn(startAs(t, x, x.tok, own.Session, agent, "second"))
	for _, name := range []string{"CLAUDE_CONFIG_DIR", "HOME"} {
		was, _ := envKV(before.Env, name)
		if is, _ := envKV(after.Env, name); is != was {
			t.Errorf("%s was %q before and is %q", name, was, is)
		}
	}
	if !slices.Contains(after.Args, "fake-resume-1") && !strings.Contains(strings.Join(after.Args, " ")+after.Stdin, "the first answer") {
		t.Errorf("the next turn does not go on from the one before: %q", after.Args)
	}
	dir, there := scratchOn(x, "one", own.Session)
	if _, err := os.Stat(filepath.Join(dir, "kept.txt")); !there || err != nil {
		t.Errorf("the scratch lost its file: %v", err)
	}
}

// The package files of 0.7.8, by the lines its shipped agents had: the general ones'
// forbid but the box, and the allow list with it.
const (
	boxExceptFile = "package: general\nkind: agent\nversion: 3\ntitle: General\ndescription: Does work.\n" +
		"needs:\n  policy:\n    forbid:\n      - action: permissions\n        except: [box]\n" +
		"spec: {name: General, harness: claude, access: subscription, mode: direct}\n"
	boxAllowFile = "package: scout\nkind: agent\nversion: 3\ntitle: Scout\ndescription: Reads.\n" +
		"needs:\n  policy:\n    allow:\n      - action: read\n      - action: box\n        on: \"Box::none\"\n" +
		"spec: {name: Scout, harness: claude, access: subscription, mode: direct}\n"
)

// What 0.7.8 left with a word of the box, with control and a runner a process each:
// the packages, whose agents run, and a turn that waited in a boxed scratch, stored
// with that release's words. A key that forbids the box is warned of and stops none
// of it, and a narrower key below one with a line on the box is made and edited.
func TestXProcWhatNamesTheBoxStillLoadsAndRuns(t *testing.T) {
	t.Parallel()
	x := startServerEnv(t, nil, "claude")
	const unknown = `\"box\" is no action AgentBus knows`
	add := func(name, file string) string {
		t.Helper()
		code, raw := x.post("/api/v0/agents", map[string]any{"file": file, "name": name, "home": "person"})
		var a struct{ ID string }
		if code != 201 || json.Unmarshal(raw, &a) != nil || !strings.Contains(string(raw), unknown) {
			t.Fatalf("%s: %d %s, want it made with a warning of box", name, code, raw)
		}
		return a.ID
	}
	line := func(action string, more ...string) map[string]any {
		r := map[string]any{"action": action}
		if len(more) > 0 {
			r["on"] = more[0]
		}
		return r
	}
	general, scout := add("General", boxExceptFile), add("Scout", boxAllowFile)
	own := agentKeyOf(t, x, general)
	if code, raw := x.do("PATCH", "/api/v0/keys/"+own, map[string]any{"version": 1, "policy": map[string]any{"forbid": []any{line("permissions"), line("box")}}}); code != 200 || !strings.Contains(string(raw), unknown) {
		t.Fatalf("forbid box on an agent's key: %d %s, want it saved with a warning", code, raw)
	}

	// Two turns wait, since no runner is there yet.
	var turns []string
	for _, agent := range []string{general, scout} {
		code, raw := x.post("/api/v0/turns", map[string]any{"agent": agent, "prompt": "waits", "scratch": "own"})
		var st turnStart
		if code != 202 || json.Unmarshal(raw, &st) != nil || st.Turn == "" {
			t.Fatalf("a turn: %d %s", code, raw)
		}
		turns = append(turns, st.Turn)
	}
	x.whileStopped(func() {
		db, err := queue.OpenFile(filepath.Join(x.serverHome, "jobs.db"), false)
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		res, err := db.Exec(`UPDATE jobs SET spec = json_set(json_remove(spec, '$.agent_box'), '$.wall', 'copy', '$.scratch_own', json('true')) WHERE kind = 'turn'`)
		if err != nil {
			t.Fatal(err)
		}
		if n, _ := res.RowsAffected(); n != 2 {
			t.Fatalf("%d jobs stored as 0.7.8 did, want 2", n)
		}
	})
	x.addRunner("far")
	for _, turn := range turns {
		if state, why := waitEndedState(t, x, turn); state != queue.TurnCompleted {
			t.Errorf("a turn 0.7.8 queued: %s %q", state, why)
		}
	}

	// A key of some levels hands down a line on the box, and what it made is edited.
	type made struct{ ID, Key string }
	key := func(tok, name string, allow ...any) (k made) {
		t.Helper()
		code, raw := doAs(t, x, tok, "POST", "/api/v0/keys", map[string]any{"name": name, "policy": map[string]any{"allow": allow}})
		if code != 201 || json.Unmarshal(raw, &k) != nil || k.Key == "" {
			t.Fatalf("make the key %s: %d", name, code)
		}
		return k
	}
	above := key(x.tok, "above", line("read"), line("permissions"))
	below := key(above.Key, "below", line("read"), line("box", "Box::none"))
	for i, policy := range []map[string]any{
		{"allow": []any{line("read"), line("box", "Box::none")}, "forbid": []any{line("send")}},
		{"allow": []any{line("read")}, "forbid": []any{line("send")}},
	} {
		if code, raw := doAs(t, x, above.Key, "PATCH", "/api/v0/keys/"+below.ID, map[string]any{"version": i + 1, "policy": policy}); code != 200 {
			t.Errorf("edit %d of the key below: %d %s", i+1, code, raw)
		}
	}
	if code, raw := doAs(t, x, below.Key, "POST", "/api/v0/keys", map[string]any{"name": "more"}); code != 403 {
		t.Errorf("the key below makes a key: %d %s, want 403", code, raw)
	}
}

// A new agent across processes, its box never named: made from a file, from a listed
// package and by a turn. Each runs with no wall, and the record of its turn says so.
func TestXProcANewAgentRunsWithoutTheBox(t *testing.T) {
	t.Parallel()
	out := filepath.Join(t.TempDir(), "made")
	steps, _ := json.Marshal(map[string]any{"make one": []map[string]any{
		{"post": "/api/v0/agents " + packagestest.Agent(`{"name":"Made by a turn","harness":"claude","access":"subscription","mode":"direct","home":"person"}`), "out": out}}})
	x := startServerEnv(t, nil, "claude")
	x.setAgentEnv("ABTEST_FAKE_STEPS=" + string(steps))
	x.addRunner("far", realTemp(t))
	f := x.folders()[0]
	runs := func(agent, prompt string) {
		t.Helper()
		session, _ := sessionIn(t, x, f)
		turn := startAs(t, x, x.tok, session, agent, prompt).Turn
		if state, why := waitEndedState(t, x, turn); state != queue.TurnCompleted {
			t.Fatalf("a turn of %s: %s %q", agent, state, why)
		}
		if l := wallLevelOf(t, x, session, turn); l != "direct" {
			t.Errorf("a turn of %s: wall %q, want direct", agent, l)
		}
	}
	runs(claudeAgent(t, x, "By hand"), "make one")
	status, raw := readOut(t, out)
	var made, packed struct{ ID string }
	if status != "201" || json.Unmarshal(raw, &made) != nil || strings.Contains(string(raw), "box") {
		t.Fatalf("made by a turn: %s %s", status, raw)
	}
	runs(made.ID, "hi")
	code, raw := x.post("/api/v0/agents", map[string]any{"name": "Packed", "from": map[string]any{"package": "claude"}, "home": "person"})
	if code != 201 || json.Unmarshal(raw, &packed) != nil || strings.Contains(string(raw), "box") {
		t.Fatalf("from a package: %d %s", code, raw)
	}
	runs(packed.ID, "hi")
}

// Every codex agent starts with codex's own sandbox off and hands a command over,
// across processes: with a home of its own, in the person's, and one stored before
// 0.7.8 in the box, with no login (it kept run_command in the box, and keeps it
// without). Control decides by what the runner says it started.
func TestXProcACodexAgentHandsACommandOver(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	out, report := filepath.Join(dir, "answer"), filepath.Join(dir, "report")
	call, _ := json.Marshal(map[string]any{"name": "run_command", "arguments": map[string]any{"command": "echo handed over"}})
	x := startServerEnv(t, nil, "codex")
	x.setModelKey("openai", "sk-fake-openai-0123456789abcdef")
	x.setAgentEnv("ABTEST_FAKE_MCP_PROMPT=hand it over", "ABTEST_FAKE_MCP="+string(call), "ABTEST_FAKE_MCP_OUT="+out, "ABTEST_FAKE_OUT="+report)
	x.addRunner("far", realTemp(t))
	f := x.folders()[0]
	ofHome := func(name, home string) string {
		return agentOf(t, x, map[string]any{"name": name, "harness": "codex", "access": "api", "home": home})
	}
	own, person, stored, storedPerson := ofHome("Own", "agent"), ofHome("Person", "person"), ofHome("Stored", "agent"), ofHome("Stored person", "person")
	left := []ids.AgentID{ids.AgentID(stored), ids.AgentID(storedPerson)}
	x.leaveAsEarlier(&leftByEarlier{beforeLogin: left, boxed: left})
	for name, agent := range map[string]string{"home agent": own, "home person": person, "stored, home agent": stored, "stored, home person": storedPerson} {
		_, _ = os.Remove(out), os.Remove(report)
		session, _ := sessionIn(t, x, f)
		turn := startAs(t, x, x.tok, session, agent, "hand it over").Turn
		if state, why := waitEndedState(t, x, turn); state != queue.TurnCompleted {
			t.Fatalf("%s: %s %q", name, state, why)
		}
		args := readReport(t, report).Args
		if i := slices.Index(args, "--sandbox"); i < 0 || i+1 >= len(args) || args[i+1] != "danger-full-access" {
			t.Errorf("%s: started with %q, want --sandbox danger-full-access", name, args)
		}
		if b, err := os.ReadFile(out); err != nil || !strings.Contains(string(b), `\"state\":\"submitted\"`) {
			t.Errorf("%s: run_command answered %s, %v; want it submitted", name, b, err)
		}
		if l := wallLevelOf(t, x, session, turn); l != "direct" {
			t.Errorf("%s: wall %q", name, l)
		}
	}
}

// A command a turn hands over, by run_command or by ask_agent naming shell, runs
// in the turn's folder, with no wall, as the turn does.
func TestXProcACommandRunsAsItsTurn(t *testing.T) {
	t.Parallel()
	const line = "echo made > by-command.txt"
	for _, c := range []struct {
		tool string
		args map[string]any
	}{
		{"run_command", map[string]any{"command": line}},
		{"ask_agent", map[string]any{"agent": "shell", "prompt": line}},
	} {
		t.Run(c.tool, func(t *testing.T) {
			t.Parallel()
			out := filepath.Join(t.TempDir(), "mcp-out")
			args, _ := json.Marshal(map[string]any{"name": c.tool, "arguments": c.args})
			x := startServerEnv(t, nil, "claude")
			x.setAgentEnv("ABTEST_FAKE_MCP_PROMPT=run it", "ABTEST_FAKE_MCP="+string(args), "ABTEST_FAKE_MCP_OUT="+out)
			folder := realTemp(t)
			x.addRunner("far", folder)
			session, _ := sessionIn(t, x, x.folders()[0])
			st := startAs(t, x, x.tok, session, claudeAgent(t, x, "Lead"), "run it")
			if state, why := waitEndedState(t, x, st.Turn); state != queue.TurnCompleted {
				t.Fatalf("the asking turn: %s %q", state, why)
			}
			command := commandOf(t, out)
			if state, why := waitEndedState(t, x, command); state != queue.TurnCompleted {
				t.Fatalf("the command: %s %q", state, why)
			}
			_, raw := x.get("/api/v0/turns/" + command)
			var v struct {
				Turn struct{ Session string }
			}
			if err := json.Unmarshal(raw, &v); err != nil {
				t.Fatal(err)
			}
			if a, c := wallLevelOf(t, x, session, st.Turn), wallLevelOf(t, x, v.Turn.Session, command); a != "direct" || c != "direct" {
				t.Errorf("the turn's wall is %q and its command's %q, want direct for both", a, c)
			}
			if _, err := os.Stat(filepath.Join(folder, "by-command.txt")); err != nil {
				t.Errorf("the command did not run in the folder: %v", err)
			}
		})
	}
}

// A job as a 0.7.8 control wrote one of a boxed agent, which no control a runner
// works for sends (jobs.ProtocolVersion, 28): a proxy writes each job so, with no agent_box and wall copy, on its way to a real runner. The
// runner builds no wall, and the turn runs.
func TestXProcAnOlderControlsBoxedJobRunsWithNoWall(t *testing.T) {
	t.Parallel()
	x := startServerEnv(t, nil, "claude")
	u := mustURL(x.base)
	var rewrote atomic.Int64
	p := &httputil.ReverseProxy{Rewrite: func(r *httputil.ProxyRequest) { r.SetURL(u); r.Out.Header.Del("Accept-Encoding") }, FlushInterval: -1,
		ModifyResponse: func(r *http.Response) error {
			if r.Request.URL.Path != "/api/v0/runner/take" || r.StatusCode != 200 {
				return nil
			}
			b, err := io.ReadAll(r.Body)
			if err != nil {
				return err
			}
			const says = `"agent_box":"none",`
			rewrote.Add(int64(bytes.Count(b, []byte(says))))
			b = bytes.ReplaceAll(b, []byte(says), []byte(`"wall":"copy",`))
			r.Body, r.ContentLength = io.NopCloser(bytes.NewReader(b)), int64(len(b))
			r.Header.Del("Content-Length")
			return nil
		}}
	srv := httptest.NewServer(p)
	t.Cleanup(srv.Close)
	x.addRunnerVia(srv.URL, "far", realTemp(t))
	session, _ := sessionIn(t, x, x.folders()[0])
	st := startAs(t, x, x.tok, session, claudeAgent(t, x, "Open"), "hi")
	state, why := waitEndedState(t, x, st.Turn)
	if l := wallLevelOf(t, x, session, st.Turn); state != queue.TurnCompleted || l != "direct" || rewrote.Load() == 0 {
		t.Errorf("a boxed job: %s %q, wall %q, %d rewritten; want it run with none", state, why, l, rewrote.Load())
	}
}

// A 0.7.8 runner, which reads a job that says nothing of the box as a boxed one:
// each job it is handed says none and names no wall, for a new agent, for one
// stored with the box, and where the runner reports no wall it could build.
func TestXProcAnOlderRunnerIsToldNoBox(t *testing.T) {
	t.Parallel()
	x := startServerEnv(t, nil, "claude")
	const machine, ref = "con_00000000000000aa", "fld_00000000000000aa"
	call := func(method, path, tok string, body, out any) int {
		t.Helper()
		b, _ := json.Marshal(body)
		req, _ := http.NewRequest(method, x.base+path, bytes.NewReader(b))
		req.Header.Set("Content-Type", "application/json")
		if tok != "" {
			req.Header.Set("Authorization", "Bearer "+tok)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if resp.StatusCode == 200 || resp.StatusCode == 201 {
			_ = json.NewDecoder(resp.Body).Decode(out)
		}
		return resp.StatusCode
	}
	caps := &queue.Capabilities{OS: "linux", Machine: machine, Folders: []queue.FolderInfo{{Ref: ref, Name: "code"}}}
	var in jobs.LoginStarted
	if code := call("POST", "/api/v0/runner/login", "", jobs.EnrollRequest{Name: "old", Protocol: jobs.ProtocolVersion, Capabilities: &queue.Capabilities{Machine: machine}}, &in); code != 201 {
		t.Fatalf("the runner's sign-in: %d", code)
	}
	if code, raw := x.post("/api/v0/runners/pending/"+in.Login+"/approve", map[string]string{"code": in.Code}); code/100 != 2 {
		t.Fatalf("approve: %d %s", code, raw)
	}
	var beat jobs.RunnerBeatReply
	if code := call("POST", "/api/v0/runner/heartbeat", in.Token, jobs.RunnerBeat{Protocol: jobs.ProtocolVersion, Generation: 1, Probed: true, Capabilities: caps}, &beat); code != 200 {
		t.Fatalf("its report: %d", code)
	}
	fresh, stored := claudeAgent(t, x, "New"), claudeAgent(t, x, "Stored")
	x.leaveAsEarlier(&leftByEarlier{boxed: []ids.AgentID{ids.AgentID(stored)}})
	asked := map[string]bool{}
	for _, agent := range []string{fresh, stored} {
		session, _ := sessionIn(t, x, xFolder{Ref: ref, Machine: machine})
		asked[startAs(t, x, x.tok, session, agent, "hi").Turn] = true
	}
	for range 2 {
		var w struct {
			Job *struct {
				Turn string         `json:"turn"`
				Spec map[string]any `json:"spec"`
			} `json:"job"`
		}
		if code := call("POST", "/api/v0/runner/take", in.Token, jobs.TakeRequest{Protocol: jobs.ProtocolVersion, Lane: queue.LaneInteractive}, &w); code != 200 || w.Job == nil {
			t.Fatalf("take: %d %+v", code, w)
		}
		if !asked[w.Job.Turn] {
			t.Fatalf("it was handed turn %s, want one of %v", w.Job.Turn, asked)
		}
		delete(asked, w.Job.Turn)
		if _, walled := w.Job.Spec["wall"]; w.Job.Spec["agent_box"] != "none" || walled {
			t.Errorf("turn %s says agent_box %v, wall %v; want none, and no wall", w.Job.Turn, w.Job.Spec["agent_box"], w.Job.Spec["wall"])
		}
	}
}
