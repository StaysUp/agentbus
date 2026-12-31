package queue

import (
	"encoding/json"
	"errors"
	"slices"
	"testing"
)

// labelRunner is a runner of machine conA with the -labels flag.
func labelRunner(t *testing.T, q *Queue, flag ...string) Runner {
	t.Helper()
	return capsRunner(t, q, flag, &Capabilities{Machine: conA})
}

var labelActor = json.RawMessage(`{"kind":"person","key_id":"key_1","key_name":"installer"}`)

// A label set through the API stays across beats, which replace only what
// the runner's flag gave; a removal takes it away.
func TestABeatKeepsLabelsSetThroughTheAPI(t *testing.T) {
	q, _ := open(t)
	r := labelRunner(t, q, "agentbus")
	if _, err := q.SetLabelBy(DefaultTeam, conA, "claude@2.1.358", nil, labelActor); err != nil {
		t.Fatal(err)
	}
	got, err := q.RunnerBeat(r.ID, Beat{Labels: []string{"gpu"}})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got.Runner.Labels, []string{"gpu"}) || !slices.Equal(got.Runner.SetLabels, []string{"claude@2.1.358"}) {
		t.Fatalf("after a beat: flag %v, set %v", got.Runner.Labels, got.Runner.SetLabels)
	}
	m, err := q.RemoveLabelBy(DefaultTeam, conA, "claude@2.1.358", nil, labelActor)
	if err != nil || len(m.SetLabels) != 0 || !slices.Equal(m.Labels, []string{"gpu"}) {
		t.Fatalf("after removal: %+v %v", m, err)
	}
	if _, err := q.RemoveLabelBy(DefaultTeam, conA, "claude@2.1.358", nil, labelActor); !errors.Is(err, ErrLabelNotSet) {
		t.Fatalf("removed twice: %v", err)
	}
	if _, err := q.RemoveLabelBy(DefaultTeam, conA, "gpu", nil, labelActor); !errors.Is(err, ErrLabelNotSet) {
		t.Fatalf("removed the flag's: %v", err)
	}
}

// Labels set through the API hang on the machine: a new sign-in of it keeps
// them.
func TestLabelsSetThroughTheAPIStayWithTheMachine(t *testing.T) {
	q, c := open(t)
	labelRunner(t, q)
	if _, err := q.SetLabelBy(DefaultTeam, conA, "gpu", nil, labelActor); err != nil {
		t.Fatal(err)
	}
	c.add(2 * RunnerFresh)
	labelRunner(t, q) // the same machine, enrolled again once its runner is gone
	m, err := q.Machine(DefaultTeam, conA)
	if err != nil || !slices.Equal(m.SetLabels, []string{"gpu"}) {
		t.Fatalf("after a new sign-in: %+v %v", m.SetLabels, err)
	}
}

// A job's labels match a label set through the API as they match the
// flag's.
func TestTakeMatchesLabelsSetThroughTheAPI(t *testing.T) {
	q, _ := open(t)
	r := labelRunner(t, q, "agentbus")
	j := makeJob(t, q, Spec{Harness: "claude", AgentID: "claude", AgentBox: "asker", Folder: "/x", Labels: []string{"agentbus", "claude@2.1.358"}})
	if got := takes(t, q, r); got != "" {
		t.Fatalf("taken before the label was set: %s", got)
	}
	if _, err := q.SetLabelBy(DefaultTeam, conA, "claude@2.1.358", nil, labelActor); err != nil {
		t.Fatal(err)
	}
	if got := takes(t, q, r); got != j.ID {
		t.Fatalf("took %q, want %s", got, j.ID)
	}
}

// Each set and each removal is one fact due for the record, with the
// machine, the label and who; setting a label already set is none.
func TestLabelChangesAreDue(t *testing.T) {
	q, _ := open(t)
	labelRunner(t, q)
	for range 2 {
		if _, err := q.SetLabelBy(DefaultTeam, conA, "gpu", nil, labelActor); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := q.RemoveLabelBy(DefaultTeam, conA, "gpu", nil, labelActor); err != nil {
		t.Fatal(err)
	}
	var got []Due
	if _, err := q.SettleDue(100, func(d Due) error {
		if d.What == DueLabelSet || d.What == DueLabelRemoved {
			got = append(got, d)
		}
		return nil
	}, nil); err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].What != DueLabelSet || got[1].What != DueLabelRemoved || got[0].ID != got[1].ID {
		t.Fatalf("due: %+v", got)
	}
	for _, d := range got {
		if d.Machine != conA || d.Label != "gpu" || string(d.Actor) != string(labelActor) || d.At == 0 {
			t.Errorf("%s: %+v", d.What, d)
		}
	}
}

// A label's shape, the machine and the bound are checked.
func TestSetLabelRefuses(t *testing.T) {
	q, _ := open(t)
	labelRunner(t, q)
	for _, bad := range []string{"", "@1", "claude@", "a b", "claude@1@2", "-x"} {
		if _, err := q.SetLabelBy(DefaultTeam, conA, bad, nil, nil); !errors.Is(err, ErrBadState) {
			t.Errorf("%q: %v, want ErrBadState", bad, err)
		}
	}
	if _, err := q.SetLabelBy(DefaultTeam, conB, "gpu", nil, nil); !errors.Is(err, ErrNotFound) {
		t.Errorf("another machine: %v", err)
	}
	for i := range MaxSetLabels {
		if _, err := q.SetLabelBy(DefaultTeam, conA, "l"+string(rune('a'+i/26))+string(rune('a'+i%26)), nil, nil); err != nil {
			t.Fatal(i, err)
		}
	}
	if _, err := q.SetLabelBy(DefaultTeam, conA, "one-more", nil, nil); !errors.Is(err, ErrTooManyLabels) {
		t.Errorf("past the bound: %v", err)
	}
}
