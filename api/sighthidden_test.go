package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/ids"
	"github.com/staysup/agentbus/packages/packagestest"
	"github.com/staysup/agentbus/policy"
	"github.com/staysup/agentbus/queue"
)

// The findings of the third review of sight, at ab4b8044, each as it was found, and those
// of the same shapes found after it.

// The object of a thing its reader does not see holds no word the reader did not send, so
// no line of the reader's tells its name.
func TestAHiddenThingHasNoNameToItsReader(t *testing.T) {
	t.Parallel()
	x := newSightEnv(t)
	a := x.alice
	c := x.callerWith(t, x.bob.key.Key)
	run, err := x.api.startOfRun(a.run)
	if err != nil || run == nil {
		t.Fatal(err)
	}
	m, found, err := x.api.liveAutomation(a.autoName)
	if err != nil || !found {
		t.Fatal(err)
	}
	for _, o := range []object{c.agent(a.agent), c.automation(&m.Automation), c.run(run)} {
		if text := o.words + " " + o.also; c.sees(o) || strings.Contains(text, a.agentName) || strings.Contains(text, a.autoName) {
			t.Errorf("Bob's caller holds %q", text)
		}
	}
	// The dry run that told it, letter by letter.
	plan := func(line, agent string) string {
		key := keyWith(t, x.env, x.bob.key.Key, "probe "+line[:1]+agent[2:], `"policy":{"forbid":[{"action":"startTurn","on":"Agent::`+line+`"}]}`).Key
		file, _ := json.Marshal("kind: automation\npackage: probe\nversion: 1\ntitle: P\ndescription: P\nneeds: {agents: [" + agent + "]}\non: {schedule: {every: 1h}}\nsteps:\n  - id: ask\n    uses: ask_agent\n    with: {agent: " + agent + ", prompt: hi}\n")
		code, raw := with(t, x.env, key, "POST", "/api/v0/automations", `{"dry_run":true,"file":`+string(file)+`}`)
		if code != http.StatusOK || !strings.Contains(raw, `"valid":true`) {
			t.Errorf("a key that forbids Agent::%s, of %s: %d %s", line, agent, code, raw)
		}
		return strings.ReplaceAll(raw, agent, "ID")
	}
	none := plan("P**", "a_0000000000000000")
	for _, line := range []string{"P**", "Q**"} {
		if got := plan(line, string(a.agent)); got != none {
			t.Errorf("forbid Agent::%s: %s\nof none: %s", line, got, none)
		}
	}
}

// A name that is taken is refused in the letters it was sent in, not in those of the
// agent that has it. A line's warning is the same of a hidden thing and of none.
func TestNoWordOfAHiddenThingIsQuoted(t *testing.T) {
	t.Parallel()
	x := newSightEnv(t)
	a, bob := x.alice, x.bob.key.Key
	taken := strings.ToUpper(a.agentName)
	if code, raw := with(t, x.env, bob, "POST", "/api/v0/agents", packagestest.Agent(`{"name":"`+taken+`","harness":"claude","access":"subscription","mode":"direct"}`)); code != http.StatusBadRequest || strings.Contains(raw, a.agentName) || !strings.Contains(raw, taken) {
		t.Errorf("a taken name: %d %s", code, raw)
	}
	// The maker's lines, asked of the agent's id, and of a key that may not be read by its id.
	hidden := keyWith(t, x.env, bob, "secret key", "")
	forbid := `{"action":"getAgent","on":"Agent::` + a.agentName + `"},{"action":"getAutomation","on":"Automation::` + a.autoName + `"},{"action":"getKey","on":"Key::` + hidden.ID + `"}`
	maker := keyWith(t, x.env, bob, "maker", `"policy":{"forbid":[`+forbid+`]}`).Key
	warnings := func(on string) string {
		k := keyWith(t, x.env, maker, "k "+strings.ReplaceAll(on, "::", " "), `"policy":{"forbid":[`+forbid+`,{"action":"read","on":"`+on+`"}]}`)
		return strings.ReplaceAll(strings.Join(k.Warnings, "\n"), strings.SplitN(on, "::", 2)[1], "IT")
	}
	for hers, none := range map[string]string{"Agent::" + string(a.agent): "Agent::a_0000000000000000", "Session::" + a.session: "Session::0000000000000000", "Key::secret key": "Key::nobodys"} {
		if got, want := warnings(hers), warnings(none); got != want {
			t.Errorf("a line on %s warns %q, on %s %q", hers, got, none, want)
		}
	}
}

// A text that is an agent's id is that agent, and no name another was given to be read as
// it: of a timer, and of an event.
func TestAnIDIsNeverReadAsAName(t *testing.T) {
	t.Parallel()
	x := newSightEnv(t)
	root, bob := x.keyID(t), x.bob.key.Key
	secret := string(x.agentBy(t, token, "SecretAgent"))
	s := x.turnBy(t, token, `{"agent":"`+secret+`","prompt":"hi"}`).Session
	x.made(t, token, `{"every":"1h","key":"`+root+`","turn":{"session":"`+s+`","agent":"`+secret+`","prompt":"ping"}}`)
	x.lines(t, root, allowing(policy.Rule{Action: "read", On: "Session::" + s}))
	decoy := x.agentFrom078(t, bob, secret)
	if _, raw := with(t, x.env, bob, "GET", "/api/v0/ons", ""); !strings.Contains(raw, `"ping"`) || strings.Contains(raw, secret) {
		t.Errorf("Bob, with an agent of that name: %s", raw)
	}
	c := x.callerWith(t, bob)
	for _, whole := range []bool{false, true} {
		if c.readsAgentName(secret, whole) {
			t.Errorf("whole %v: Bob is told the id of a hidden agent", whole)
		}
		if !c.readsAgentName(string(decoy), whole) || !c.readsAgentName("mason", whole) {
			t.Errorf("whole %v: Bob is not told of his own", whole)
		}
	}
}

// No answer goes out with the thing itself where its view should be, nor with a view of
// a thing its reader does not see, nor with one that does not say what it is of.
func TestTheWriterSendsNoThingItsReaderDoesNotSee(t *testing.T) {
	t.Parallel()
	x := newSightEnv(t)
	a := x.alice
	x.made(t, a.key.Key, `{"every":"1h","key":"`+a.key.ID+`","turn":{"agent":"Painter","prompt":"quokka"}}`)
	ws, _, err := x.store.Workspace(ids.WorkspaceID(a.workspace))
	if err != nil {
		t.Fatal(err)
	}
	ag, err := x.api.cfg.Agents.Get(a.agent)
	if err != nil {
		t.Fatal(err)
	}
	m, _, err := x.api.liveAutomation(a.autoName)
	if err != nil {
		t.Fatal(err)
	}
	st, err := x.api.runState(a.run)
	if err != nil {
		t.Fatal(err)
	}
	ons, err := x.q.ListOns(queue.DefaultTeam)
	if err != nil {
		t.Fatal(err)
	}
	for _, raw := range []any{ws, ag, m, queue.On{}, queue.Runner{}} {
		for _, v := range []any{raw, map[string]any{"it": []any{raw}}} {
			if unasked(reflect.ValueOf(v)) == "" {
				t.Errorf("a %T would be sent as it is", raw)
			}
		}
	}
	bob, alice := x.callerWith(t, x.bob.key.Key), x.callerWith(t, a.key.Key)
	views := map[string]func(c *caller) any{
		"agent":     func(c *caller) any { v := x.api.saved(c, ag, x.api.onRunners(c), map[string]error{}); return &v },
		"workspace": func(*caller) any { return &Workspace{Workspace: ws, Viewed: viewOf(ids.WorkspaceID(ws.ID))} },
		"automation": func(c *caller) any {
			v, err := x.api.automationView(c, m)
			if err != nil {
				t.Fatal(err)
			}
			return &v
		},
		"run": func(*caller) any {
			v, err := x.api.runView(st)
			if err != nil {
				t.Fatal(err)
			}
			return &v
		},
		"facts": func(*caller) any { return &RunList{Runs: []RunFacts{runFacts(st.start, st.end)}} },
	}
	for i, on := range ons {
		if on.Timer != nil || on.ID == a.onRow {
			views["on "+on.Event+string(rune('0'+i))] = func(*caller) any { v := onView(on); return &v }
		}
	}
	if len(views) != 7 {
		t.Fatalf("%d views, and two are ons", len(views))
	}
	for name, view := range views {
		for c, want := range map[*caller]int{bob: http.StatusInternalServerError, alice: http.StatusOK} {
			w := httptest.NewRecorder()
			x.api.writeShown(w, c, http.StatusOK, view(c), "getTurn")
			if w.Code != want {
				t.Errorf("%s of Alice's, to %s: %d %s", name, c.KeyName, w.Code, w.Body)
			}
		}
	}
	if x.api.seenBy(x.callerWith(t, token)).shows(&OnView{}, "listOns") {
		t.Error("a view that is of nothing is shown")
	}
}

// Every view says of what it is as it is made, whoever reads it: the root's is held to it.
func TestEveryViewSaysWhatItIsOf(t *testing.T) {
	t.Parallel()
	of := &event.Automation{ID: "am_1", Run: "ar_1"}
	for _, v := range []viewed{onView(queue.On{}).Viewed, runFacts(event.Event{Automation: of}, nil).Viewed, runnerInfo(queue.Runner{}, time.Now()).Viewed} {
		if v.of == nil || v.asked {
			t.Errorf("%+v", v)
		}
	}
}

// A run and a workspace that are hidden are decided as ones that are not there, and an on
// that watches a hidden session is not there, though it delivers to one that is shared.
func TestAnOnOfAHiddenSessionIsNotThere(t *testing.T) {
	t.Parallel()
	x := newSightEnv(t)
	shared, private := x.turnBy(t, token, `{"agent":"Writer","prompt":"hi"}`).Session, x.turnBy(t, token, `{"agent":"Writer","prompt":"hi"}`).Session
	x.lines(t, x.keyID(t), allowing(policy.Rule{Action: "read", On: "Session::" + shared}))
	code, on, raw := x.register(t, token, `{"event":"turn.completed","filter":{"session":"`+private+`"},"session":"`+shared+`"}`)
	if code != http.StatusCreated {
		t.Fatalf("%d %s", code, raw)
	}
	bob := x.bob.key.Key
	if _, raw := with(t, x.env, bob, "GET", "/api/v0/ons", ""); strings.Contains(raw, on.ID) {
		t.Errorf("Bob lists it: %s", raw)
	}
	code, raw = with(t, x.env, bob, "DELETE", "/api/v0/ons/"+on.ID, "")
	noCode, none := with(t, x.env, bob, "DELETE", "/api/v0/ons/on_0000000000000000", "")
	if code != noCode || raw != none || code != http.StatusNotFound {
		t.Errorf("Bob removes it: %d %s\nof none: %d %s", code, raw, noCode, none)
	}
}

// callerWith is the caller a request with bearer has.
func (x *sightEnv) callerWith(t *testing.T, bearer string) *caller {
	t.Helper()
	r := httptest.NewRequest("GET", "/api/v0/ons", nil)
	r.Header.Set("Authorization", "Bearer "+bearer)
	g, ok := x.api.authorized(r)
	if !ok {
		t.Fatal("no key")
	}
	return x.api.callerFor(g)
}

// brokenReach cannot say how far a turn reaches.
type brokenReach struct{ noLimits }

func (brokenReach) machines(*API) (machineReach, error) { return machineReach{}, errors.New("no read") }

// Folders whose reach cannot be read are an answer that failed, not fewer folders.
func TestFoldersThatCannotBeAskedAreAnError(t *testing.T) {
	t.Parallel()
	x := newSightEnv(t)
	c := x.callerWith(t, x.bob.key.Key)
	c.limits = brokenReach{}
	rn := queue.Runner{Caps: &queue.Capabilities{Machine: "con_00000000000000aa", Folders: []queue.FolderInfo{{Ref: "fld_0000000000000001", Name: "f"}}}}
	list, _, err := x.api.runnerViews(c, rn)
	if err == nil || c.failed() == nil {
		t.Errorf("answered %+v, %v", list, err)
	}
	if slices.ContainsFunc(list, func(v RunnerInfo) bool { return v.ID != "" }) {
		t.Errorf("a row came with the error: %+v", list)
	}
}

// The findings of the fourth review, at a40d1369.

// No agent is given a name that reads as an id, and the refusal is the same whether there
// is such an agent, was one, or never was.
func TestNoNewNameReadsAsAnID(t *testing.T) {
	t.Parallel()
	x := newSightEnv(t)
	gone := x.agentBy(t, x.alice.key.Key, "Gone")
	if code, raw := with(t, x.env, x.alice.key.Key, "DELETE", "/api/v0/agents/"+string(gone), ""); code != http.StatusNoContent {
		t.Fatalf("%d %s", code, raw)
	}
	bob := x.bob.key.Key
	fields := `"harness":"claude","access":"subscription","mode":"direct"}`
	answers := map[string]bool{}
	for _, name := range []string{string(x.alice.agent), string(gone), "a_0000000000000000", strings.ToUpper(string(x.alice.agent)), " a_0000000000000000 "} {
		for _, c := range [][3]string{{"POST", "/api/v0/agents", packagestest.Agent(`{"name":"` + name + `",` + fields)}, {"PUT", "/api/v0/agents/" + string(x.bob.agent), `{"name":"` + name + `",` + fields}} {
			code, raw := with(t, x.env, bob, c[0], c[1], c[2])
			if answers[raw] = true; code != http.StatusBadRequest || !strings.Contains(raw, "shape of an agent's id") {
				t.Errorf("%s of %q: %d %s", c[0], name, code, raw)
			}
		}
	}
	if len(answers) != 1 {
		t.Errorf("the refusals differ: %v", answers)
	}
	// A line may hold an id, as before.
	keyWith(t, x.env, bob, "by id", `"policy":{"forbid":[{"action":"read","on":"Agent::a_0000000000000000"}]}`)
	// One of 0.7.8 is reached by its id, keeps its name through a change, and may lose it.
	old := string(x.agentFrom078(t, bob, string(x.alice.agent)))
	x.turnBy(t, bob, `{"agent":"`+old+`","prompt":"hi"}`)
	for _, name := range []string{string(x.alice.agent), "Plain"} {
		if code, raw := with(t, x.env, bob, "PUT", "/api/v0/agents/"+old, `{"name":"`+name+`",`+fields); code != http.StatusOK {
			t.Errorf("a change of it, named %s: %d %s", name, code, raw)
		}
	}
}

// A dry run says an agent is not there to any key that may read agents, of a missing one
// of a hidden one and of one shared but not to be read alike, and says nothing to a key
// whose lines keep it from reading what has that name.
func TestAPlanSaysAnAgentIsNotThere(t *testing.T) {
	t.Parallel()
	x := newSightEnv(t)
	hidden := string(x.agentBy(t, token, "Hidden"))
	x.lines(t, x.keyID(t), allowing(policy.Rule{Action: "startTurn", On: "Agent::Writer"}))
	blind := keyWith(t, x.env, x.bob.key.Key, "blind", `"policy":{"forbid":[{"action":"read","on":"Agent::**"}]}`).Key
	for _, c := range []struct{ who, agent, want string }{
		{token, "Nobody", "false"}, {token, "Hidden", "true"},
		{x.bob.key.Key, "Nobody", "false"}, {x.bob.key.Key, "a_0000000000000000", "false"},
		{x.bob.key.Key, "Hidden", "false"}, {x.bob.key.Key, hidden, "false"},
		{x.bob.key.Key, "Mason", "true"}, {x.bob.key.Key, "Writer", "false"},
		{blind, "Nobody", "unsaid"}, {blind, "Hidden", "unsaid"}, {blind, hidden, "unsaid"}, {blind, "Mason", "unsaid"},
	} {
		file, _ := json.Marshal("kind: automation\npackage: probe\nversion: 1\ntitle: P\ndescription: P\nneeds: {agents: [" + c.agent + "]}\non: {call: {}}\nsteps:\n  - id: ask\n    uses: ask_agent\n    with: {agent: " + c.agent + ", prompt: hi}\n")
		_, raw := with(t, x.env, c.who, "POST", "/api/v0/automations", `{"dry_run":true,"file":`+string(file)+`}`)
		var plan AutomationPlan
		if json.Unmarshal([]byte(raw), &plan) != nil || len(plan.Agents) != 1 {
			t.Fatalf("%s: %s", c.agent, raw)
		}
		got := "unsaid"
		if met := plan.Agents[0].Met; met != nil {
			got = strconv.FormatBool(*met)
		}
		if got != c.want {
			t.Errorf("met of %s: %s, want %s: %s", c.agent, got, c.want, raw)
		}
	}
}

// A run that is not there is that to a root whose lines name one automation, and to a key.
func TestAMissingRunIsNotThereToARootWithLines(t *testing.T) {
	t.Parallel()
	x := newSightEnv(t)
	x.lines(t, x.keyID(t), policy.Spec{Allow: []policy.Rule{{Action: "read", On: "Automation::bob_scan"}, {Action: "write", On: "Automation::bob_scan"}}})
	for _, who := range []string{token, x.bob.key.Key} {
		for _, c := range [][2]string{{"GET", ""}, {"POST", "/stop"}} {
			if code, raw := with(t, x.env, who, c[0], "/api/v0/automations/runs/ar_0000000000000000"+c[1], ""); code != http.StatusNotFound {
				t.Errorf("%s%s: %d %s", c[0], c[1], code, raw)
			}
		}
	}
}
