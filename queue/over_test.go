package queue

import (
	"errors"
	"testing"

	"github.com/staysup/agentbus/ids"
	"github.com/staysup/agentbus/policy"
)

// wantOver checks that session, whose turns are of spec, reads as one that takes
// no more turns, with want when it is set and in the words why.
func wantOver(t *testing.T, q *Queue, session string, spec Spec, want error, why string) {
	t.Helper()
	over, err := q.SessionsOver(DefaultTeam, map[ids.SessionID]Spec{ids.SessionID(session): spec})
	if err != nil {
		t.Fatal(err)
	}
	got := over[ids.SessionID(session)]
	if want != nil && !errors.Is(got, want) {
		t.Errorf("the session reads %v, want %v", got, want)
	}
	if words, _ := Refused(got); words != why {
		t.Errorf("it says %q, want %q", words, why)
	}
}

// One read answers for many sessions, each for itself, and says nothing of one
// that goes on or that the queue does not know.
func TestSessionsOverEachForItself(t *testing.T) {
	q, _ := open(t)
	rn := capsRunner(t, q, nil, &Capabilities{Machine: conA})
	on := makeJob(t, q, Spec{Harness: "claude", AgentID: "claude", AgentBox: "asker", Folder: "/x"})
	runJob(t, q, rn, Result{})
	over, err := q.SessionsOver(DefaultTeam, map[ids.SessionID]Spec{
		ids.SessionID(on.Session): {},
		"unknown":                 {Workspace: "ws_0123456789abcdef"},
		"copy":                    {Isolate: true},
		"agent":                   {AgentID: "a_1", AgentName: "Old", AgentMode: policy.Copy},
		"scratch":                 {AgentID: "a_1", AgentName: "Old", AgentMode: policy.Copy, Scratch: "scratch"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(over) != 2 {
		t.Errorf("sessions that take no more turns: %v, want copy and agent alone", over)
	}
	for session, want := range map[ids.SessionID]string{"copy": CopySessionRetired, "agent": CopyAgentRetired("Old")} {
		if why, status := Refused(over[session]); why != want || status != 410 {
			t.Errorf("%s: %d %q, want 410 %q", session, status, why, want)
		}
	}
}
