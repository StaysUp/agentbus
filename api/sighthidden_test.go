package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/staysup/agentbus/packages/packagestest"
	"github.com/staysup/agentbus/policy"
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
	decoy := x.agentBy(t, bob, secret)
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
