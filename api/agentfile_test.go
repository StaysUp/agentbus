package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/staysup/agentbus/agents"
	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/jobs"
	"github.com/staysup/agentbus/packages"
	"github.com/staysup/agentbus/settings"
)

// savedByHand saves a claude agent with no package, as releases before 0.7.8 saved
// one: in the store, since the API makes none now.
func savedByHand(t *testing.T, e *env, name string) agents.Agent {
	t.Helper()
	a, err := e.api.cfg.Agents.Create(agents.Fields{Name: name, Harness: "claude", Access: agents.Subscription, Mode: settings.ModeDirect, Home: agents.HomePerson})
	if err != nil {
		t.Fatal(err)
	}
	return a
}

// porter is a package file of an agent named claude, as a built-in one is, with
// needs, given as JSON, "" for none, and more of its spec.
func porter(needs, spec string) string {
	if needs != "" {
		needs = "needs: " + needs + "\n"
	}
	return "package: claude\nkind: agent\nversion: 7\ntitle: Porter\ndescription: Ports code.\n" + needs +
		"inputs: {type: object, properties: {role: {type: string, default: Ports code.}}}\n" +
		"spec: {name: Porter, description: $inputs.role, harness: claude, access: subscription, mode: direct" + spec + "}\n"
}

// withFile is a create's body with file, and more of its fields.
func withFile(file, more string) string {
	b, _ := json.Marshal(file)
	return `{"file":` + string(b) + more + `}`
}

func withBuiltin(t *testing.T, e *env) {
	t.Helper()
	set, err := packages.Builtin()
	if err != nil {
		t.Fatal(err)
	}
	e.api.cfg.Packages = set
	withAgents(t, e)
}

// An agent is made from one package. Every other create is refused with 400 and a
// sentence of at most 300 bytes that says what to send, and leaves nothing: no
// agent, no key and no event.
func TestACreateNeedsOnePackage(t *testing.T) {
	t.Parallel()
	e := newJobsEnv(t)
	withBuiltin(t, e)
	const fields = `"name":"A","harness":"claude","access":"subscription","mode":"direct"`
	file := porter("", "")
	// What there is: agents, keys, and the events of both, those due written first.
	count := func() [4]int {
		t.Helper()
		if _, err := jobs.RecordDue(e.q, e.store, nil); err != nil {
			t.Fatal(err)
		}
		l, _ := listKeysAs(t, e, token)
		return [4]int{len(e.api.cfg.Agents.List()), len(l.Keys), len(kindEvents(t, e, event.SettingsChanged)), len(kindEvents(t, e, event.KeyCreated))}
	}
	were := count()
	for _, c := range []struct{ name, body, want string }{
		{"no package", `{` + fields + `}`, noPackageIn},
		{"nothing at all", `{}`, noPackageIn},
		{"from null and file empty", `{` + fields + `,"from":null,"file":""}`, twoPackages},
		{"from null", `{` + fields + `,"from":null}`, noPackageIn},
		{"file empty", `{` + fields + `,"file":""}`, noPackageIn},
		{"from, and file empty", `{"from":{"package":"claude"},"name":"B","file":""}`, twoPackages},
		{"from, and file null", `{"from":{"package":"claude"},"name":"B","file":null}`, twoPackages},
		{"file, and from null", withFile(file, `,"name":"B","from":null`), twoPackages},
		{"a harness an input with no value gives", withFile(strings.Replace(strings.Replace(file, "properties: {", "properties: {tool: {type: string}, ", 1), "harness: claude", "harness: $inputs.tool", 1), `,"harness":"claude"`),
			"harness: package claude takes its tool from an input, and the body cannot give it. Send its input with.tool in place of harness"},
		{"both", withFile(file, `,"from":{"package":"claude"}`), twoPackages},
		{"another harness than from's", `{"from":{"package":"claude"},"harness":"codex"}`, "harness: package claude runs on claude, and the body cannot change it. Use a package of that tool, such as codex"},
		{"another harness than the file's", withFile(file, `,"harness":"codex"`), "harness: package claude runs on claude, and the body cannot change it. Use a package of that tool, such as codex"},
		{"a harness its input gives", `{"from":{"package":"reviewer"},"harness":"codex"}`, "Send its input with.harness in place of harness"},
		{"a harness its input does not give", `{"from":{"package":"reviewer"},"harness":"agy"}`, "Use a package of that tool, such as agy"},
		{"another harness than the input sent", `{"from":{"package":"reviewer"},"with":{"harness":"codex"},"harness":"claude"}`, "package reviewer runs on codex"},
		{"no harness", `{"from":{"package":"claude"},"harness":""}`, "harness: package claude runs on claude"},
		{"a harness nobody knows", `{"from":{"package":"claude"},"harness":"` + strings.Repeat("x", 4000) + `"}`, "Use that tool's own package"},
		{"the harness in another case", `{"from":{"package":"claude"},"Harness":"codex"}`, "Harness: is not a field"},
		{"the harness in another case, with a file", withFile(file, `,"Harness":"codex"`), "Harness: is not a field"},
		{"a file that is not one", withFile("package: [", ""), "file: the package is not valid YAML or JSON"},
		{"a file with a field nobody knows", withFile(file+"colour: red\n", ""), "file: colour: is not a field of a package"},
		{"a file of no harness", withFile(strings.Replace(file, "harness: claude, ", "", 1), ""), "file: spec.harness: is required"},
		{"a file that says its source", withFile(file+"source: builtin\n", ""), "file: source: is set by control"},
		{"a file of another kind", withFile("package: p\nkind: policy\nversion: 1\ntitle: P\ndescription: P.\nspec: {forbid: [{action: send}]}\n", ""), "file: kind: must be agent; a package of another kind is added at that kind's own route"},
		{"a file over 64 KiB", withFile(file+strings.Repeat("#", packages.MaxSize), ""), "file: a package is at most 65536 bytes"},
		{"an input the file has not", withFile(file, `,"with":{"colour":"red"}`), "with.colour: is not an input of package claude"},
	} {
		code, raw := with(t, e, token, "POST", "/api/v0/agents", c.body)
		var said struct{ Error string }
		if code != http.StatusBadRequest || json.Unmarshal([]byte(raw), &said) != nil || !strings.Contains(said.Error, c.want) || len(said.Error) > event.ErrorLineMax {
			t.Errorf("%s: %d %s (%d bytes), want 400 with %q", c.name, code, raw, len(said.Error), c.want)
		}
	}
	for _, want := range []string{`{"from": {"package": "claude"}}`, "GET /api/v0/packages?kind=agent"} {
		if !strings.Contains(noPackageIn, want) {
			t.Errorf("the refusal of no package lacks %s", want)
		}
	}
	if are := count(); are != were {
		t.Errorf("the refused creates left agents, keys, agent events and key events %v, were %v", are, were)
	}
	// The package's own harness is no other one.
	for _, body := range []string{`{"from":{"package":"claude"},"name":"Same","harness":"claude"}`, withFile(file, `,"harness":"claude"`), `{"from":{"package":"reviewer"},"with":{"harness":"codex"},"harness":"codex"}`} {
		if code, raw := with(t, e, token, "POST", "/api/v0/agents", body); code != http.StatusCreated {
			t.Errorf("the same harness: %d %s", code, raw)
		}
	}
}

// An agent from a file named as a built-in package is made as one by name is: with
// its inputs, the body's fields over it, its needs and its lines. Its from says
// file, in the reply, the row and the event, and nothing reads the built-in
// package for it.
func TestAnAgentFromAFile(t *testing.T) {
	t.Parallel()
	e := newJobsEnv(t)
	withBuiltin(t, e)
	machineWith(t, e.q, "mac", "con_00000000000000aa", "darwin")
	const needs = `[{"os":"linux","how":"Use Linux."},{"name":"claude","version":">=2","how":"Ask Sam for it."}]`
	file := porter(`{"runner":`+needs+`,"policy":{"forbid":[{"action":"send"}]}}`, "")
	made := saveAgent(t, e, "POST", "/api/v0/agents", withFile(file, `,"with":{"role":"Ports Go."},"name":"Mine","model":"opus"`))
	if made.Name != "Mine" || made.Model != "opus" || made.Description != "Ports Go." || made.Harness != "claude" || made.Mode != "direct" {
		t.Errorf("made %+v", made)
	}
	if got := linesOf(t, e, made); !strings.HasPrefix(got, `{"forbid":[{"action":"send"}]}`) {
		t.Errorf("its key's lines: %s", got)
	}
	want := `{"package":"claude","version":7,"source":"file","needs":` + needs + `}`
	is := func(what string, ref *event.PackageRef) {
		t.Helper()
		b, _ := json.Marshal(ref)
		if got := strings.ReplaceAll(string(b), `\u003e`, ">"); got != want {
			t.Errorf("%s: from %s\nwant %s", what, got, want)
		}
	}
	is("the reply", made.From)
	is("the event", lastAgentChange(t, e).Package)
	withAgents(t, e)
	row, err := e.api.cfg.Agents.Get(made.ID)
	if err != nil {
		t.Fatal(err)
	}
	is("the row", row.From)
	// Not ready: by the file's needs, in the file's words, not the package claude's.
	if made.Ready || !strings.Contains(made.Why, "Use Linux.") {
		t.Errorf("ready %v, why %q", made.Ready, made.Why)
	}
	// One with no needs is held to none, though the package claude has some.
	free := saveAgent(t, e, "POST", "/api/v0/agents", withFile(porter("", ""), `,"name":"Free"`))
	if !free.Ready || free.Why != "" || free.NeedsNote != "" || free.From.Needs != nil || free.From.Source != packages.SourceFile {
		t.Errorf("a file with no needs: %+v from %+v", free, free.From)
	}
	// By name, the row says nothing of a source, as before.
	if named := saveAgent(t, e, "POST", "/api/v0/agents", `{"from":{"package":"claude"},"name":"Named"}`); named.From.Source != "" || named.Ready {
		t.Errorf("by name: %+v from %+v", named, named.From)
	}
}

// Nothing of a package's own size is lost to the create's: a file at the limit is
// taken, whatever JSON's quoting adds to it.
func TestAFileAtTheLimitIsTaken(t *testing.T) {
	t.Parallel()
	e := newJobsEnv(t)
	withAgents(t, e)
	file := porter("", "")
	file += strings.Repeat("#\n", (packages.MaxSize-len(file))/2)
	if code, raw := with(t, e, token, "POST", "/api/v0/agents", withFile(file, "")); code != http.StatusCreated {
		t.Fatalf("a file of %d bytes: %d %.300s", len(file), code, raw)
	}
}

// What the file needs decides which machine takes the agent's turns, and what no
// machine has refuses one, as for a listed package.
func TestAFilesNeedsPlaceItsTurns(t *testing.T) {
	t.Parallel()
	const linux, windows = `{"runner":[{"os":"linux","how":"h"}]}`, `{"runner":[{"os":"windows","how":"h"}]}`
	e := newJobsEnv(t)
	withAgents(t, e)
	machineWith(t, e.q, "mac", "con_00000000000000aa", "darwin", "claude 2.1.400")
	machineWith(t, e.q, "box", "con_00000000000000bb", "linux", "claude 2.1.400")
	for i, c := range []struct {
		needs string
		code  int
	}{{linux, http.StatusAccepted}, {windows, http.StatusConflict}} {
		ag := saveAgent(t, e, "POST", "/api/v0/agents", withFile(porter(c.needs, ""), fmt.Sprintf(`,"name":"P%d"`, i)))
		code, raw := with(t, e, token, "POST", "/api/v0/turns", `{"agent":"`+string(ag.ID)+`","prompt":"hi"}`)
		if code != c.code {
			t.Errorf("needs %s: %d %s, want %d", c.needs, code, raw, c.code)
		}
	}
}

// A file gives its agent nothing its maker's key does not hold, as a listed package
// does not: the same lines are refused by both, with the same words.
func TestAFilesLinesAreHeldToTheMaker(t *testing.T) {
	t.Parallel()
	e := newJobsEnv(t)
	withAgents(t, e)
	const lines = `{"policy":{"allow":[{"action":"read"},{"action":"send"}]}}`
	servePackage(t, e, "1", lines)
	maker := keyWith(t, e, token, "maker", `"policy":{"allow":[{"action":"createAgent"},{"action":"read"}]}`)
	before := len(e.api.cfg.Agents.List())
	var said []string
	for _, body := range []string{`{"from":{"package":"test_role"},"name":"P"}`, withFile(porter(lines, ""), `,"name":"P"`)} {
		code, raw := with(t, e, maker.Key, "POST", "/api/v0/agents", body)
		if code != http.StatusForbidden || !strings.Contains(raw, "allow[1]: "+maker.ID+" does not cover send") {
			t.Errorf("a line its maker lacks: %d %s, want 403 naming it", code, raw)
		}
		said = append(said, raw)
	}
	if len(slices.Compact(said)) != 1 {
		t.Errorf("the file is refused in other words than the package:\n%s", strings.Join(said, "\n"))
	}
	if list := e.api.cfg.Agents.List(); len(list) != before {
		t.Fatalf("an agent was made: %+v", list)
	}
	if code, raw := with(t, e, maker.Key, "POST", "/api/v0/agents", withFile(porter(`{"policy":{"allow":[{"action":"read"}]}}`, ""), "")); code != http.StatusCreated {
		t.Errorf("a line its maker holds: %d %s", code, raw)
	}
	// A key that may make no agent makes none from a file.
	none := keyWith(t, e, token, "none", `"policy":{"forbid":[{"action":"createAgent"}]}`)
	if code, raw := with(t, e, none.Key, "POST", "/api/v0/agents", withFile(porter("", ""), `,"name":"Q"`)); code != http.StatusForbidden {
		t.Errorf("a key that may make none: %d %s", code, raw)
	}
}

// What an agent made from a file needs is in no list of packages, and neither is what
// an agent needs of its own, so a refusal and a wait say it only to a key that may read
// the agent, whether it may list machines or not. A listed package's needs are told to
// anybody.
func TestAFilesNeedsAreToldToWhoMayReadTheAgent(t *testing.T) {
	t.Parallel()
	e := newJobsEnv(t)
	withAgents(t, e)
	const list = `[{"name":"claude","version":">=3","how":"h","platforms":{"darwin":{"short":"Ask Sam","url":"https://sam.example.invalid/"}}}]`
	const needs, own = `{"runner":` + list + `}`, `,"needs":` + list
	servePackage(t, e, "1", needs)
	has := func(version string) {
		t.Helper()
		onJobs(t, e, `UPDATE runners SET name = 'secret-mac', caps = json_set(caps, '$.os', 'darwin', '$.clis', json(?))`, `[{"name":"claude","installed":true,"version":"`+version+`"}]`)
	}
	noAgents := keyWith(t, e, token, "no agents", `"policy":{"forbid":[{"action":"listAgents"},{"action":"getAgent"}]}`).Key
	oneRead := keyWith(t, e, token, "one read", `"policy":{"forbid":[{"action":"listAgents"},{"action":"listRunners"}]}`).Key
	noMachines := keyWith(t, e, token, "no machines", `"policy":{"forbid":[{"action":"listRunners"}]}`).Key
	for _, c := range []struct {
		name, body string
		private    bool
	}{
		{"file", withFile(porter(needs, ""), `,"name":"Filed"`), true},
		{"listed", `{"from":{"package":"test_role"},"name":"Listed"}`, false},
		{"own beside a listed package's", `{"from":{"package":"test_role"},"name":"Both"` + strings.Replace(own, ">=3", ">=3.0", 1) + `}`, true},
	} {
		ag := saveAgent(t, e, "POST", "/api/v0/agents", c.body)
		sess := e.newSession(t, "/tmp", false)
		has("3.1")
		queued := startTurnOf(t, e, sess, ag.ID)
		has("2.1.353")
		for tok, told := range map[string]bool{token: true, noMachines: true, oneRead: true, noAgents: !c.private} {
			code, raw := with(t, e, tok, "POST", "/api/v0/turns", `{"session":"`+sess+`","prompt":"more"}`)
			reason, why := waitsOf(t, e, tok, queued)
			if code != http.StatusConflict || reason != "needs_unmet" || why == "" {
				t.Errorf("%s: %d %s, waits %q %q", c.name, code, raw, reason, why)
			}
			for _, say := range []string{raw, why} {
				if got := strings.Contains(say, "claude") && strings.Contains(say, "3"); got != told {
					t.Errorf("%s: told %v, want %v: %s", c.name, got, told, say)
				}
				if !told && (strings.Contains(say, "Sam") || strings.Contains(say, "sam.example") || !strings.Contains(say, "whoever may read the agent")) {
					t.Errorf("%s: %s", c.name, say)
				}
			}
		}
	}
}

// An automation's step reads a waiting turn with a key that may read the agent, and
// the run keeps the answer for others: it says that the turn waits for its needs,
// and nothing of what the file, or the agent itself, names.
func TestARunKeepsNothingOfAFilesNeeds(t *testing.T) {
	t.Parallel()
	for name, body := range map[string]string{
		"file": withFile(porter(`{"runner":[{"name":"samtool","how":"h"}]}`, ""), `,"name":"Filed"`),
		"own":  `{"from":{"package":"claude"},"name":"Own","needs":[{"name":"samtool","how":"h"}]}`,
	} {
		t.Run(name, func(t *testing.T) { t.Parallel(); runKeepsNoNeeds(t, body) })
	}
}

func runKeepsNoNeeds(t *testing.T, body string) {
	x := newAutoEnv(t)
	ag := saveAgent(t, x.env, "POST", "/api/v0/agents", body)
	_, waits, _ := postTurnBody(t, x.env, `{"agent":"`+string(ag.ID)+`","prompt":"hi"}`)
	if reason, why := waitsOf(t, x.env, token, waits.Turn); reason != "needs_unmet" || !strings.Contains(why, "samtool") {
		t.Fatalf("the person is told %q %q", reason, why)
	}
	x.add(t, "package: look\nkind: automation\nversion: 1\ntitle: L\ndescription: L.\non: {call: {}}\nsteps:\n  - {id: look, uses: call_api, with: {method: GET, path: /api/v0/turns/"+waits.Turn+"}}\n")
	run := x.run(t, token, "look", `{}`)
	x.want(t, run, "completed", "completed")
	code, raw := with(t, x.env, token, "GET", "/api/v0/automations/runs/"+run, "")
	if code != http.StatusOK || !strings.Contains(raw, "needs_unmet") || strings.Contains(raw, "samtool") {
		t.Errorf("the run keeps: %d %s", code, raw)
	}
}

// The words of a file are its own, never those of the package of its name.
func TestAFilesHowIsItsOwn(t *testing.T) {
	t.Parallel()
	set, err := packages.Builtin()
	if err != nil {
		t.Fatal(err)
	}
	p, bad := packages.File(porter(`{"runner":[{"name":"claude","how":"Ask Sam for it."}]}`, ""), packages.KindAgent)
	if bad != nil {
		t.Fatal(bad)
	}
	p.Source = packages.SourceFile
	if how := set.MadeFrom(p.Ref()).HowOnRunner("claude"); how != "Ask Sam for it." {
		t.Errorf("a file named claude: %q", how)
	}
	if how := set.MadeFrom(&event.PackageRef{Package: "claude", Version: 3}).HowOnRunner("claude"); !strings.Contains(how, "claude.ai/install.sh") {
		t.Errorf("the package claude: %q", how)
	}
}
