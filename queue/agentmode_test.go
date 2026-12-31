package queue

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/staysup/agentbus/ids"
	"github.com/staysup/agentbus/policy"
)

// A turn is held to its agent's mode: a Direct agent works where it is pointed, and
// one an earlier release saved in Copy mode, or as sandbox, works in a scratch alone.
// One of a mode nobody knows works nowhere. A turn on no saved agent (a harness
// named alone, a command line) is held to nothing here.
func TestModeRefusalHoldsATurnToItsAgent(t *testing.T) {
	folder, scratch := Spec{Folder: "/x"}, Spec{Scratch: "s_1", Workspace: "s_1"}
	for agent, in := range map[string][2]bool{"": {true, true}, policy.Direct: {true, true}, policy.Copy: {false, true}, "sandbox": {false, true}, "admin": {false, false}} {
		for _, c := range []struct {
			spec Spec
			may  bool
		}{{folder, in[0]}, {scratch, in[1]}} {
			c.spec.AgentMode = agent
			if no := ModeRefusal(KindTurn, c.spec); c.may != (no == nil) {
				t.Errorf("agent %q, folder %q: refused %+v, want allowed %v", agent, c.spec.Folder, no, c.may)
			}
		}
	}
	// The refusal names the agent, by its name when that is known.
	for name, want := range map[string]string{"Writer": "Writer", "": "a_1"} {
		if no := ModeRefusal(KindTurn, Spec{Folder: "/x", AgentID: "a_1", AgentName: name, AgentMode: policy.Copy}); no == nil || no.Why != AgentNotForFolders(want) {
			t.Errorf("an agent named %q: %+v, want %q", name, no, AgentNotForFolders(want))
		}
	}
	if no := ModeRefusal(KindFolder, Spec{Folder: "/x", AgentMode: policy.Copy}); no != nil {
		t.Errorf("a job that is no turn was held to an agent's mode: %q", no.Why)
	}
}

// Create makes no turn its agent's mode does not allow, and says why; the
// API answers it with 409. The agent's mode is control's, never part of what
// a caller asked, so a retry's hash leaves it out.
func TestCreateRefusesATurnBeyondItsAgentsMode(t *testing.T) {
	q, _ := open(t)
	_, _, err := q.Create(DefaultTeam, KindTurn, "k1", Spec{Harness: "claude", AgentID: "claude", AgentBox: "asker", Folder: "/x", Prompt: "hi", AgentMode: policy.Copy}, Links{})
	var refused *ModeRefused
	if !errors.As(err, &refused) || refused.Why != AgentNotForFolders("claude") {
		t.Fatalf("a Copy agent's turn in a folder used as it is: %v, want refused", err)
	}
	var n int
	if err := q.db.QueryRow(`SELECT COUNT(*) FROM jobs`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("%d jobs made (%v), want none", n, err)
	}
	j, _, err := q.Create(DefaultTeam, KindTurn, "k2", Spec{Harness: "claude", AgentID: "claude", AgentBox: "asker", Folder: "/x", Prompt: "hi", AgentMode: policy.Direct}, Links{})
	if err != nil || j.Spec.AgentMode != policy.Direct || !InFolder(j.Kind, j.Spec) {
		t.Fatalf("a Direct agent's turn in a folder: %v, mode %q, want made, in Direct", err, j.Spec.AgentMode)
	}
	if j.Spec.asked().AgentMode != "" {
		t.Error("the agent's mode is part of the request's hash")
	}
	// A retry of a key that made a turn gets that turn, whatever its agent's
	// mode reads now: the key promises the first job.
	first, _, err := q.Create(DefaultTeam, KindTurn, "k3", Spec{Harness: "claude", AgentID: "claude", AgentBox: "asker", Folder: "/x", Prompt: "hi", AgentMode: policy.Direct}, Links{})
	if err != nil {
		t.Fatal(err)
	}
	again, created, err := q.Create(DefaultTeam, KindTurn, "k3", Spec{Harness: "claude", AgentID: "claude", AgentBox: "asker", Folder: "/x", Prompt: "hi", AgentMode: policy.Copy}, Links{})
	if err != nil || created || again.ID != first.ID {
		t.Fatalf("a retry with another mode: %v, made %v, job %s, want the first job %s", err, created, again.ID, first.ID)
	}
}

// A delivered result runs in the receiving session's workspace on the agent
// that hears it, held to that agent's mode as every turn is: one whose
// workspace would give it more room is not delivered, and the on's fire
// records why.
func TestDeliveryIsHeldToTheAgentsMode(t *testing.T) {
	q, _ := open(t)
	r := capsRunner(t, q, nil, &Capabilities{Wall: testWall(), Machine: conA, Scratch: true})
	parent := job(t, q, "") // a session in a folder used as it is
	worker, _, err := q.Create(DefaultTeam, KindTurn, "", inScratch("a_copy", policy.Copy), Links{})
	if err != nil {
		t.Fatal(err)
	}
	on, err := q.RegisterOn(DefaultTeam, OnTurnCompleted, worker.Turn, parent.Session, "", Maker{})
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		j, a := take(t, q, r)
		if _, _, err := q.Start(r.ID, a.ID, a.Number, lease); err != nil {
			t.Fatal(err)
		}
		if _, err := q.End(r.ID, a.ID, a.Number, Finish{Status: Finished,
			Result: json.RawMessage(`{"session":"` + j.Session + `","state":"finished"}`)}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := q.FireOns(DefaultTeam, jobEnded(q), nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	if ds := deliveriesOf(t, q, parent.Session); len(ds) != 0 {
		t.Fatalf("a Copy agent's result was delivered into a folder used as it is: %d turns", len(ds))
	}
	var why string
	want := AgentNotForFolders("a_copy")
	if err := q.db.QueryRow(`SELECT error FROM on_fires WHERE on_id = ?`, on.ID).Scan(&why); err != nil || why != want {
		t.Fatalf("the on's fire: %q %v, want %q", why, err, want)
	}
}

// The agent reader of a delivery is given where the result runs: the
// receiving session's workspace, not the asking turn's, so it can refuse an
// agent that workspace gives more room than its mode before it binds the
// session (review P2, 2026-12-08).
func TestDeliveryAgentReaderSeesTheReceivingWorkspace(t *testing.T) {
	q, _ := open(t)
	r := capsRunner(t, q, nil, &Capabilities{Wall: testWall(), Machine: conA, Scratch: true})
	parent := job(t, q, "") // the receiving session: a folder used as it is
	worker, _, err := q.Create(DefaultTeam, KindTurn, "", inScratch("a_copy", policy.Copy), Links{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := q.RegisterOn(DefaultTeam, OnTurnCompleted, worker.Turn, parent.Session, "", Maker{}); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		j, a := take(t, q, r)
		if _, _, err := q.Start(r.ID, a.ID, a.Number, lease); err != nil {
			t.Fatal(err)
		}
		if _, err := q.End(r.ID, a.ID, a.Number, Finish{Status: Finished,
			Result: json.RawMessage(`{"session":"` + j.Session + `","state":"finished"}`)}); err != nil {
			t.Fatal(err)
		}
	}
	var saw []Spec
	agent := func(_ ids.SessionID, asking Spec) (Spec, string, error) {
		saw = append(saw, asking)
		return Spec{}, "stop here", nil
	}
	if _, err := q.FireOns(DefaultTeam, jobEnded(q), nil, nil, agent); err != nil {
		t.Fatal(err)
	}
	if len(saw) != 1 || saw[0].AgentID != "a_copy" || !InFolder(KindTurn, saw[0]) {
		t.Fatalf("the agent reader saw %+v, want the asking agent in the receiving direct workspace", saw)
	}
}

// inScratch is a turn of agent, saved in mode, in a scratch: where one saved in
// Copy mode still works.
func inScratch(agent ids.AgentID, mode string) Spec {
	return Spec{Harness: "claude", AgentID: agent, AgentMode: mode, Session: "s_scratch", Workspace: "s_scratch", Scratch: "s_scratch", Prompt: "work"}
}
