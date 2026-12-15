package queue

import (
	"strings"
	"testing"
)

// A processes job goes only to the runner of the machine it names, in a
// folder place, and names its turn. What it answers names command lines:
// control holds it in memory only, never in the job's stored result, and
// DropProcesses removes both the job and that answer.
func TestProcessesJob(t *testing.T) {
	q, _ := open(t)
	connB := capsRunner(t, q, nil, &Capabilities{Wall: testWall(), Connector: conB})
	connA := capsRunner(t, q, nil, &Capabilities{Wall: testWall(), Connector: conA})
	const turn = "t_0123456789abcdef"
	j, err := q.AskProcesses(DefaultTeam, conA, turn)
	if err != nil || j.Kind != KindProcesses || j.Spec.Machine != conA || j.Spec.ProcessesOf != turn {
		t.Fatalf("processes job %+v %v", j, err)
	}
	if got := takesFolder(t, q, connB); got != "" {
		t.Fatalf("another machine took the processes job: %s", got)
	}
	if got := takes(t, q, connA); got != "" {
		t.Fatalf("a turn place took the processes job: %s", got)
	}
	if got := takesFolder(t, q, connA); got != j.ID {
		t.Fatalf("the machine took %q, want %s", got, j.ID)
	}
	a := mustAttempt(t, q, j.ID)
	if _, _, err := q.Start(connA.ID, a, 1, lease); err != nil {
		t.Fatal(err)
	}
	const secret = "curl -H secret-header-value"
	if _, err := q.End(connA.ID, a, 1, Finish{Status: Finished,
		Result: []byte(`{"processes":{"processes":[{"pid":7,"command":"` + secret + `","started":"2026-12-11T12:00:00Z","seconds":3}]}}`)}); err != nil {
		t.Fatal(err)
	}
	got, err := q.Get(DefaultTeam, j.ID)
	if err != nil || got.Ended == nil || got.State != Finished {
		t.Fatalf("after its end: %+v %v", got, err)
	}
	if strings.Contains(string(got.Result), "secret") {
		t.Fatalf("the stored result holds the command line: %s", got.Result)
	}
	for _, at := range got.Attempts {
		if strings.Contains(string(at.Result), "secret") {
			t.Fatalf("the stored attempt holds the command line: %s", at.Result)
		}
	}
	l, ok := q.ProcessesShown(j.ID)
	if !ok || len(l.Processes) != 1 || l.Processes[0].PID != 7 || l.Processes[0].Command != secret {
		t.Fatalf("held answer %+v %v", l, ok)
	}
	if err := q.DropProcesses(DefaultTeam, j.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := q.Get(DefaultTeam, j.ID); err == nil {
		t.Fatal("a read processes job is kept")
	}
	if _, ok := q.ProcessesShown(j.ID); ok {
		t.Fatal("a read processes job's answer is still held")
	}
}
