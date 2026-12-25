package queue

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/staysup/agentbus/ids"
)

// 0.6.15 step 0: a turn is held to its agent's mode. Its workspace may give
// it as much room as its agent's mode or less, never more: a Copy agent
// always works in a copy, and a Direct agent works where it is pointed. A turn on no saved agent (a harness
// named alone, a command line) is held to nothing here.
func TestModeRefusalHoldsATurnToItsAgent(t *testing.T) {
	where := map[string]Spec{
		ModeDirect: {Folder: "/x"},
		ModeCopy:   {Folder: "/x", Isolate: true},
	}
	allowed := map[[2]string]bool{ // {agent, workspace}
		{ModeDirect, ModeDirect}: true, {ModeDirect, ModeCopy}: true,
		{ModeCopy, ModeCopy}:  true,
		{"sandbox", ModeCopy}: true, // stored by a release before 0.7.4: Copy
		{"", ModeDirect}:      true, {"", ModeCopy}: true,
	}
	for _, agent := range []string{"", ModeDirect, ModeCopy, "sandbox"} {
		for ws, spec := range where {
			spec.AgentMode = agent
			why := ModeRefusal(KindTurn, spec)
			if ok := allowed[[2]string{agent, ws}]; ok != (why == "") {
				t.Errorf("agent %q in a %s workspace: refused %q, want allowed %v", agent, ws, why, ok)
			}
		}
	}
	// The refusal names the mode the agent has now, never the stored word.
	if why := ModeRefusal(KindTurn, Spec{Folder: "/x", AgentMode: "sandbox"}); !strings.Contains(why, "has mode copy") || strings.Contains(why, "sandbox") {
		t.Errorf("an agent stored as sandbox is refused with %q", why)
	}
	if why := ModeRefusal(KindTurn, Spec{Folder: "/x", Isolate: true, AgentMode: "admin"}); why == "" {
		t.Error("an agent mode AgentBus does not know was allowed")
	}
	if why := ModeRefusal(KindApply, Spec{Folder: "/x", AgentMode: ModeCopy}); why != "" {
		t.Errorf("a job that is no turn was held to an agent's mode: %q", why)
	}
}

// Create makes no turn its agent's mode does not allow, and says why; the
// API answers it with 409. The agent's mode is control's, never part of what
// a caller asked, so a retry's hash leaves it out.
func TestCreateRefusesATurnBeyondItsAgentsMode(t *testing.T) {
	q, _ := open(t)
	_, _, err := q.Create(DefaultTeam, KindTurn, "k1", Spec{Harness: "claude", Folder: "/x", Prompt: "hi", AgentMode: ModeCopy}, Links{})
	var refused *ModeRefused
	if !errors.As(err, &refused) || refused.Why != ModeRefusal(KindTurn, Spec{Folder: "/x", AgentMode: ModeCopy}) {
		t.Fatalf("a Copy agent's turn in a folder used as it is: %v, want refused", err)
	}
	var n int
	if err := q.db.QueryRow(`SELECT COUNT(*) FROM jobs`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("%d jobs made (%v), want none", n, err)
	}
	j, _, err := q.Create(DefaultTeam, KindTurn, "k2", Spec{Harness: "claude", Folder: "/x", Isolate: true, Prompt: "hi", AgentMode: ModeDirect}, Links{})
	if err != nil || j.Spec.AgentMode != ModeDirect || TurnMode(j.Kind, j.Spec) != ModeCopy {
		t.Fatalf("a Direct agent's turn in a copy: %v, mode %q, want made, in Copy", err, TurnMode(j.Kind, j.Spec))
	}
	if j.Spec.asked().AgentMode != "" {
		t.Error("the agent's mode is part of the request's hash")
	}
	// A retry of a key that made a turn gets that turn, even when its agent
	// was narrowed since to a mode the workspace gives more room than: the
	// key promises the first job, and no new turn is made.
	first, _, err := q.Create(DefaultTeam, KindTurn, "k3", Spec{Harness: "claude", Folder: "/x", Prompt: "hi", AgentMode: ModeDirect}, Links{})
	if err != nil {
		t.Fatal(err)
	}
	again, created, err := q.Create(DefaultTeam, KindTurn, "k3", Spec{Harness: "claude", Folder: "/x", Prompt: "hi", AgentMode: ModeCopy}, Links{})
	if err != nil || created || again.ID != first.ID {
		t.Fatalf("a retry after the agent was narrowed: %v, made %v, job %s, want the first job %s", err, created, again.ID, first.ID)
	}
}

// A delivered result runs in the receiving session's workspace on the agent
// that hears it, held to that agent's mode as every turn is: one whose
// workspace would give it more room is not delivered, and the on's fire
// records why.
func TestDeliveryIsHeldToTheAgentsMode(t *testing.T) {
	q, _ := open(t)
	r := runner(t, q, 5)
	parent := job(t, q, "") // a session in a folder used as it is
	worker, _, err := q.Create(DefaultTeam, KindTurn, "", Spec{Harness: "claude", AgentID: "a_copy", AgentMode: ModeCopy,
		Folder: "/x", Isolate: true, Prompt: "work"}, Links{})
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
	want := ModeRefusal(KindTurn, Spec{Folder: "/x", AgentID: "a_copy", AgentMode: ModeCopy})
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
	r := runner(t, q, 5)
	parent := job(t, q, "") // the receiving session: a folder used as it is
	worker, _, err := q.Create(DefaultTeam, KindTurn, "", Spec{Harness: "claude", AgentID: "a_copy", AgentMode: ModeCopy,
		Folder: "/x", Isolate: true, Prompt: "work"}, Links{})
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
	if len(saw) != 1 || saw[0].AgentID != "a_copy" || TurnMode(KindTurn, saw[0]) != ModeDirect {
		t.Fatalf("the agent reader saw %+v, want the asking agent in the receiving direct workspace", saw)
	}
}
