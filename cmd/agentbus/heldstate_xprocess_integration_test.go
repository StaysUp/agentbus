//go:build integration

package main

import "testing"

// A call held on a separate runner process shows as its turn's state on
// control, waiting-for-approval, and as its session's, read from that turn;
// the answer moves it on. The runner's gateway records approval.requested and
// the runner pushes it to control's record; control reads the held calls
// from the record when the turn is read (store.HeldTurns), so no message
// between processes can be missed and nothing keeps a copy. The answer,
// approval.decided, is read the same way.
func TestXProcHeldCallShowsInTurnState(t *testing.T) {
	t.Parallel()
	folder := t.TempDir()
	upstream := askStreamUpstream(t)
	defer upstream.Close()

	x := startServerUpstream(t, upstream.URL, "claude")
	setAskRule(t, x)
	x.setAgentEnv("ABTEST_FAKE_CALL=1")
	x.addRunner("far", folder)
	fs := x.folders()

	code, st := x.startTurnX(map[string]any{"agent": "claude", "folder_ref": fs[0].Ref,
		"machine": fs[0].Machine, "prompt": "do a thing", "mode": "sandbox"})
	if code/100 != 2 || st.Session == "" {
		t.Fatalf("POST /api/v0/turns: %d %+v", code, st)
	}

	waitFor(t, "waiting-for-approval in the turn's state", func() bool {
		return turnState(t, x, st.Turn) == "waiting-for-approval"
	})
	if got := sessionState(t, x, st.Session); got != "waiting-for-approval" {
		t.Fatalf("the session reads %q, want its latest turn's, waiting-for-approval", got)
	}
	id := x.listedApproval()
	if id == "" {
		t.Fatal("the held call does not list on control")
	}
	if code, b := x.post("/api/v0/approvals/"+id, map[string]any{"decision": "allow"}); code != 204 {
		t.Fatalf("decide allow: %d %s", code, b)
	}
	waitFor(t, "the turn's state past the answered call", func() bool {
		s := turnState(t, x, st.Turn)
		return s != "" && s != "waiting-for-approval"
	})
	waitFor(t, "the released turn completed", func() bool {
		return turnState(t, x, st.Turn) == "completed"
	})
	if got := sessionState(t, x, st.Session); got != "completed" {
		t.Fatalf("the session reads %q, want completed", got)
	}
}
