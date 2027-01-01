//go:build integration

package main

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestXProcARemovedMachineEndsAFirstTurnToo: control and a runner of its own. The
// machine is stopped while three sessions are on it: one that ran, one whose first
// turn waits, and one that was sent nothing. Once the machine is removed, both
// waiting turns end, and all three sessions say the same thing, in their rows and
// to a send. A machine that joins again runs neither old prompt, and all three
// sessions go on (#650: the first turn waited for good, and ran then).
func TestXProcARemovedMachineEndsAFirstTurnToo(t *testing.T) {
	t.Parallel()
	clock := filepath.Join(t.TempDir(), "clock")
	x := startServerEnv(t, []string{"AGENTBUS_TEST_CLOCK_SKEW_FILE=" + clock})
	x.setAgentEnv(`ABTEST_FAKE_STDOUT={"type":"result","subtype":"success","result":"done","session_id":"fake-resume-1"}`)
	home, folder := t.TempDir(), folderWith(t)
	x.startRunnerAt(x.base, "box", home, folder)
	f := x.folders()[0]

	ran, _ := sessionIn(t, x, f)
	x.waitTurnEnd(lifeTurn(t, x, ran, "claude", "one").Turn, "completed")
	first, _ := sessionIn(t, x, f)
	unsent, _ := sessionIn(t, x, f)
	x.stopRunner("box")
	waits := map[string]string{
		"a next turn":  lifeTurn(t, x, ran, "claude", "two").Turn,
		"a first turn": lifeTurn(t, x, first, "claude", "one").Turn,
	}

	moveClockOn(t, clock, 2*time.Minute)
	if code, raw := x.do("POST", "/api/v0/runners/"+f.Machine+"/remove", nil); code != http.StatusNoContent {
		t.Fatalf("remove the machine: %d %s", code, raw)
	}
	const why = `this session belongs to the machine "box", which was removed`
	for _, session := range []string{ran, first, unsent} {
		row := x.whyOf(session)
		code, raw := x.post("/api/v0/turns", map[string]any{"session": session, "agent": "claude", "prompt": "go on"})
		var no struct{ Error string }
		if code != http.StatusConflict || json.Unmarshal(raw, &no) != nil || !strings.HasPrefix(no.Error, why) || row.Resumable || row.Why != no.Error {
			t.Errorf("a turn sent once the machine is removed: %d %s; its session's row: %+v; want 409 and the row to say the same", code, raw, row)
		}
	}
	for name, turn := range waits {
		if state, said := x.turnOf(turn); state != "failed" || said != x.whyOf(first).Why {
			t.Errorf("%s: %s %q, want it failed with its session's why", name, state, said)
		}
	}

	// The machine joins again: a new sign-in in the same data folder.
	if err := os.Remove(filepath.Join(stateOf(home), runnerState)); err != nil {
		t.Fatal(err)
	}
	x.startRunnerAt(x.base, "box", home, folder)
	for _, session := range []string{ran, first, unsent} {
		x.waitTurnEnd(lifeTurn(t, x, session, "claude", "again").Turn, "completed")
	}
	for name, turn := range waits {
		if state, _ := x.turnOf(turn); state != "failed" {
			t.Errorf("%s, once the machine is back: %s, want it still failed", name, state)
		}
	}
}
