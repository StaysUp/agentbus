package queue

import (
	"errors"
	"strings"
	"testing"

	"github.com/staysup/agentbus/event"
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
		"copy":                    {NotUsable: PlaceNotUsable},
		"agent":                   {AgentID: "a_1", AgentName: "Old", AgentMode: policy.Copy},
		"scratch":                 {AgentID: "a_1", AgentName: "Old", AgentMode: policy.Copy, Scratch: "scratch"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(over) != 2 {
		t.Errorf("sessions that take no more turns: %v, want copy and agent alone", over)
	}
	for session, want := range map[ids.SessionID]string{"copy": PlaceNotUsable, "agent": AgentNotForFolders("Old")} {
		if why, status := Refused(over[session]); why != want || status != 409 {
			t.Errorf("%s: %d %q, want 409 %q", session, status, why, want)
		}
	}
}

// Why a folder check made no workspace: its own reason, that it gave none, or, for a
// reason too long to show, where it is.
func TestFolderRefusedIsTrueOfItsCheck(t *testing.T) {
	const check = "job_0123456789abcdef"
	for _, c := range []struct{ refused, has, hasNot string }{
		{"the folder does not exist", "takes no turns: the folder does not exist. Start", "machine-actions"},
		{"", "its check ended with no answer", "machine-actions"},
		{strings.Repeat("a long reason ", 40), "too long to show here: read it at GET /api/v0/machine-actions/" + check + ". Start", "no answer"},
	} {
		got := FolderRefused(check, c.refused)
		if !strings.Contains(got, c.has) || strings.Contains(got, c.hasNot) || len(got) > event.ErrorLineMax {
			t.Errorf("a reason of %d bytes: %q (%d bytes), want it to hold %q and not %q", len(c.refused), got, len(got), c.has, c.hasNot)
		}
	}
}
