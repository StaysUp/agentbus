package jobs

import (
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/staysup/agentbus/agents"
	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/harness"
	"github.com/staysup/agentbus/homefiles"
	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/settings"
)

// A turn runs in the home it was asked in, whatever an edit of its agent's home
// made of it since, between its take and its start too, and on a start sent
// again: its login is decided once, from its spec, and pinned on the attempt. The
// files go with that home: a turn asked in the agent's own home gets them, the
// agent's as they are, kept on home person; one asked in the person's home gets
// none, so a runner too old to fetch files is not refused for them.
func TestAMovedAgentsTurnRunsInTheHomeItWasAskedIn(t *testing.T) {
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
	files := map[string]homefiles.File{"AGENTS.md": homefiles.FileOf([]byte("rules"))}
	ag, err := saved.Create(agents.Fields{Mode: settings.ModeDirect, Name: "Coder", Harness: "codex", Access: agents.Subscription, Files: files})
	if err != nil || ag.Login != harness.AgentLoginHome {
		t.Fatalf("%q %v", ag.Login, err)
	}
	s, err := New(Config{Queue: q, TurnKeys: TurnKeysOf(mainTok), EnrollToken: enrollTok, Settings: db, Agents: saved})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(s)
	t.Cleanup(func() { srv.Close(); q.Close(); db.Close() })
	r := enroll(t, srv, 3)
	take := func(spec queue.Spec) string {
		t.Helper()
		makeJob(t, q, spec)
		var taken TakenWork
		if code := send(t, srv, r.Token, "POST", "/api/v0/runner/take", TakeRequest{Protocol: ProtocolVersion, Lane: queue.LaneInteractive}, &taken); code != 200 || taken.Attempt == nil {
			t.Fatalf("take: %d", code)
		}
		return taken.Attempt.ID
	}
	start := func(attempt string, protocol int) AttemptStarted {
		t.Helper()
		var st AttemptStarted
		if code := send(t, srv, r.Token, "POST", "/api/v0/runner/attempts/"+attempt+"/start", AttemptCall{Number: 1, Protocol: protocol}, &st); code != 200 {
			t.Fatalf("start: %d", code)
		}
		return st
	}
	move := func(home string) {
		t.Helper()
		if ag, err = saved.Update(ag.ID, agents.Fields{Name: "Coder", Harness: "codex", Access: agents.Subscription, Home: home}); err != nil || ag.Home != home {
			t.Fatalf("move to %s: %+v %v", home, ag, err)
		}
	}
	own := queue.Spec{Harness: "codex", AgentID: ag.ID, Access: agents.Subscription, AgentHome: queue.HomeAgent, AgentLogin: harness.AgentLoginHome, AgentBox: "none", Folder: "/x", Prompt: "one"}
	person := own
	person.AgentHome, person.AgentLogin = "person", ""

	// Asked in its own home, moved to the person's between the take and the start.
	a := take(own)
	move(agents.HomePerson)
	st := start(a, ProtocolVersion)
	if !st.Attempt.OwnLogin || !st.Attempt.HomeLogin || st.Agent == nil || !reflect.DeepEqual(st.Agent.Files, files) {
		t.Fatalf("asked in its own home: own %v home %v agent %+v", st.Attempt.OwnLogin, st.Attempt.HomeLogin, st.Agent)
	}
	// Moved back, and the start sent again: the same home, the same files.
	move(agents.HomeAgent)
	move(agents.HomePerson)
	if again := start(a, ProtocolVersion); again.Attempt.HomeLogin != st.Attempt.HomeLogin || !reflect.DeepEqual(again.Agent.Files, st.Agent.Files) {
		t.Errorf("the start sent again: home %v files %v", again.Attempt.HomeLogin, again.Agent.Files)
	}

	// Asked in the person's home, moved to its own between the take and the
	// start: the person's login, no files, and a runner of 28 is not refused for them.
	b := take(person)
	move(agents.HomeAgent)
	st = start(b, FetchesFiles-1)
	if !st.Attempt.OwnLogin || st.Attempt.HomeLogin || st.Agent == nil || len(st.Agent.Files) != 0 || st.Signin == OlderFiles("r") {
		t.Errorf("asked in the person's home: own %v home %v signin %q agent %+v", st.Attempt.OwnLogin, st.Attempt.HomeLogin, st.Signin, st.Agent)
	}
}
