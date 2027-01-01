package api

// What a package needs (needs.go): one status for an integration, a saved agent
// and the package lists, and one check before a call.

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/harness"
	"github.com/staysup/agentbus/packages"
	"github.com/staysup/agentbus/queue"
)

// runnerWith registers a runner in q that reports each harness of clis: true is
// installed.
func runnerWith(t *testing.T, q *queue.Queue, name, machine string, clis map[string]bool) {
	t.Helper()
	c := &queue.Capabilities{Machine: machine}
	for n, installed := range clis {
		row := harness.Report{Name: n, Installed: installed}
		if installed {
			row.Login = harness.LoginUnknown
		}
		c.CLIs = append(c.CLIs, row)
	}
	r, err := q.RegisterRunner(queue.DefaultTeam, name, nil, queue.HashToken("tok-"+name), c)
	if err == nil {
		err = q.RunnerSeen(r.ID) // it asks for work, as a runner does
	}
	if err != nil {
		t.Fatal(err)
	}
}

// packagesAs are the packages of path's list, as tok reads it.
func packagesAs(t *testing.T, e *env, tok string) (list PackageList, raw string) {
	t.Helper()
	code, raw := with(t, e, tok, "GET", "/api/v0/packages", "")
	if code != http.StatusOK || json.Unmarshal([]byte(raw), &list) != nil {
		t.Fatalf("packages: %d %s", code, raw)
	}
	return list, raw
}

func needsIn(t *testing.T, l PackageList, name string) *PackageNeeds {
	t.Helper()
	for _, p := range l.Packages {
		if p.Package == name {
			return p.Needs
		}
	}
	t.Fatalf("no package %s", name)
	return nil
}

const getMe = `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"gh_get_me","arguments":{}}}`

// The secret need: why says how to get the secret, in the package's words,
// while there is none, and a call is refused with it and sends nothing. The
// lists say whether it is met. A Copy turn is told neither.
func TestASecretNeedIsOneStatus(t *testing.T) {
	e, f := saveEnv(t, nil, "")
	met := func(tok string) *bool {
		t.Helper()
		l, _ := packagesAs(t, e, tok)
		n := needsIn(t, l, "gh")
		if n == nil || n.Secret == nil || n.Secret.How != ghHow || n.Secret.Short != "Make a token" || n.Secret.URL != "https://gh.example.invalid/new" {
			t.Fatalf("the list's need: %+v", n)
		}
		return n.Secret.Met
	}
	if m := met(token); m == nil || *m {
		t.Errorf("no secret set: met %v, want false", m)
	}
	if s := listInts(t, e, token).Integrations[0]; s.Ready || !strings.Contains(s.Why, "the secret integration/gh is not set") || !strings.HasSuffix(s.Why, ". "+ghHow) {
		t.Errorf("no secret set: %+v", s.IntegrationState)
	}
	// Each caller of a call: the person's key reads the how, a Copy turn not.
	code, raw := with(t, e, token, "POST", "/api/v0/mcp", getMe)
	if code != http.StatusOK || !strings.Contains(raw, ghHow) || !strings.Contains(raw, "nothing was sent") {
		t.Errorf("the person's call: %d %s", code, raw)
	}
	if _, v := rpc(t, e, mcpWriteTok, getMe); dig(v, "result", "isError") != true || !strings.Contains(resultText(v), notReady) || strings.Contains(resultText(v), ghHow) {
		t.Errorf("a Copy turn's call: %v", v)
	}
	if f.requests != 0 {
		t.Errorf("%d requests reached the service", f.requests)
	}
	if m := met(mcpWriteTok); m != nil {
		t.Errorf("a Copy turn is told met %v", *m)
	}
	_, before := packagesAs(t, e, mcpWriteTok)
	saveSecret(t, e, token, intMarked)
	if m := met(token); m == nil || !*m {
		t.Errorf("the secret set: met %v, want true", m)
	}
	if _, after := packagesAs(t, e, mcpWriteTok); after != before {
		t.Errorf("a Copy turn tells the secret was set:\n%s\n%s", before, after)
	}
	if s := listInts(t, e, token).Integrations[0]; !s.Ready || s.Why != "" {
		t.Errorf("the secret set: %+v", s.IntegrationState)
	}
}

// A package not added yet is listed with its needs, for a Copy turn without
// whether a secret of its name is kept.
func TestAPackageNotAddedShowsItsNeeds(t *testing.T) {
	e, f := integrationEnv(t)
	bundle(t, e, map[string]string{"gh": ghPackage(f.srv.URL, "")})
	setIntSecret(t, e) // kept before the add: it is not used
	if n := listInts(t, e, token).Packages[0].Needs; n == nil || n.Secret.How != ghHow || n.Secret.Met == nil || *n.Secret.Met {
		t.Errorf("the person reads %+v", n)
	}
	if n := listInts(t, e, mcpWriteTok).Packages[0].Needs; n == nil || n.Secret.How != ghHow || n.Secret.Met != nil {
		t.Errorf("a Copy turn reads %+v", n)
	}
	if code, raw := with(t, e, token, "POST", "/api/v0/integrations", addGHBody); code != http.StatusCreated || !strings.Contains(raw, "was saved before the integration was added") || !strings.Contains(raw, ghHow) {
		t.Errorf("added with a secret kept before: %d %s", code, raw)
	}
}

// A runner need is met only while a connected runner reports it installed.
// Until then the integration is not ready and its calls are refused with the
// how, unsent, its secret set or not.
func TestARunnerNeedHoldsAnIntegrationsCalls(t *testing.T) {
	const how = "Install it on the runner."
	e, f := integrationEnv(t)
	q := withIntegrations(t, e)
	e.api.cfg.Queue = q
	doc := strings.Replace(ghPackage(f.srv.URL, ""), "needs: {", "needs: {runner: [{name: codex, how: "+how+", short: Get codex, url: 'https://codex.example.invalid/'}], ", 1)
	bundle(t, e, map[string]string{"gh": doc})
	if code, raw := with(t, e, token, "POST", "/api/v0/integrations", addGHBody); code != http.StatusCreated {
		t.Fatalf("an unmet need stopped the add: %d %s", code, raw)
	}
	saveSecret(t, e, token, intMarked)
	want := "no connected runner reports codex. " + how
	listed := func(when string, want bool) {
		t.Helper()
		if _, v := rpc(t, e, mcpWriteTok, `{"jsonrpc":"2.0","id":4,"method":"tools/list"}`); strings.Contains(fmt.Sprint(v), "gh_get_me") != want {
			t.Errorf("%s: listed %v, want %v", when, !want, want)
		}
	}
	refused := func(when string) {
		t.Helper()
		if s := listInts(t, e, token).Integrations[0]; s.Ready || s.Why != want {
			t.Errorf("%s: %+v", when, s.IntegrationState)
		}
		if code, raw := with(t, e, token, "POST", "/api/v0/mcp", getMe); code != http.StatusOK || !strings.Contains(raw, want) || f.toolCalls != 0 {
			t.Errorf("%s, a call: %d %s, %d reached the service", when, code, raw, f.toolCalls)
		}
		if _, v := rpc(t, e, mcpWriteTok, getMe); !strings.Contains(resultText(v), notReady) || strings.Contains(resultText(v), how) {
			t.Errorf("%s, a Copy turn's call: %v", when, v)
		}
		l, _ := packagesAs(t, e, mcpWriteTok)
		if n := needsIn(t, l, "gh"); len(n.Runner) != 1 || n.Runner[0].Met || n.Runner[0].How != how || n.Runner[0].Short != "Get codex" || n.Runner[0].URL != "https://codex.example.invalid/" {
			t.Errorf("%s, the list: %+v", when, n.Runner)
		}
		if s := listInts(t, e, mcpWriteTok).Integrations[0]; s.Ready || s.Why != notReady {
			t.Errorf("%s, a Copy turn reads %+v", when, s.IntegrationState)
		}
	}
	how0 := want
	want = queue.NoMachine
	refused("no runner")
	want = how0
	listed("no runner", false)
	runnerWith(t, q, "bare", "con_00000000000000aa", map[string]bool{"claude": true, "codex": false})
	refused("a runner without it")
	runnerWith(t, q, "box", "con_00000000000000bb", map[string]bool{"codex": true})
	if s := listInts(t, e, token).Integrations[0]; !s.Ready || s.Why != "" {
		t.Errorf("a runner has it: %+v", s.IntegrationState)
	}
	listed("a runner has it", true)
	l, _ := packagesAs(t, e, token)
	if n := needsIn(t, l, "gh"); !n.Runner[0].Met || !*n.Secret.Met {
		t.Errorf("a runner has it, the list: %+v", n)
	}
	now := e.api.cfg.Now
	e.api.cfg.Now = func() time.Time { return now().Add(2 * queue.RunnerFresh) }
	want = "No machine is connected now. Start the runner of one."
	refused("its runner not seen since")
	e.api.cfg.Now = now
	if _, v := rpc(t, e, mcpWriteTok, getMe); dig(v, "result", "isError") == true || f.toolCalls != 1 {
		t.Errorf("a call once met: %v, %d reached the service", v, f.toolCalls)
	}
}

// A saved agent is not ready while a need of its package is unmet, with the
// package's how, and is made all the same. It keeps the package it came from
// through an edit, and a name no runner can report stays unmet.
func TestAnAgentShowsItsPackagesNeeds(t *testing.T) {
	t.Parallel()
	e := newJobsEnv(t)
	withAgents(t, e)
	runnerWith(t, e.q, "bare", "con_00000000000000cc", map[string]bool{"claude": true})
	servePackage(t, e, "1", `{"runner":[{"name":"codex","how":"Install codex."},{"name":"browseros","how":"Install BrowserOS."}]}`)
	ag := saveAgent(t, e, "POST", "/api/v0/agents", `{"from":{"package":"test_role"}}`)
	const noCodex, noBrowser = "no connected runner reports codex. Install codex.", "no connected runner reports browseros. Install BrowserOS."
	// It runs on claude, so the package's codex is no need of its own.
	if ag.Ready || ag.Why != noBrowser {
		t.Errorf("made: ready %v, %q", ag.Ready, ag.Why)
	}
	onCodex := `{"name":"Role","harness":"codex","access":"subscription"}`
	if ag = saveAgent(t, e, "PUT", "/api/v0/agents/"+string(ag.ID), onCodex); ag.Ready || ag.Why != noCodex {
		t.Errorf("moved to codex: ready %v, %q", ag.Ready, ag.Why)
	}
	runnerWith(t, e.q, "box", "con_00000000000000bb", map[string]bool{"codex": true})
	ag = saveAgent(t, e, "PUT", "/api/v0/agents/"+string(ag.ID), onCodex)
	if ag.Ready || ag.Why != noBrowser || ag.From == nil || ag.From.Package != "test_role" {
		t.Errorf("edited, with codex on a runner: %+v", ag)
	}
	read := func() SavedAgent {
		t.Helper()
		_, one := with(t, e, token, "GET", "/api/v0/agents/"+string(ag.ID), "")
		_, all := with(t, e, token, "GET", "/api/v0/agents", "")
		var a SavedAgent
		var l AgentList
		if json.Unmarshal([]byte(one), &a) != nil || json.Unmarshal([]byte(all), &l) != nil || !slices.ContainsFunc(l.Agents, func(b SavedAgent) bool { return b.ID == a.ID && b.Ready == a.Ready && b.Why == a.Why }) {
			t.Fatalf("the read and the list differ: %s %s", one, all)
		}
		return a
	}
	if a := read(); a.Ready || a.Why != noBrowser {
		t.Errorf("read: %+v", a)
	}
	l, _ := packagesAs(t, e, token)
	if n := needsIn(t, l, "test_role"); len(n.Runner) != 2 || !n.Runner[0].Met || n.Runner[1].Met {
		t.Errorf("the list: %+v", n)
	}
	// It keeps the needs it was made with: no later package changes them.
	servePackage(t, e, "2", `{"runner":[{"name":"codex","how":"Install codex."}]}`)
	if a := read(); a.Ready || a.Why != noBrowser || a.From.Version != 1 || len(a.From.Needs) != 2 || a.NeedsNote != "" {
		t.Errorf("a later version: %+v", a)
	}
	e.api.cfg.Packages = &packages.Set{}
	if a := read(); a.Ready || a.Why != noBrowser {
		t.Errorf("its package not in this release: %+v", a)
	}
	if _, err := e.q.SetLabelBy(queue.DefaultTeam, "con_00000000000000bb", "browseros@1.2", nil, nil); err != nil {
		t.Fatal(err)
	}
	if a := read(); !a.Ready || a.Why != "" {
		t.Errorf("all met: %+v", a)
	}
	if a := saveWorker(t, e, `{"name":"Own","harness":"claude","access":"subscription","mode":"direct"}`); !a.Ready || a.Why != "" {
		t.Errorf("from no package: %+v", a)
	}
}

// machineWith registers a runner in q on a machine that runs goos, and reports
// each of clis: "claude 2.1.353", or "claude" for one that gave no version.
func machineWith(t *testing.T, q *queue.Queue, name, machine, goos string, clis ...string) queue.Runner {
	t.Helper()
	c := &queue.Capabilities{Machine: machine, OS: goos, Scratch: true}
	for _, s := range clis {
		n, v, _ := strings.Cut(s, " ")
		c.CLIs = append(c.CLIs, harness.Report{Name: n, Installed: true, Version: v, Login: harness.LoginUnknown})
	}
	r, err := q.RegisterRunner(queue.DefaultTeam, name, nil, queue.HashToken("tok-"+name), c)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// A need is met by the system a machine runs and by any version known of a
// name, the runner's or a label's. runner_why says what no one machine has,
// also while each need is met on a machine of its own, and names none.
func TestARunnerNeedIsMetByWhatAMachineIs(t *testing.T) {
	t.Parallel()
	const mac, box = "con_00000000000000aa", "con_00000000000000bb"
	e := newJobsEnv(t)
	withAgents(t, e)
	servePackage(t, e, "1", `{"runner":[{"os":"linux","how":"Use a Linux machine."},{"name":"claude","version":">=2.1.358","how":"Update it.","short":"Update Claude Code",
		"platforms":{"linux":{"short":"Run the install script"}}}]}`)
	now := func(linux, claude bool, why string) {
		t.Helper()
		l, raw := packagesAs(t, e, token)
		n := needsIn(t, l, "test_role")
		if n.Runner[0].Met != linux || n.Runner[1].Met != claude || n.RunnerWhy != why {
			t.Errorf("met %v %v, %q\nwant %v %v, %q", n.Runner[0].Met, n.Runner[1].Met, n.RunnerWhy, linux, claude, why)
		}
		if strings.Contains(raw, "tests-mac") || strings.Contains(raw, "tests-box") {
			t.Errorf("the list names a machine: %s", raw)
		}
	}
	const get = " Run the install script on a Linux machine."
	now(false, false, queue.NoMachine)
	machineWith(t, e.q, "tests-mac", mac, "darwin", "claude 2.1.353")
	now(false, false, "No connected machine has Linux and claude >=2.1.358."+get)
	if _, err := e.q.SetLabelBy(queue.DefaultTeam, mac, "claude@2.1.400", nil, nil); err != nil {
		t.Fatal(err)
	}
	now(false, true, "No connected machine has Linux. Connect a Linux machine.")
	machineWith(t, e.q, "tests-box", box, "linux", "claude 2.1.353")
	now(true, true, "No connected machine has Linux and claude >=2.1.358."+get)
	ag := saveAgent(t, e, "POST", "/api/v0/agents", `{"from":{"package":"test_role"}}`)
	if want := "no connected machine has all of Linux and claude >=2.1.358; one machine must"; ag.Ready || ag.Why != want {
		t.Errorf("the agent: ready %v, %q, want %q", ag.Ready, ag.Why, want)
	}
	if _, err := e.q.SetLabelBy(queue.DefaultTeam, box, "claude@2.1.358", nil, nil); err != nil {
		t.Fatal(err)
	}
	now(true, true, "")
}

// The how of a machine's own system is the one an agent reads.
func TestAnUnmetNeedSaysHowOnItsSystem(t *testing.T) {
	t.Parallel()
	e := newJobsEnv(t)
	withAgents(t, e)
	servePackage(t, e, "1", `{"runner":[{"name":"claude","version":">=3","how":"Run the script.","platforms":{"darwin":{"how":"Run brew."}}}]}`)
	why := func(want string) {
		t.Helper()
		if ag := saveAgent(t, e, "POST", "/api/v0/agents", `{"from":{"package":"test_role"},"name":"`+fmt.Sprintf("Role %d", len(e.api.cfg.Agents.List()))+`"}`); ag.Why != want {
			t.Errorf("%q, want %q", ag.Why, want)
		}
	}
	why(queue.NoMachine)
	machineWith(t, e.q, "mac", "con_00000000000000aa", "darwin", "claude 2")
	why("no connected machine has claude >=3. Run brew.")
	// The words for one system would tell what the machines run.
	plain := keyWith(t, e, token, "plain", `"policy":{"forbid":[{"action":"listRunners"}]}`).Key
	if _, raw := with(t, e, plain, "GET", "/api/v0/agents", ""); !strings.Contains(raw, "Run the script.\"") || strings.Contains(raw, "Run brew.\",\"created") {
		t.Errorf("to a key that may not list machines: %s", raw)
	}
	machineWith(t, e.q, "box", "con_00000000000000bb", "linux", "claude 2")
	why("no connected machine has claude >=3. Run the script.")
}

// An agent made before its package needed anything, as every agent of an
// earlier release was, keeps no needs. It reads as before, by the names its
// package needs now, and a line says what else the package has come to need. An
// agent made by hand reads nothing of it.
func TestAnOlderAgentIsToldWhatItsPackageNeedsNow(t *testing.T) {
	t.Parallel()
	e := newJobsEnv(t)
	withAgents(t, e)
	servePackage(t, e, "1", "")
	old := saveAgent(t, e, "POST", "/api/v0/agents", `{"from":{"package":"test_role"}}`)
	hand := savedByHand(t, e, "Own")
	read := func(ready bool, why, note string) {
		t.Helper()
		code, raw := with(t, e, token, "GET", "/api/v0/agents/"+string(old.ID), "")
		var a SavedAgent
		if code != http.StatusOK || json.Unmarshal([]byte(raw), &a) != nil || a.Ready != ready || a.Why != why || a.NeedsNote != note || a.From.Needs != nil {
			t.Errorf("%d %s\nwant ready %v, %q, %q", code, raw, ready, why, note)
		}
		if _, raw := with(t, e, token, "GET", "/api/v0/agents/"+string(hand.ID), ""); !strings.Contains(raw, `"ready":true`) || strings.Contains(raw, "needs") {
			t.Errorf("made by hand: %s", raw)
		}
	}
	read(true, "", "")
	const codex, claude = `{"name":"codex","how":"Install codex."}`, `{"name":"claude","how":"Install claude."}`
	servePackage(t, e, "2", `{"runner":[`+codex+`,`+claude+`]}`)
	read(false, queue.NoMachine, "")
	runnerWith(t, e.q, "bare", "con_00000000000000cc", map[string]bool{"claude": false})
	read(false, "no connected runner reports claude. Install claude.", "")
	machineWith(t, e.q, "mac", "con_00000000000000aa", "darwin", "claude 2.1.353")
	read(true, "", "")
	servePackage(t, e, "3", `{"runner":[`+claude+`,{"os":"linux","how":"Use Linux."},{"name":"codex","version":">=1","how":"No."}]}`)
	read(true, "", "Package test_role is now version 3 and needs Linux. This agent, made from version 1, is not held to it; make it again from the package to be.")
	var many []string
	for i := range 4 {
		many = append(many, fmt.Sprintf(`{"name":"%s%d","version":">=%s","how":"h"}`, strings.Repeat("n", 60), i, strings.Repeat("1", 60)))
	}
	servePackage(t, e, "4", `{"runner":[`+strings.Join(many, ",")+`]}`)
	read(true, "", "Package test_role is now version 4 and needs more of a machine. This agent, made from version 1, is not held to it; make it again from the package to be.")
	e.api.cfg.Packages = &packages.Set{}
	read(true, "", "")
}

// The needs an agent is made with are in its from, and in the event of its
// create, whole: they are what its turns are placed by.
func TestAnAgentKeepsItsPackagesNeeds(t *testing.T) {
	t.Parallel()
	e := newJobsEnv(t)
	withAgents(t, e)
	const list = `[{"os":"linux","how":"Use Linux."},{"name":"claude","version":">=2 <3","how":"Install it.","platforms":{"linux":{"how":"Run it."}}}]`
	servePackage(t, e, "1", `{"runner":`+list+`}`)
	made := saveAgent(t, e, "POST", "/api/v0/agents", `{"from":{"package":"test_role"}}`)
	saveAgent(t, e, "PUT", "/api/v0/agents/"+string(made.ID), `{"name":"Renamed","harness":"claude","access":"subscription"}`)
	want := `"from":{"package":"test_role","version":1,"needs":` + list + `}`
	plain := strings.NewReplacer(`\u003e`, ">", `\u003c`, "<")
	_, raw := with(t, e, token, "GET", "/api/v0/agents/"+string(made.ID), "")
	if raw = plain.Replace(raw); !strings.Contains(raw, want) {
		t.Errorf("the agent, edited: %s\nwant %s", raw, want)
	}
	lastAgentChange(t, e) // the record holds every change now
	var got string
	for _, ev := range kindEvents(t, e, event.SettingsChanged) {
		if ev.Package != nil {
			b, _ := json.Marshal(ev.Package)
			got += `"from":` + plain.Replace(string(b))
		}
	}
	if got != want {
		t.Errorf("the create's event: %s\nwant %s", got, want)
	}
}

// onJobs runs one statement on e's queue file, for a state only time brings.
func onJobs(t *testing.T, e *env, sql string, args ...any) {
	t.Helper()
	db, err := queue.OpenFile(e.jobsDB, false)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(sql, args...); err != nil {
		t.Fatal(err)
	}
}

// waitsOf is why turn waits, as tok reads it, the same alone and in the list.
func waitsOf(t *testing.T, e *env, tok, turn string) (reason, why string) {
	t.Helper()
	_, one := with(t, e, tok, "GET", "/api/v0/turns/"+turn, "")
	code, all := with(t, e, tok, "GET", "/api/v0/turns", "")
	var o OneTurn
	var l TurnList
	if json.Unmarshal([]byte(one), &o) != nil || code != http.StatusOK || json.Unmarshal([]byte(all), &l) != nil {
		t.Fatalf("the turn: %s, the list: %d %s", one, code, all)
	}
	i := slices.IndexFunc(l.Turns, func(r Turn) bool { return r.ID == turn })
	if i < 0 || l.Turns[i].WaitReason != o.Turn.WaitReason || l.Turns[i].WaitWhy != o.Turn.WaitWhy {
		t.Fatalf("the list says another reason than the turn: %s\n%s", all, one)
	}
	return o.Turn.WaitReason, o.Turn.WaitWhy
}

// One rule decides whether a turn is refused as it is asked for, which runner
// takes it, why it waits and whether the need shows as met. Each case is a
// fleet, read all four ways: a turn queued before the fleet was so is taken or
// waits, and a new one is made or refused.
func TestOneRulePlacesATurn(t *testing.T) {
	t.Parallel()
	const macID, boxID = "con_00000000000000aa", "con_00000000000000bb"
	const (
		linux   = `{"os":"linux","how":"h"}`
		newer   = `{"name":"claude","version":">=2.1.358","how":"h"}`
		older   = `{"name":"claude","version":"<2.1.358","how":"h"}`
		browser = `{"name":"browseros","how":"h"}`
	)
	mac := func(t *testing.T, e *env) { machineWith(t, e.q, "mac", macID, "darwin", "claude 2.1.400", "codex 1") }
	box := func(t *testing.T, e *env) { machineWith(t, e.q, "box", boxID, "linux", "claude 2.1.353") }
	label := func(l string) func(*testing.T, *env) {
		return func(t *testing.T, e *env) {
			if _, err := e.q.SetLabelBy(queue.DefaultTeam, boxID, l, nil, nil); err != nil {
				t.Fatal(err)
			}
		}
	}
	hour := time.Now().Add(-time.Hour).UnixNano()
	away := func(t *testing.T, e *env) { onJobs(t, e, `UPDATE runners SET seen = ? WHERE name = 'box'`, hour) }
	stale := func(t *testing.T, e *env) { onJobs(t, e, `UPDATE runners SET reported = ? WHERE name = 'box'`, hour) }
	type fleet = []func(*testing.T, *env)
	const runs, waits, refused = "runs", "waits", "refused"
	for _, c := range []struct {
		name  string
		needs string
		fleet fleet
		on    string // the runner that takes it, for one that runs
		want  string
	}{
		{"nothing", ``, fleet{mac}, "mac", runs},
		{"a system one of two runs", linux, fleet{mac, box}, "box", runs},
		{"a system none runs", linux, fleet{mac}, "", refused},
		{"a version one of two has", newer, fleet{box, mac}, "mac", runs},
		{"a version none has", newer, fleet{box}, "", refused},
		{"a label past an old finding", newer, fleet{box, label("claude@2.1.358")}, "box", runs},
		{"a finding past a newer label", older, fleet{box, label("claude@2.1.400")}, "box", runs},
		{"a name no runner looks for", browser, fleet{mac, box}, "", refused},
		{"that name by a label", browser, fleet{mac, box, label("browseros@1.2")}, "box", runs},
		{"two needs, each on another machine", linux + "," + newer, fleet{mac, box}, "", refused},
		{"two needs on one machine", linux + "," + older, fleet{mac, box}, "box", runs},
		{"another harness is not counted", linux + `,{"name":"codex","how":"h"}`, fleet{box}, "box", runs},
		{"its machine is away", linux, fleet{mac, box, away}, "", waits},
		{"a report too old to say what is there", older, fleet{box, stale}, "", waits},
		{"a report too old, of a system", linux + "," + browser, fleet{box, label("browseros"), label("claude"), stale}, "box", runs},
		{"no machine at all", linux, nil, "", waits},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			e := newJobsEnv(t)
			withAgents(t, e)
			spec := ""
			if c.needs != "" {
				spec = `{"runner":[` + c.needs + `]}`
			}
			servePackage(t, e, "1", spec)
			ag := saveAgent(t, e, "POST", "/api/v0/agents", `{"from":{"package":"test_role"}}`)
			ask := func() (int, string, string) {
				code, raw := with(t, e, token, "POST", "/api/v0/turns", `{"agent":"`+string(ag.ID)+`","prompt":"hi"}`)
				var st Started
				_ = json.Unmarshal([]byte(raw), &st)
				return code, raw, st.Turn
			}
			// With no machine there yet, a turn is always made.
			code, raw, first := ask()
			if code != http.StatusAccepted {
				t.Fatalf("before any machine: %d %s", code, raw)
			}
			for _, f := range c.fleet {
				f(t, e)
			}

			l, _ := packagesAs(t, e, token)
			if n := needsIn(t, l, "test_role"); n != nil {
				if met := n.RunnerWhy == ""; met != (c.want == runs) {
					t.Errorf("met is %v (%q), want it as the take", met, n.RunnerWhy)
				}
			}
			if code, raw := with(t, e, token, "GET", "/api/v0/agents/"+string(ag.ID), ""); code != http.StatusOK || strings.Contains(raw, `"ready":true`) != (c.want == runs) {
				t.Errorf("the agent's ready: %s, want it as the take", raw)
			}
			reason, why := waitsOf(t, e, token, first)
			if (reason == "needs_unmet") != (c.want != runs) || (why == "") != (reason == "") {
				t.Errorf("the turn waits for %q (%q), want %s", reason, why, c.want)
			}
			code, raw, _ = ask()
			if want := map[bool]int{true: http.StatusConflict, false: http.StatusAccepted}[c.want == refused]; code != want {
				t.Errorf("a new turn: %d %s, want %d", code, raw, want)
			}
			all, err := e.q.Runners(queue.DefaultTeam)
			if err != nil {
				t.Fatal(err)
			}
			took := ""
			for _, r := range all {
				if r.Name == "box" && c.want == waits && strings.Contains(c.name, "away") {
					continue // it asks for no work
				}
				if j, _, ok, err := e.q.Take(r.ID, time.Minute, queue.LaneInteractive); err != nil {
					t.Fatal(err)
				} else if ok && j.Turn == first {
					took += r.Name
				} else if ok {
					took += "(another turn)" + r.Name
				}
			}
			if took != c.on {
				t.Errorf("taken by %q, want %q", took, c.on)
			}
		})
	}
}

// A refusal and a wait name the machine, and say what is on it, only to a key
// that may list machines, and the agent only to one that may list it. The
// words a timer keeps name neither, whoever made it.
func TestNeedsNameAMachineOnlyToWhoMayListIt(t *testing.T) {
	t.Parallel()
	e := newJobsEnv(t)
	withAgents(t, e)
	servePackage(t, e, "1", `{"runner":[{"name":"claude","version":">=3","how":"h","platforms":{"darwin":{"short":"Run brew"}}}]}`)
	ag := saveAgent(t, e, "POST", "/api/v0/agents", `{"from":{"package":"test_role"},"name":"Secret keeper"}`)
	sess := e.newSession(t, "/tmp", false) // on the one machine there is
	has := func(version string) {
		t.Helper()
		onJobs(t, e, `UPDATE runners SET name = 'secret-mac', caps = json_set(caps, '$.os', 'darwin', '$.clis', json(?))`, `[{"name":"claude","installed":true,"version":"`+version+`"}]`)
	}
	has("3.1")
	queued := startTurnOf(t, e, sess, ag.ID)
	has("2.1.353")
	plain := keyWith(t, e, token, "plain", `"policy":{"forbid":[{"action":"listRunners"}]}`).Key
	noAgents := keyWith(t, e, token, "no agents", `"policy":{"forbid":[{"action":"listAgents"},{"action":"getAgent"}]}`).Key

	const named = "Secret keeper cannot run on secret-mac: its package test_role needs claude >=3, and secret-mac has 2.1.353. Run brew there."
	const unnamed = "This agent cannot run on its session's machine: it needs claude >=3, which that machine does not have. Install claude there."
	for tok, want := range map[string]string{token: named, plain: unnamed, noAgents: unnamed} {
		code, raw := with(t, e, tok, "POST", "/api/v0/turns", `{"session":"`+sess+`","prompt":"more"}`)
		var got struct{ Error string }
		if code != http.StatusConflict || json.Unmarshal([]byte(raw), &got) != nil || got.Error != want {
			t.Errorf("refused: %d %q, want %q", code, got.Error, want)
		}
	}
	for tok, want := range map[string]string{
		token: "Waits: its agent needs claude >=3, and secret-mac has 2.1.353. Run brew there.",
		plain: "Waits: its agent needs claude >=3, which that machine does not have. Install claude there.",
	} {
		if reason, why := waitsOf(t, e, tok, queued); reason != "needs_unmet" || why != want {
			t.Errorf("waits: %q %q, want %q", reason, why, want)
		}
	}
	// Its runner finishing too is not what holds it: the next one lacks the same.
	onJobs(t, e, `UPDATE runners SET caps = json_set(caps, '$.finishing', json(?))`, `{"turns":1}`)
	if reason, why := waitsOf(t, e, token, queued); reason != "needs_unmet" {
		t.Errorf("waits while its runner finishes: %q %q", reason, why)
	}
	has("3.1")
	if reason, why := waitsOf(t, e, token, queued); reason != "runner_finishing" {
		t.Errorf("waits for the runner alone: %q %q", reason, why)
	}
}

// A timer whose agent's needs no machine meets when it is due starts nothing,
// and the record says what is missing, naming no agent and no machine.
func TestATimerWhoseNeedsAreUnmetIsSkipped(t *testing.T) {
	t.Parallel()
	x := newTimerEnv(t)
	servePackage(t, x.env, "1", `{"runner":[{"os":"linux","how":"h"}]}`)
	saveAgent(t, x.env, "POST", "/api/v0/agents", `{"from":{"package":"test_role"},"name":"Keeper"}`)
	machineWith(t, x.q, "secret-mac", "con_00000000000000aa", "darwin", "claude 1")
	x.made(t, token, `{"every":"1h","key":"test","turn":{"agent":"Keeper","prompt":"hi"}}`)
	if n := x.after(t, time.Hour); n != 0 {
		t.Fatalf("started %d turns no machine can run", n)
	}
	const want = "No machine has Linux, which this agent needs. Connect a Linux machine."
	if s := x.skips(t); len(s) != 1 || s[0].On.Reason != queue.SkipRefused || !strings.Contains(s[0].Error, want) || strings.Contains(s[0].Error, "Keeper") || strings.Contains(s[0].Error, "secret") {
		t.Errorf("told %+v, want %q", s, want)
	}
}

// The Antigravity package this release carries: its agents run on Linux, and a
// Mac with the program is told so.
func TestTheAntigravityPackageRunsOnLinux(t *testing.T) {
	t.Parallel()
	e := newJobsEnv(t)
	withAgents(t, e)
	set, err := packages.Builtin()
	if err != nil {
		t.Fatal(err)
	}
	e.api.cfg.Packages = set
	ag := saveAgent(t, e, "POST", "/api/v0/agents", `{"from":{"package":"agy"},"name":"Gemini"}`)
	turn := func() (int, string) {
		return with(t, e, token, "POST", "/api/v0/turns", `{"agent":"`+string(ag.ID)+`","prompt":"hi"}`)
	}
	machineWith(t, e.q, "mac", "con_00000000000000aa", "darwin", "agy 1.6.5")
	if code, raw := turn(); code != http.StatusConflict || !strings.Contains(raw, "No machine has Linux, which Gemini needs (package agy). Connect a Linux machine.") {
		t.Errorf("on a Mac alone: %d %s", code, raw)
	}
	machineWith(t, e.q, "box", "con_00000000000000bb", "linux", "agy 1.6.5")
	if code, raw := turn(); code != http.StatusAccepted {
		t.Errorf("with a Linux machine: %d %s", code, raw)
	}
}
