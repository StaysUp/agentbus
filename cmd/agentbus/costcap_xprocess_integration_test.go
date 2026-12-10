//go:build integration

package main

// The cost cap reads a call as free only when the gateway itself marked it
// unsent (event.Event Unsent), across processes: control and a separate
// runner, the fake agent calling the vendor through control's relay (#309,
// #315). The vendor is a fake on a loopback port nothing listens on at first,
// so the first call fails on the dial; it is brought back for the next.

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/staysup/agentbus/event"
)

// sessionEvents are the events control's record holds for session.
func (x *xproc) sessionEvents(session string) []event.Event {
	x.t.Helper()
	code, b := x.get("/api/v0/sessions/" + session + "/events")
	var page struct {
		Events []event.Event `json:"events"`
	}
	if code != 200 || json.Unmarshal(b, &page) != nil {
		x.t.Fatalf("GET the events of %s: %d %s", session, code, b)
	}
	return page.Events
}

// responded is the model.responded events of session, from control's record.
func (x *xproc) responded(session string) []event.Event {
	var out []event.Event
	for _, e := range x.sessionEvents(session) {
		if e.Kind == event.ModelResponded {
			out = append(out, e)
		}
	}
	return out
}

// A call that failed on the dial is marked unsent by the gateway, on
// control's record, so the work its tree asks for is let through under the
// cap. A call the vendor answered, whose cost is not complete (a model with
// no price), makes the tree's cost unknown, and the next asked work is
// refused, saying so.
func TestXProcCostCapLetsAnUnsentCallThroughAndRefusesAnUnpricedOne(t *testing.T) {
	folder := t.TempDir()
	dir := t.TempDir()
	asked, gate := filepath.Join(dir, "asked"), filepath.Join(dir, "gate")
	dialed, recorded := filepath.Join(dir, "dialed"), filepath.Join(dir, "recorded")
	v := newAwayVendor(t, "")
	v.down() // nothing listens: the first call fails on the dial
	x := startServerEnv(t, []string{"AGENTBUS_TEST_UPSTREAM=" + v.url()}, "claude")
	req, _ := http.NewRequest("PATCH", x.base+"/api/v0/settings/permissions", strings.NewReader(`{"limits":{"max_cost_usd_per_tree":5}}`))
	req.Header.Set("Authorization", "Bearer "+x.tok)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("If-Match", "*")
	resp, err := http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("set the cap: %v %v", err, resp)
	}
	resp.Body.Close()

	// The person's turn "ask someone" calls the vendor, asks for work
	// ("follow up"), and is held until the vendor is back. That work calls
	// the vendor (claude-x, which has no price) and asks once more.
	bodies, _ := json.Marshal(map[string][]string{"ask someone": {retryBody}, "follow up": {retryBody}})
	steps, _ := json.Marshal(map[string][]map[string]string{"ask someone": {{"wait": gate}}})
	x.setAgentEnv(
		`ABTEST_FAKE_ASK={"agent":"claude","prompt":"follow up"}`,
		"ABTEST_FAKE_ASK_BARE=1",
		"ABTEST_FAKE_ASKED="+asked,
		// Each ask is made only once the call before it is on control's
		// record.
		"ABTEST_FAKE_ASK_WAIT="+dialed,
		"ABTEST_FAKE_FOLLOWUP_WAIT="+recorded,
		"ABTEST_FAKE_BODIES="+string(bodies),
		"ABTEST_FAKE_STEPS="+string(steps),
		`ABTEST_FAKE_STDOUT={"type":"result","subtype":"success","result":"done","session_id":"fake-resume-1"}`,
	)
	asker := startAsker(t, x, folder)

	// The first call failed on the dial and control's record marks it unsent,
	// as the gateway made it; the work asked after that is let through.
	var dial event.Event
	waitFor(t, "the failed dial on control's record", func() bool {
		for _, e := range x.responded(asker) {
			dial = e
			return true
		}
		return false
	})
	if !dial.Unsent || dial.Status != http.StatusBadGateway || dial.Error == "" || dial.Usage != nil || dial.CostComplete == nil || *dial.CostComplete {
		t.Fatalf("the failed dial on control's record: %+v, want unsent, 502, no usage, cost not complete", dial)
	}
	if err := os.WriteFile(dialed, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the ask", func() bool { _, err := os.Stat(asked); return err == nil })
	work, _ := askedSession(t, asked)

	// The vendor is back: the work calls it, and its answer has no complete
	// cost, so its own ask is refused.
	v.back()
	if err := os.WriteFile(gate, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	var sent event.Event
	waitFor(t, "the vendor's answer on control's record", func() bool {
		for _, e := range x.responded(work) {
			sent = e
			return true
		}
		return false
	})
	if sent.Unsent || sent.Status != http.StatusOK || sent.Usage == nil || sent.CostComplete == nil || *sent.CostComplete {
		t.Fatalf("the vendor's answer on control's record: %+v, want sent, 200, with usage, cost not complete", sent)
	}
	if err := os.WriteFile(recorded, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the work's own ask answered", func() bool { _, err := os.Stat(asked + ".followup"); return err == nil })
	b, _ := os.ReadFile(asked + ".followup")
	if !strings.HasPrefix(string(b), "403 ") || !strings.Contains(string(b), "not fully known") {
		t.Fatalf("the ask after a call with no complete cost: %s, want 403 saying the cost is not fully known", b)
	}
	if got := x.turnsIn(work); len(got) != 1 {
		t.Fatalf("the work's session has %d turns, want 1: the refused ask started none", len(got))
	}
}
