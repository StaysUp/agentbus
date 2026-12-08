//go:build integration

package main

import "testing"

// A call held on a separate runner process shows in the session's status on
// control, and the answer moves it on. The runner's gateway records
// approval.requested and the runner pushes it to control's record; control's
// queue reads its approvals from the record past its own saved position
// (queue/watchstatus.go ReadApprovals), never from a message it must not
// miss. The answer, approval.decided, is read the same way.
func TestXProcHeldCallShowsInSessionStatus(t *testing.T) {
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

	waitFor(t, "waiting-for-approval in the session's status", func() bool {
		status, turn := sessionStatus(t, x, st.Session)
		return status == "waiting-for-approval" && turn == st.Turn
	})
	id := x.listedApproval()
	if id == "" {
		t.Fatal("the held call does not list on control")
	}
	if code, b := x.post("/api/v0/approvals/"+id, map[string]any{"decision": "allow"}); code != 204 {
		t.Fatalf("decide allow: %d %s", code, b)
	}
	waitFor(t, "the session's status past the answered call", func() bool {
		status, _ := sessionStatus(t, x, st.Session)
		return status != "" && status != "waiting-for-approval"
	})
	waitFor(t, "the released turn finished", func() bool {
		return hasKind(x.recordKinds(st.Session), "run.ended")
	})
	waitFor(t, "the session settled", func() bool {
		status, turn := sessionStatus(t, x, st.Session)
		return status == "input-required" && turn == st.Turn
	})
}
