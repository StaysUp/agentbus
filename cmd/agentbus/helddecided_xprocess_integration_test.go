//go:build integration

package main

// store.HeldTurns seeks an approval's decision on its request's session and
// turn, so every writer of approval.decided must record it on the request's
// own session and turn, or that turn reads waiting-for-approval for good.
// There are three writers, each driven here with control and a separate runner
// process:
//
//   - a person's answer, through POST /api/v0/approvals/{id}
//     (api/approvals.go, recordDecision);
//   - control's tool gate ending a held tool call itself, here on a dropped
//     connection (api/toolgate.go, recordHoldEnded). Its other ending, no
//     answer in the hold's window, takes gateway.HoldTimeout (60 s) on control,
//     which the binary has no test knob for; both endings record through that
//     same recordHoldEnded, so one of them pins it;
//   - a runner's gateway timing out its hold (gateway/hold.go, recordDecided),
//     pushed to control through the runner protocol (jobs/record.go).
//
// Each test reads HeldTurns from control's own record, beside control, and
// checks the decision event itself names its request's session and turn: so it
// fails on a decision recorded on another turn however HeldTurns matches one
// (12-20: each was shown failing by recording the decision on turn+"-other").
// The decision is found by its approval id in the whole record, not in one
// session's events (decisionOf, helddecided_test.go), so one recorded on
// another session, or a second one anywhere, fails at once rather than leaving
// the test waiting for an event that never reaches the request's session.
//
// Every turn here is a Sandbox turn, because only a Sandbox turn runs under
// the person's permission rules (queue.RulesApply): a Copy or Direct turn runs
// under settings.NoRules, where nothing is on ask and no call is ever held.

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/staysup/agentbus/store"
)

// approvalRows are the approval.requested and approval.decided events of
// control's whole record, oldest first, read from it opened read-only beside
// control, which holds it open.
func (x *xproc) approvalRows() []approvalRow {
	x.t.Helper()
	st, err := store.OpenReadOnly(filepath.Join(x.serverHome, "events.db"))
	if err != nil {
		x.t.Fatal(err)
	}
	defer st.Close()
	evs, err := st.ApprovalEvents()
	if err != nil {
		x.t.Fatal(err)
	}
	return approvalRowsOf(evs)
}

// heldOnControl is store.HeldTurns of one turn, read from control's own
// record, opened read-only beside control, which holds it open.
func (x *xproc) heldOnControl(session, turn string) map[string]bool {
	x.t.Helper()
	st, err := store.OpenReadOnly(filepath.Join(x.serverHome, "events.db"))
	if err != nil {
		x.t.Fatal(err)
	}
	defer st.Close()
	held, err := st.HeldTurns([]store.TurnRef{{Session: session, Turn: turn}})
	if err != nil {
		x.t.Fatal(err)
	}
	return held
}

// waitRequested waits for turn's approval.requested in control's record and
// for HeldTurns to hold the turn, and returns the request.
func waitRequested(t *testing.T, x *xproc, session, turn string) approvalRow {
	t.Helper()
	req := waitRequest(t, x, session, turn)
	if !x.heldOnControl(session, turn)[turn] {
		t.Fatalf("HeldTurns misses turn %s while its call is held", turn)
	}
	return req
}

// waitRequest waits for turn's approval.requested anywhere in control's
// record, and fails at once on one of another session or with no approval id.
func waitRequest(t *testing.T, x *xproc, session, turn string) approvalRow {
	t.Helper()
	var req approvalRow
	var err error
	waitFor(t, "the held call's approval.requested on control", func() bool {
		var found bool
		req, found, err = requestOf(x.approvalRows(), session, turn)
		return found
	})
	if err != nil {
		t.Fatal(err)
	}
	return req
}

// checkDecidedOnRequest waits for req's approval.decided anywhere in control's
// record, found by its approval id, checks it is the only one and names req's
// session and turn, that its text holds want, and that HeldTurns no longer
// holds the turn. A decision on another session or turn fails at once.
func checkDecidedOnRequest(t *testing.T, x *xproc, req approvalRow, want string) {
	t.Helper()
	var dec approvalRow
	var err error
	waitFor(t, "approval.decided on control", func() bool {
		var found bool
		dec, found, err = decisionOf(x.approvalRows(), req)
		return found
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(dec.Text, want) {
		t.Fatalf("approval.decided text %q, want %q in it", dec.Text, want)
	}
	if held := x.heldOnControl(req.Session, req.Turn); held[req.Turn] {
		t.Fatalf("HeldTurns still holds turn %s after its approval.decided: %v", req.Turn, held)
	}
}

// A person's answer on control to a call held on a runner's gateway.
func TestXProcHeldClearsOnAPersonsAnswer(t *testing.T) {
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
	req := waitRequested(t, x, st.Session, st.Turn)
	if code, b := x.post("/api/v0/approvals/"+req.Approval, map[string]any{"decision": "refuse"}); code != 204 {
		t.Fatalf("decide refuse: %d %s", code, b)
	}
	checkDecidedOnRequest(t, x, req, "refused")
}

// A runner's gateway that times out its hold records approval.decided itself,
// and control's record takes it on the request's turn.
func TestXProcHeldClearsOnARunnersTimeout(t *testing.T) {
	t.Parallel()
	folder := t.TempDir()
	upstream := askStreamUpstream(t)
	defer upstream.Close()

	x := startServerUpstream(t, upstream.URL, "claude")
	setAskRule(t, x)
	// Shorten the runner's hold so it times out on its own, well inside the
	// test, as in TestXProcHoldTimesOutReachesControl. The test never reads
	// the call while it is held, so the hold's length matters only for speed.
	x.setAgentEnv("ABTEST_FAKE_CALL=1", "AGENTBUS_TEST_HOLD_MS=600")
	x.addRunner("far", folder)
	fs := x.folders()
	code, st := x.startTurnX(map[string]any{"agent": "claude", "folder_ref": fs[0].Ref,
		"machine": fs[0].Machine, "prompt": "do a thing", "mode": "sandbox"})
	if code/100 != 2 || st.Session == "" {
		t.Fatalf("POST /api/v0/turns: %d %+v", code, st)
	}
	// The request is read from the record, which keeps it; HeldTurns is read
	// only after the decision, as a loaded machine can let the hold pass unseen.
	req := waitRequest(t, x, st.Session, st.Turn)
	checkDecidedOnRequest(t, x, req, "no one answered")
}

// Control's tool gate holds an agent's ask_agent call (an app, gated by name
// like any tool); the agent's connection drops when its turn is stopped, and
// the gate records approval.decided itself. The saved agent is Direct, which
// the turn narrows to Sandbox, so the turn runs under the person's rules and
// its ask_agent call is held.
func TestXProcHeldClearsOnAToolGateEnding(t *testing.T) {
	t.Parallel()
	folder := t.TempDir()
	x := startServer(t, "claude")
	code, raw := x.post("/api/v0/agents", map[string]any{"name": "Lead", "harness": "claude", "access": "subscription", "mode": "direct", "box": "none"})
	var lead struct {
		ID string `json:"id"`
	}
	if code != 201 || json.Unmarshal(raw, &lead) != nil || lead.ID == "" {
		t.Fatalf("save Lead: %d %s", code, raw)
	}
	setAskEntries(t, x, "ask_agent")
	call, _ := json.Marshal(map[string]any{"name": "ask_agent", "arguments": map[string]any{"agent": lead.ID, "prompt": "do the work"}})
	x.setAgentEnv("ABTEST_FAKE_MCP_PROMPT=ask someone", "ABTEST_FAKE_MCP="+string(call))
	x.addRunner("far", folder)
	fs := x.folders()
	code, st := x.startTurnX(map[string]any{"agent": lead.ID, "folder_ref": fs[0].Ref,
		"machine": fs[0].Machine, "prompt": "ask someone", "mode": "sandbox"})
	if code/100 != 2 || st.Session == "" {
		t.Fatalf("the lead's turn: %d %+v", code, st)
	}
	req := waitRequested(t, x, st.Session, st.Turn)
	if code, raw := x.post("/api/v0/turns/"+st.Turn+"/stop", map[string]any{}); code/100 != 2 {
		t.Fatalf("stop: %d %s", code, raw)
	}
	checkDecidedOnRequest(t, x, req, "connection closed")
}
