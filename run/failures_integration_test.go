//go:build integration

package run

import (
	"strings"
	"testing"

	"github.com/staysup/agentbus/store"
)

// closedTurn runs harness on an agent that is /bin/sh -c script and returns
// the turn as the record lists it once it ended.
func closedTurn(t *testing.T, harness, script string) store.Turn {
	t.Helper()
	e, st := sandboxEngine(t, "", true, script)
	turn, err := e.Start(Request{Harness: harness, Folder: t.TempDir(), Prompt: "hi"})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	<-turn.Done()
	list, err := st.Turns(store.TurnQuery{Limit: 2})
	if err != nil || len(list.Turns) != 1 {
		t.Fatalf("Turns: %d turns, %v, want the one turn", len(list.Turns), err)
	}
	return list.Turns[0]
}

// agy's "Eligibility check failed" line came from control's stand-in (slice
// 3 of 0.6.11, 2026-12-02): on its own login agy passes the check, so its
// entry no longer turns the line into "add a Gemini API key". It shows as
// agy wrote it, and stays in the error tail. Info.Plain itself is tested in
// harness/failures_test.go.
func TestEligibilityLineShownAsWritten(t *testing.T) {
	const line = "Eligibility check failed: failed to fetch user info: 401 Unauthorized"
	got := closedTurn(t, "agy", `echo "`+line+`" >&2; exit 1`)
	if got.Error != line {
		t.Errorf("error %q, want %q", got.Error, line)
	}
	if !strings.Contains(got.ErrorTail, line) {
		t.Errorf("error tail %q lost the agent's own line", got.ErrorTail)
	}
}

// An error no harness lists is the turn's error as the agent wrote it.
func TestUnknownFailureUnchanged(t *testing.T) {
	const line = "error: invalid model selection"
	if got := closedTurn(t, "agy", `echo "`+line+`" >&2; exit 1`); got.Error != line {
		t.Errorf("error %q, want %q", got.Error, line)
	}
}
