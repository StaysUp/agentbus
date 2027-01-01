package queue

import (
	"errors"
	"testing"
)

// A turn job a release before 0.7.4 queued for a Sandbox workspace, its mode and its
// wall on the job, is no turn in the person's folder: whatever runner takes it, control
// ends it as it starts.
func TestAStoredSandboxJobNeverStarts(t *testing.T) {
	q, _ := open(t)
	r := capsRunner(t, q, nil, walls(WallCopy))
	j := makeJob(t, q, Spec{Harness: "claude", AgentID: "claude", Folder: "/x"})
	leftOfACopy(t, q, j, false)
	if _, err := q.db.Exec(`UPDATE jobs SET spec = json_set(spec, '$.mode', 'sandbox', '$.wall', 'sandbox', '$.agent_mode', 'sandbox') WHERE id = ?`, j.ID); err != nil {
		t.Fatal(err)
	}
	got, a := take(t, q, r)
	if got.ID != j.ID || InFolder(got.Kind, got.Spec) {
		t.Fatalf("taken: %s, in the folder %v", got.ID, InFolder(got.Kind, got.Spec))
	}
	if _, _, err := q.Start(r.ID, a.ID, a.Number, lease); !errors.Is(err, ErrStale) {
		t.Fatalf("its start: %v", err)
	}
	if end := get(t, q, j.ID); end.State != Failed || end.Reason != ReasonSetup {
		t.Errorf("it ended %s %s, want it failed at its setup", end.State, end.Reason)
	}
	// Its agent, stored as sandbox, works in no folder either.
	if ModeRefusal(KindTurn, Spec{Folder: "/x", AgentMode: "sandbox"}) == nil {
		t.Error("an agent stored as sandbox may work in the folder as it is")
	}
}
