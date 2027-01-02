//go:build integration

package main

// An agent's own login in its home (DESIGN_login_folders L1, L2, his
// decisions 2026-12-21), with control (agentbus server) and a separate
// runner process. The person signs the home in by running, on the runner's
// machine, the tool's own line the runner reports for it. The stand-in tool keeps its login in the switch's
// folder as claude and codex do on Linux (fakeHomeLogin).

import (
	"encoding/json"
	"errors"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/staysup/agentbus/harness"
	"github.com/staysup/agentbus/packages/packagestest"
)

// homeLoginRig is control, one runner holding one folder, and what a test
// of an agent's own login reads.
type homeLoginRig struct {
	x                    *xproc
	runner               string // its runner's name, "" for the only one
	root                 string // the runner's folder, its real path
	person               string // the runner machine's HOME: the person's own
	out, argv            string // the stand-in's turn report and its sign-in argv
	folderRef, machine   string
	runnerEnv, loginEnvs []string
	// reports is held for writing while control gets none of the runner's
	// reports (holdReports).
	reports sync.RWMutex
}

// front is control's address for the rig's runner: a proxy that passes all on,
// each report of the runner once reports lets it.
func (g *homeLoginRig) front(t *testing.T) string {
	t.Helper()
	u := mustURL(g.x.base)
	p := &httputil.ReverseProxy{Rewrite: func(r *httputil.ProxyRequest) { r.SetURL(u) }, FlushInterval: -1}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v0/runner/heartbeat" {
			g.reports.RLock()
			g.reports.RUnlock()
		}
		p.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

// holdReports keeps the runner's reports from control until the function it
// answers is called, or the test ends. One that passed before was read before,
// so control learns nothing of what changes on the machine from here on,
// however many probes run.
func (g *homeLoginRig) holdReports(t *testing.T) (release func()) {
	t.Helper()
	g.reports.Lock()
	release = sync.OnceFunc(g.reports.Unlock)
	t.Cleanup(release)
	return release
}

func newHomeLoginRig(t *testing.T, probeMS string, serverEnv ...string) *homeLoginRig {
	t.Helper()
	return newHomeLoginRigEnv(t, probeMS, nil, serverEnv...)
}

// newHomeLoginRigEnv is newHomeLoginRig whose runner gives its agents agentEnv too,
// after the rig's own.
func newHomeLoginRigEnv(t *testing.T, probeMS string, agentEnv []string, serverEnv ...string) *homeLoginRig {
	t.Helper()
	g := &homeLoginRig{runner: "r", person: t.TempDir(), out: filepath.Join(t.TempDir(), "report.json"), argv: filepath.Join(t.TempDir(), "argv.json")}
	g.x = startServerEnv(t, append([]string{"AGENTBUS_TEST_PROBE_MS=" + probeMS}, serverEnv...))
	// The person's own codex login on the runner's machine, at its default
	// place, which no turn of an agent with its own home may reach.
	if err := os.MkdirAll(filepath.Join(g.person, ".codex"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(g.person, ".codex", "auth.json"), []byte("PERSON-LOGIN"), 0o600); err != nil {
		t.Fatal(err)
	}
	// The person's shell may point claude back at the default login: no
	// command on a home's login may keep it (harness.HomeLoginEnv).
	g.x.setAgentEnv("HOME="+g.person, "CODEX_HOME="+filepath.Join(g.person, ".codex"), "ABTEST_FAKE_HOME_LOGIN=1", "ABTEST_FAKE_STDOUT=done", "ABTEST_FAKE_OUT="+g.out,
		"CLAUDE_CONFIG_DIR=", "CLAUDE_SECURESTORAGE_CONFIG_DIR=/person/own/store")
	// Every credential source, in the runner's environment as a machine's
	// may hold them (round 1, P1): a turn on a home's own login sees each at
	// the value AgentBus gives it (assertOnlyPins).
	for _, k := range append(slices.Clone(xprocClaudeClear), xprocCodexClear...) {
		if k != "CLAUDE_CODE_OAUTH_TOKEN" { // already the fake's machine login (fakeLoginVars)
			g.x.setAgentEnv(k + "=inherited-" + k)
		}
	}
	g.x.setAgentEnv("ANTHROPIC_CONFIG_DIR=/person/.config/anthropic")
	g.x.setAgentEnv(agentEnv...)
	folder := realTemp(t)
	if err := os.WriteFile(filepath.Join(folder, "a.txt"), []byte("one\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	g.x.addRunnerVia(g.front(t), "r", folder)
	root, err := filepath.EvalSymlinks(g.x.runnerHomes["r"])
	if err != nil {
		t.Fatal(err)
	}
	g.root = root
	fs := g.x.folders()
	g.folderRef, g.machine = fs[0].Ref, fs[0].Machine
	return g
}

// xprocClaudeClear and xprocCodexClear are the variables that select
// another credential, as the vendors' docs name them (code.claude.com/docs/
// en/authentication and /env-vars; codex-rs/login/src/auth/manager.rs;
// read 2026-12-21): named here, not read from the harness's data.
var (
	xprocClaudeClear = []string{"ANTHROPIC_AUTH_TOKEN", "ANTHROPIC_API_KEY", "CLAUDE_CODE_OAUTH_TOKEN",
		"CLAUDE_CODE_OAUTH_REFRESH_TOKEN", "CLAUDE_CODE_OAUTH_SCOPES", "ANTHROPIC_PROFILE",
		"ANTHROPIC_FEDERATION_RULE_ID", "ANTHROPIC_ORGANIZATION_ID", "CLAUDE_CODE_USE_BEDROCK", "CLAUDE_CODE_USE_VERTEX"}
	xprocCodexClear = []string{"CODEX_ACCESS_TOKEN", "CODEX_API_KEY", "OPENAI_API_KEY"}
)

// assertOnlyPins fails unless a turn of harnessName on the login in the
// agent home home saw every credential source at the value AgentBus gives
// it (harness.HomeLoginPins): no variable that selects another credential,
// and every store in the home. For claude it reads the same in the turn's
// --settings env block too, the layer above every settings file the agent
// or its folder can write (round 2, finding 1).
func assertOnlyPins(t *testing.T, harnessName, home string, rep fakeReport) {
	t.Helper()
	clear, stores := xprocCodexClear, map[string]string{"CODEX_HOME": filepath.Join(home, ".codex")}
	if harnessName == "claude" {
		clear = xprocClaudeClear
		stores = map[string]string{"CLAUDE_CONFIG_DIR": filepath.Join(home, ".claude"),
			"CLAUDE_SECURESTORAGE_CONFIG_DIR": filepath.Join(home, ".claude"), "ANTHROPIC_CONFIG_DIR": filepath.Join(home, ".config", "anthropic")}
	}
	for _, k := range clear {
		if v, ok := envKV(rep.Env, k); ok {
			t.Errorf("the %s turn on its home's login got %s=%q", harnessName, k, v)
		}
	}
	for k, want := range stores {
		if v, _ := envKV(rep.Env, k); v != want {
			t.Errorf("the %s turn on its home's login got %s=%q, want %q", harnessName, k, v, want)
		}
	}
	if harnessName != "claude" {
		return
	}
	i := slices.Index(rep.Args, "--settings")
	if i < 0 || i+1 >= len(rep.Args) {
		t.Fatalf("the claude turn has no --settings: %q", rep.Args)
	}
	var set struct {
		Env map[string]string `json:"env"`
	}
	if err := json.Unmarshal([]byte(rep.Args[i+1]), &set); err != nil {
		t.Fatalf("the claude turn's --settings: %v", err)
	}
	if set.Env["ANTHROPIC_BASE_URL"] == "" {
		t.Errorf("the claude turn's --settings lost the gateway URL: %v", set.Env)
	}
	for _, k := range clear {
		if v, ok := set.Env[k]; !ok || v != "" {
			t.Errorf("the claude turn's --settings env %s=%q (set %v), want pinned empty", k, v, ok)
		}
	}
	for k, want := range stores {
		if v := set.Env[k]; v != want {
			t.Errorf("the claude turn's --settings env %s=%q, want %q", k, v, want)
		}
	}
}

// agent saves an agent of harness on its own login in Copy mode, with home.
func (g *homeLoginRig) agent(t *testing.T, name, harnessName, home string) string {
	t.Helper()
	agentBody := map[string]any{"name": name, "harness": harnessName, "access": "subscription", "mode": "direct", "home": home}
	code, raw := g.x.post("/api/v0/agents", packagestest.Fields(agentBody))
	var ag struct {
		ID string `json:"id"`
	}
	if code/100 != 2 || json.Unmarshal(raw, &ag) != nil || ag.ID == "" {
		t.Fatalf("saving agent %s: %d %s", name, code, raw)
	}
	return ag.ID
}

// turn runs one Copy turn of agent and answers it and the stand-in's report.
func (g *homeLoginRig) turn(t *testing.T, agent, prompt string) (turnStart, fakeReport) {
	t.Helper()
	_ = os.Remove(g.out)
	code, st := g.x.startTurnX(map[string]any{"folder_ref": g.folderRef, "machine": g.machine, "agent": agent, "prompt": prompt, "mode": "direct"})
	if code/100 != 2 {
		t.Fatalf("the turn of %s: %d %+v", agent, code, st)
	}
	g.x.waitTurnEnd(st.Turn, "completed")
	b, err := os.ReadFile(g.out)
	if err != nil {
		t.Fatalf("the stand-in reported nothing: %v", err)
	}
	var rep fakeReport
	if err := json.Unmarshal(b, &rep); err != nil {
		t.Fatal(err)
	}
	return st, rep
}

// toolIn finds a tool where line names it, by its full path: the runner's stand-in,
// in a folder of its own. A line that names none, or no program, finds none.
func toolIn(line string) func(string) (string, error) {
	return func(name string) (string, error) {
		for _, w := range strings.Fields(line) {
			if fi, err := os.Stat(w); filepath.IsAbs(w) && filepath.Base(w) == name && err == nil && fi.Mode()&0o111 != 0 {
				return w, nil
			}
		}
		return "", fs.ErrNotExist
	}
}

// pathIn is the PATH line sets, its runner's: a tool finds there what it starts.
func pathIn(line string) string {
	_, v, _ := strings.Cut(line, " PATH=")
	if q, ok := strings.CutPrefix(v, "'"); ok { // quoted: a folder has a space in its name
		v, _, _ = strings.Cut(q, "'")
		return v
	}
	v, _, _ = strings.Cut(v, " ")
	return v
}

// run runs line in a shell on the runner's machine, as the person does:
// the tools not on its PATH, and the person's HOME. It answers the exit
// code and what it printed.
func (g *homeLoginRig) run(t *testing.T, line string) (int, string) {
	t.Helper()
	cmd := exec.Command("/bin/sh", "-c", line)
	cmd.Env = append(ownEnv(t).Environ(),
		"PATH=/usr/bin:/bin", // a shell that does not find the tool
		"HOME="+g.person, "ABTEST_FAKE_AGENT=1", "ABTEST_FAKE_HOME_LOGIN=1", "ABTEST_FAKE_LOGIN_ARGV="+g.argv,
		"CLAUDE_CONFIG_DIR=", "CODEX_HOME=", "CLAUDE_SECURESTORAGE_CONFIG_DIR=/person/own/store")
	out, err := cmd.CombinedOutput()
	code := 0
	if ee, ok := err.(*exec.ExitError); ok {
		code = ee.ExitCode()
	} else if err != nil {
		t.Fatalf("%s: %v", line, err)
	}
	return code, string(out)
}

// refused runs one Copy turn of agent whose home is not signed in: it ends
// failed, no agent started, and it answers its error.
func (g *homeLoginRig) refused(t *testing.T, agent, prompt string) string {
	t.Helper()
	_ = os.Remove(g.out)
	code, st := g.x.startTurnX(map[string]any{"folder_ref": g.folderRef, "machine": g.machine, "agent": agent, "prompt": prompt, "mode": "direct"})
	if code/100 != 2 {
		t.Fatalf("the turn of %s: %d %+v", agent, code, st)
	}
	g.x.waitTurnEnd(st.Turn, "failed")
	if _, err := os.Stat(g.out); err == nil {
		t.Errorf("%q: the agent ran though its home is not signed in", prompt)
	}
	_, why := g.x.turnOf(st.Turn)
	return why
}

// homeRow is one logins row of GET /api/v0/runners.
type homeRow struct {
	Login, Home, Line string
	Own, Ended        bool
}

// homeLogin is the row GET /api/v0/runners reads for agent and harness on
// the rig's runner, with Login "" when it lists none.
func (g *homeLoginRig) homeLogin(t *testing.T, agent, harnessName string) homeRow {
	t.Helper()
	code, raw := g.x.get("/api/v0/runners")
	var page struct {
		Runners []struct {
			Name   string `json:"name"`
			Logins []struct {
				Agent, Harness, Login, Home, Line string
				Own, Ended                        bool
			} `json:"logins"`
		} `json:"runners"`
	}
	if code != 200 || json.Unmarshal(raw, &page) != nil {
		t.Fatalf("GET /api/v0/runners: %d %s", code, raw)
	}
	for _, r := range page.Runners {
		for _, l := range r.Logins {
			if (g.runner == "" || r.Name == g.runner) && l.Agent == agent && l.Harness == harnessName {
				return homeRow{Login: l.Login, Home: l.Home, Line: l.Line, Own: l.Own, Ended: l.Ended}
			}
		}
	}
	return homeRow{}
}

func (g *homeLoginRig) waitHomeLogin(t *testing.T, agent, harnessName, want string) homeRow {
	t.Helper()
	var row homeRow
	waitFor(t, "the runner to report "+harnessName+" of "+agent+" "+want, func() bool {
		row = g.homeLogin(t, agent, harnessName)
		return row.Login == want
	})
	return row
}

// #852: a home: agent Claude turn of an agent saved before 0.7.8 (one made
// since runs on the machine's login, TestXProcPackageAgentOnTheMachinesLogin)
// whose home is not signed in, or not made
// yet, ends with the line, and no agent runs, though the person is signed in
// on the machine. The runner reports the home with the tool's own line
// that signs it in; the person runs that line, the report reads yes, and
// the next turn runs on the home's login with every credential source
// pinned. The tool's sign-in link reaches the person's terminal and no
// event, file or reply. Signed out with the tool's own logout, the agent's
// next turn ends failed naming the line. A home: person agent is unchanged
// throughout.
func TestXProcAgentOwnLoginInItsHome(t *testing.T) {
	t.Parallel()
	g := newHomeLoginRig(t, "2000")
	own := g.agent(t, "Builder", "claude", "agent")
	savedBefore(g.x, own)
	mine := g.agent(t, "Mine", "claude", "person")
	home := filepath.Join(g.root, "work", "homes", "agents", own)
	conf := filepath.Join(home, ".claude")

	first := g.refused(t, own, "before")
	row := g.waitHomeLogin(t, own, "claude", "no")
	// The line's exact form is pinned in harness's TestHomeLoginLine: the
	// tool's own sign-in, every credential source removed with env -u.
	claudeH, _ := harness.Get("claude")
	if want := harness.HomeLoginLine(claudeH.Info(), home, toolIn(row.Line), pathIn(row.Line)); row.Home != home || row.Line != want || row.Own ||
		!strings.HasPrefix(want, "env -u ") || !strings.Contains(want, " CLAUDE_CONFIG_DIR="+conf+" ") || !strings.HasSuffix(want, " auth login") {
		t.Fatalf("the reported home: %+v, want home %s and line %s", row, home, want)
	}
	if want := "Claude Code isn't logged in for this agent on r. Copy the login line from the agent's page in the cockpit, under Logins, and run it there, then send again in a minute. Or give the agent a key, or use an agent that has your own login."; first != want {
		t.Errorf("the first turn's error %q, want %q", first, want)
	}
	if second := g.refused(t, own, "still not"); second != first {
		t.Errorf("control's refusal %q, want the runner's words %q", second, first)
	}

	// The person runs the reported line, as it is.
	code, out := g.run(t, row.Line)
	if code != 0 {
		t.Fatalf("%s: exit %d, %q", row.Line, code, out)
	}
	if !strings.Contains(out, fakeStandInLink) {
		t.Errorf("the tool's sign-in screen did not reach the terminal: %q", out)
	}
	var argv []string
	// Finding 6 (2026-12-22): the sign-in carries the settings-layer pins
	// the probe and the turns carry (harness.HomeCommand), then auth login.
	if want := harness.HomeCommand(claudeH.Info(), home, []string{"auth", "login"}); func() bool {
		b, err := os.ReadFile(g.argv)
		return err != nil || json.Unmarshal(b, &argv) != nil || !slices.Equal(argv, want)
	}() {
		t.Errorf("the vendor's command ran as %q, want %q", argv, want)
	}
	if fi, err := os.Lstat(filepath.Join(conf, ".credentials.json")); err != nil || !fi.Mode().IsRegular() {
		t.Fatalf("the sign-in is not in the agent's home: %v", err)
	}
	if row = g.waitHomeLogin(t, own, "claude", "yes"); !row.Own {
		t.Errorf("a home read signed in is not kept as one with its own login: %+v", row)
	}

	// Signed in: the home's own login, nothing of the person's.
	st, rep := g.turn(t, own, "after")
	assertOnlyPins(t, "claude", home, rep)

	// The person's agent is unchanged: no agent home, the local login.
	_, rep = g.turn(t, mine, "person")
	if v, _ := envKV(rep.Env, "CLAUDE_CONFIG_DIR"); strings.HasPrefix(v, g.root) {
		t.Errorf("the person's agent: CLAUDE_CONFIG_DIR %q is in the runner's folder", v)
	}

	// The sign-in link is nowhere but the terminal: not in the turn's reply
	// or events, and in no file of control's or the runner's folder.
	for _, p := range []string{"/api/v0/turns/" + st.Turn, "/api/v0/sessions/" + st.Session + "/events", "/api/v0/runners"} {
		if _, raw := g.x.get(p); strings.Contains(string(raw), "STANDIN-LINK") {
			t.Errorf("GET %s holds the sign-in link", p)
		}
	}
	for _, dir := range []string{g.x.serverHome, g.root} {
		filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
			if err != nil || !d.Type().IsRegular() {
				return nil
			}
			if b, err := os.ReadFile(p); err == nil && strings.Contains(string(b), "STANDIN-LINK") {
				t.Errorf("%s holds the sign-in link", p)
			}
			return nil
		})
	}

	// Signed out with the tool's own logout: the next turn ends failed and
	// says where the login line is; it does not run on the person's login.
	claude, err := toolIn(row.Line)("claude")
	if err != nil {
		t.Fatalf("the line names no claude by its path: %s", row.Line)
	}
	if code, out := g.run(t, "CLAUDE_CONFIG_DIR="+conf+" "+claude+" auth logout"); code != 0 {
		t.Fatalf("the tool's logout: exit %d, %q", code, out)
	}
	if row = g.waitHomeLogin(t, own, "claude", "no"); !row.Own {
		t.Fatalf("after sign-out the home is no longer kept as its own: %+v", row)
	}
	_ = os.Remove(g.out)
	code2, st2 := g.x.startTurnX(map[string]any{"folder_ref": g.folderRef, "machine": g.machine, "agent": own, "prompt": "signed out", "mode": "direct"})
	if code2/100 != 2 {
		t.Fatalf("the turn after sign-out: %d %+v", code2, st2)
	}
	g.x.waitTurnEnd(st2.Turn, "failed")
	if _, raw := g.x.get("/api/v0/turns/" + st2.Turn); !strings.Contains(string(raw), `"error":"Claude Code is logged out for this agent on r. Copy the login line from the agent's page in the cockpit, under Logins, and run it there, then send again in a minute. Or give the agent a key, or use an agent that has your own login."`) {
		t.Errorf("the refused turn does not say where the login line is: %s", raw)
	}
	if !strings.Contains(row.Line, " auth login") || !strings.Contains(row.Line, "CLAUDE_CONFIG_DIR="+conf) {
		t.Errorf("GET /api/v0/runners does not hold the login line: %+v", row)
	}
	if _, err := os.Stat(g.out); err == nil {
		t.Error("the agent ran after its home was signed out")
	}
}

// Codex, the same (#852): a turn before the sign-in ends with the line and
// reaches nothing of the person's auth.json. The person runs
// the reported line, which signs the home in with file storage pinned and
// writes the home's own auth.json, never through a link into the person's;
// a turn then runs on the home's login, its pin on its command line, and a
// later turn never replaces the home's own login with a link.
func TestXProcCodexOwnLoginInItsHome(t *testing.T) {
	t.Parallel()
	g := newHomeLoginRig(t, "2000")
	own := g.agent(t, "Coder", "codex", "agent")
	home := filepath.Join(g.root, "work", "homes", "agents", own)
	conf := filepath.Join(home, ".codex")
	auth := filepath.Join(conf, "auth.json")
	pin := `cli_auth_credentials_store="file"`
	person := func() {
		t.Helper()
		if b, err := os.ReadFile(filepath.Join(g.person, ".codex", "auth.json")); err != nil || string(b) != "PERSON-LOGIN" {
			t.Fatalf("the person's own auth.json changed: %q %v", b, err)
		}
	}

	first := g.refused(t, own, "before")
	row := g.waitHomeLogin(t, own, "codex", "no")
	bin, err := toolIn(row.Line)("codex")
	if err != nil {
		t.Fatalf("the line names no codex by its path: %s", row.Line)
	}
	word := pathIn(row.Line)
	if word == "" {
		t.Fatalf("the line sets no PATH: %s", row.Line)
	}
	if strings.Contains(row.Line, " PATH='") {
		word = "'" + word + "'"
	}
	if want := "env -u CODEX_ACCESS_TOKEN -u CODEX_API_KEY -u OPENAI_API_KEY CODEX_HOME=" + conf + " PATH=" + word + " " + bin + ` -c '` + pin + `' login`; row.Line != want || row.Home != home {
		t.Fatalf("the reported home: %+v, want line %s", row, want)
	}
	if want := "Codex isn't logged in for this agent on r. Copy the login line from the agent's page in the cockpit, under Logins, and run it there, then send again in a minute. Or give the agent a key, or use an agent that has your own login."; first != want {
		t.Errorf("the first turn's error %q, want %q", first, want)
	}
	if _, err := os.Lstat(auth); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the agent's home holds an auth.json before its sign-in: %v", err)
	}

	if code, out := g.run(t, row.Line); code != 0 {
		t.Fatalf("%s: exit %d, %q", row.Line, code, out)
	}
	var argv []string
	if b, err := os.ReadFile(g.argv); err != nil || json.Unmarshal(b, &argv) != nil || !slices.Equal(argv, []string{"-c", pin, "login"}) {
		t.Errorf("the vendor's command ran as %q (%v), want -c %s login", argv, err, pin)
	}
	person()
	if fi, err := os.Lstat(auth); err != nil || !fi.Mode().IsRegular() {
		t.Fatalf("the home's login is not a file of its own: %v", err)
	}
	g.waitHomeLogin(t, own, "codex", "yes")

	_, rep := g.turn(t, own, "after")
	if i := slices.Index(rep.Argv, pin); i < 1 || rep.Argv[i-1] != "-c" || !slices.Contains(rep.Argv[i:], "exec") {
		t.Errorf("signed in: the storage pin is not on the turn's command line before exec: %q", rep.Argv)
	}
	assertOnlyPins(t, "codex", home, rep)
	if fi, err := os.Lstat(auth); err != nil || !fi.Mode().IsRegular() {
		t.Errorf("after a turn the home's login is no longer its own file: %v", err)
	}
	person()
}

// A new agent that needs a login of its own on the machine has its row and its
// login line before any turn, on a machine that is there and on one that joins
// later. The person runs the line, and the agent's first message runs. The
// machines probe once an hour here, so nothing waits for a probe of the clock:
// the new agent itself asks for one. One more than its row needed may be waiting
// or under way, which can read the new login, so the runner's reports are held
// from before the login: the row still reads no as the first message runs. An
// agent on a key or on the machine's login gets no home ahead. A key that may not
// see the agent is not told of it. Removing the agent, which ran on one machine
// only, takes its home from both.
func TestXProcNewAgentsLoginLineComesBeforeItsFirstMessage(t *testing.T) {
	t.Parallel()
	g := newHomeLoginRig(t, "3600000")
	homes := filepath.Join(g.root, "work", "homes", "agents")
	claude := g.agent(t, "Builder", "claude", "agent")
	code, raw := g.x.post("/api/v0/agents", packagestest.Fields(map[string]any{"name": "Keyed", "harness": "codex", "access": "api", "mode": "direct", "home": "agent"}))
	var keyed struct{ ID string }
	if code/100 != 2 || json.Unmarshal(raw, &keyed) != nil || keyed.ID == "" {
		t.Fatalf("saving the agent on a key: %d %s", code, raw)
	}
	agy := g.agent(t, "Researcher", "agy", "agent")
	own := g.agent(t, "Coder", "codex", "agent")

	row := g.waitHomeLogin(t, own, "codex", "no")
	home := filepath.Join(homes, own)
	codex, _ := harness.Get("codex")
	if row.Home != home || row.Line != harness.HomeLoginLine(codex.Info(), home, toolIn(row.Line), pathIn(row.Line)) || row.Own {
		t.Fatalf("the new agent's row: %+v, want home %s", row, home)
	}
	g.waitHomeLogin(t, agy, "agy", "no")
	for _, id := range []string{claude, keyed.ID} {
		if _, err := os.Lstat(filepath.Join(homes, id)); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("agent %s, which needs no login of its own, has a home ahead: %v", id, err)
		}
	}

	var blind struct{ Key string }
	if code, raw := g.x.post("/api/v0/keys", map[string]any{"name": "blind", "policy": map[string]any{"forbid": []any{map[string]any{"action": "getAgent"}}}}); code != 201 || json.Unmarshal(raw, &blind) != nil {
		t.Fatalf("a key: %d %s", code, raw)
	}
	if code, raw := doAs(t, g.x, blind.Key, "GET", "/api/v0/runners", nil); code != 200 || strings.Contains(string(raw), own) {
		t.Errorf("a key that may not see the agent reads its row: %d %s", code, raw)
	}

	release := g.holdReports(t)
	if code, out := g.run(t, row.Line); code != 0 {
		t.Fatalf("%s: exit %d, %q", row.Line, code, out)
	}
	if now := g.homeLogin(t, own, "codex"); now.Login != "no" {
		t.Fatalf("the row reads %q before a probe: this test must send the first message while it reads no", now.Login)
	}
	_, rep := g.turn(t, own, "first")
	release()
	assertOnlyPins(t, "codex", home, rep)

	later := t.TempDir()
	t.Cleanup(func() { waitRunnerGoneAt(t, later) })
	g.x.startRunnerAt(g.x.base, "later", later)
	g.runner = "later"
	far := g.waitHomeLogin(t, own, "codex", "no").Home
	if far == home {
		t.Fatalf("both machines report the home %s", far)
	}
	if code, raw := g.x.do("DELETE", "/api/v0/agents/"+own, nil); code != 204 {
		t.Fatalf("remove the agent: %d %s", code, raw)
	}
	for _, dir := range []string{home, far} {
		waitFor(t, "the removed agent's home to go: "+dir, func() bool {
			_, err := os.Lstat(dir)
			return errors.Is(err, fs.ErrNotExist)
		})
	}
}
