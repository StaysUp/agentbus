package jobs

import (
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/staysup/agentbus/agents"
	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/harness"
	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/settings"
)

// A turn of an agent made from 0.7.8 on, on the machine's login: control
// pins it on the tool's own login but not the home's, so a home with no
// login of its own still starts; its start carries the agent's memory
// files. A runner of protocol 26 reads neither field and gets the turn
// with the line that says to update AgentBus there. An agent saved before
// keeps the home's own login.
func TestBuiltHomeStart(t *testing.T) {
	q, err := openQueue(filepath.Join(t.TempDir(), "jobs.db"), nil, "own_0123456789abcdef")
	if err != nil {
		t.Fatal(err)
	}
	db, err := settings.OpenDB(filepath.Join(t.TempDir(), settings.DBFile), nil)
	if err != nil {
		t.Fatal(err)
	}
	saved, err := agents.Open(q, event.Owner{Kind: event.OwnerPerson, ID: "o_test"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	mem := map[string]string{"CLAUDE.md": "rules"}
	ag, err := saved.Create(agents.Fields{Mode: settings.ModeDirect, Name: "Builder", Harness: "claude", Access: agents.Subscription, Home: agents.HomeAgent, Memory: mem})
	if err != nil || ag.Login != harness.AgentLoginMachine {
		t.Fatalf("%q %v", ag.Login, err)
	}
	s, err := New(Config{Queue: q, TurnKeys: TurnKeysOf(mainTok), EnrollToken: enrollTok, Settings: db, Agents: saved})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(s)
	t.Cleanup(func() { srv.Close(); q.Close(); db.Close() })
	r := enroll(t, srv, 3)
	start := func(spec queue.Spec, protocol int) AttemptStarted {
		t.Helper()
		makeJob(t, q, spec)
		var taken TakenWork
		if code := send(t, srv, r.Token, "POST", "/api/v0/runner/take", TakeRequest{Protocol: ProtocolVersion, Lane: queue.LaneInteractive}, &taken); code != 200 || taken.Attempt == nil {
			t.Fatalf("take: %d", code)
		}
		var st AttemptStarted
		if code := send(t, srv, r.Token, "POST", "/api/v0/runner/attempts/"+taken.Attempt.ID+"/start", AttemptCall{Number: 1, Protocol: protocol}, &st); code != 200 {
			t.Fatalf("start: %d", code)
		}
		return st
	}
	spec := queue.Spec{Harness: "claude", AgentID: ag.ID, Access: agents.Subscription, AgentHome: queue.HomeAgent, AgentLogin: harness.AgentLoginMachine, AgentBox: "none", Folder: "/x", Prompt: "one"}
	st := start(spec, ProtocolVersion)
	if !st.Attempt.OwnLogin || st.Attempt.HomeLogin || st.Signin != "" {
		t.Errorf("own %v home %v signin %q, want the machine's login and no refusal", st.Attempt.OwnLogin, st.Attempt.HomeLogin, st.Signin)
	}
	if st.Agent == nil || !reflect.DeepEqual(st.Agent.Memory, mem) {
		t.Errorf("memory %+v", st.Agent)
	}
	if st := start(spec, 26); st.Signin != OlderBuilds("r") {
		t.Errorf("a runner of 26: signin %q, want %q", st.Signin, OlderBuilds("r"))
	}
	key := spec
	key.Access, key.AgentLogin = agents.API, harness.AgentLoginNone
	if st := start(key, 26); st.Signin != OlderBuilds("r") {
		t.Errorf("a key agent on a runner of 26: signin %q", st.Signin)
	}
	old := spec
	old.AgentLogin = ""
	if st := start(old, 26); st.Signin == OlderBuilds("r") || !st.Attempt.HomeLogin {
		t.Errorf("an agent saved before: home login %v, signin %q", st.Attempt.HomeLogin, st.Signin)
	}
}
