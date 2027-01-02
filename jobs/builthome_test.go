package jobs

import (
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/staysup/agentbus/agents"
	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/harness"
	"github.com/staysup/agentbus/homefiles"
	"github.com/staysup/agentbus/policy"
	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/settings"
)

// A turn of an agent made from 0.7.8 on, on the machine's login: control
// pins it on the tool's own login but not the home's, so a home with no
// login of its own still starts; its start names the agent's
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
	files := map[string]homefiles.File{"CLAUDE.md": homefiles.FileOf([]byte("rules"))}
	ag, err := saved.Create(agents.Fields{Mode: settings.ModeDirect, Name: "Builder", Harness: "claude", Access: agents.Subscription, Home: agents.HomeAgent, Files: files})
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
	if st.Agent == nil || !reflect.DeepEqual(st.Agent.Files, files) {
		t.Errorf("files %+v", st.Agent)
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

// A turn's start brings the rules of every key above its agent's own, the root's
// first, and not the agent's key's: read at each start, so a change reaches the
// next turn. A runner of protocol 28 would tell the turn none, so it ends saying
// to update AgentBus there. Rules and role over 64 KiB end it too, saying so.
func TestRulesReachTheStart(t *testing.T) {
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
	ag, err := saved.Create(agents.Fields{Mode: settings.ModeDirect, Name: "Builder", Harness: "claude", Access: agents.Subscription, Home: agents.HomeAgent, Description: new("Builds.")})
	if err != nil {
		t.Fatal(err)
	}
	s, err := New(Config{Queue: q, TurnKeys: TurnKeysOf(mainTok), EnrollToken: enrollTok, Settings: db, Agents: saved})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(s)
	t.Cleanup(func() { srv.Close(); q.Close(); db.Close() })
	r := enroll(t, srv, 8)
	start := func(protocol int) AttemptStarted {
		t.Helper()
		makeJob(t, q, queue.Spec{Harness: "claude", AgentID: ag.ID, Access: agents.Subscription, AgentHome: queue.HomeAgent, AgentLogin: harness.AgentLoginMachine, AgentBox: "none", Folder: "/x", Prompt: "one"})
		var taken TakenWork
		if code := send(t, srv, r.Token, "POST", "/api/v0/runner/take", TakeRequest{Protocol: ProtocolVersion, Lane: queue.LaneInteractive}, &taken); code != 200 || taken.Attempt == nil {
			t.Fatalf("take: %d", code)
		}
		var st AttemptStarted
		if code := send(t, srv, r.Token, "POST", "/api/v0/runner/attempts/"+taken.Attempt.ID+"/start", AttemptCall{Number: 1, Protocol: protocol}, &st); code != 200 || st.Agent == nil {
			t.Fatalf("start: %d %+v", code, st)
		}
		return st
	}
	root := ""
	keys, err := q.Keys(queue.DefaultTeam)
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range keys {
		if k.MadeBy == "" {
			root = k.ID
		}
	}
	set := func(id, text string) {
		t.Helper()
		k, err := q.Key(queue.DefaultTeam, id)
		if err == nil {
			_, err = q.UpdateKey(queue.DefaultTeam, id, queue.PersonBy(queue.Cause{}, root, "", ""), k.Version, queue.KeyChange{Rules: &text}, nil, time.Unix(1_800_000_000, 0))
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	if st := start(28); st.Signin != "" || st.Agent.Rules != nil {
		t.Errorf("no rules, a runner of 28: signin %q, rules %v", st.Signin, st.Agent.Rules)
	}
	set(ag.KeyID, "the agent's key's own")
	for _, text := range []string{"v1", "v2"} {
		set(root, text)
		if st := start(ProtocolVersion); st.Signin != "" || !reflect.DeepEqual(st.Agent.Rules, []queue.KeyRules{{Key: root, Rules: text}}) {
			t.Errorf("under rules: signin %q, rules %v, want %q of %s", st.Signin, st.Agent.Rules, text, root)
		}
	}
	if st := start(28); st.Signin != OlderRules("r") || st.Agent.Rules != nil {
		t.Errorf("a runner of 28: signin %q, want %q", st.Signin, OlderRules("r"))
	}

	// Four more keys at the most one holds: the agent's rules are over 64 KiB.
	above := root
	for range 4 {
		k, err := q.CreateKey(queue.DefaultTeam, "level", policy.Spec{}, queue.PersonBy(queue.Cause{}, above, "", ""), "hash-"+above, time.Unix(1_800_000_000, 0))
		if err != nil {
			t.Fatal(err)
		}
		set(k.ID, strings.Repeat("x", queue.MaxRules))
		above = k.ID
	}
	deep, err := q.RulesAbove(queue.DefaultTeam, above)
	if err != nil || len(deep) != 4 {
		t.Fatalf("above the lowest: %d %v", len(deep), err)
	}
	if why := rulesWhy(&TurnAgent{Name: "B", Rules: deep}, "r", ProtocolVersion); why != "" {
		t.Errorf("under 64 KiB: %s", why)
	}
	set(above, "")
	full := append(deep, queue.KeyRules{Key: above, Rules: strings.Repeat("x", queue.MaxRules)})
	if why := rulesWhy(&TurnAgent{Name: "B", Rules: full}, "r", ProtocolVersion); !strings.Contains(why, "at most 65536 (64 KiB)") {
		t.Errorf("over 64 KiB: %q", why)
	}
}
