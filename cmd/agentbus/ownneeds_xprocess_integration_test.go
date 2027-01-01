//go:build integration

package main

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

// An agent's own need of a label, across control and two runners that are
// processes of their own: the step of an automation that asks it waits while
// only the laptop, which has no such label, is connected and free, and runs on
// the labelled server once that one is back. The laptop takes a turn of an
// agent with no needs meanwhile, so it was asking for work all along. A turn
// the person asks of the agent waits too, and once no machine has the label a
// new one is refused.
func TestXProcAnAgentsOwnNeedKeepsAStepOnItsMachine(t *testing.T) {
	t.Parallel()
	x := startServerEnv(t, nil, "claude")
	x.setAgentEnv(`ABTEST_FAKE_STDOUT={"type":"result","subtype":"success","result":"done","session_id":"fake-resume-1"}`)
	x.addRunner("laptop")
	x.addRunner("server")
	laptop, _ := x.runnerNamed("laptop")
	server, ok := x.runnerNamed("server")
	if !ok {
		t.Fatal("no runner server")
	}
	if code, raw := x.do("PUT", "/api/v0/runners/"+server.ID+"/labels/always-on", nil); code != http.StatusOK {
		t.Fatalf("the label: %d %s", code, raw)
	}
	nightly := agentOf(t, x, map[string]any{"name": "Nightly", "harness": "claude", "access": "subscription",
		"needs": []map[string]any{{"name": "always-on", "how": "Set the label always-on on the server that stays on."}}})
	hand := claudeAgent(t, x, "Hand")
	var ag struct {
		Ready       bool
		Needs       []struct{ Name string }
		CannotRunOn []struct{ Machine, Why string } `json:"cannot_run_on"`
	}
	var code int
	var raw []byte
	waitFor(t, "the server's report of claude", func() bool {
		code, raw = x.get("/api/v0/agents/" + nightly)
		return code != http.StatusOK || json.Unmarshal(raw, &ag) != nil || ag.Ready
	})
	if code != http.StatusOK || len(ag.Needs) != 1 || ag.Needs[0].Name != "always-on" ||
		len(ag.CannotRunOn) != 1 || ag.CannotRunOn[0].Machine != laptop.ID || !strings.Contains(ag.CannotRunOn[0].Why, "needs always-on") {
		t.Fatalf("the agent: %d %s", code, raw)
	}
	const file = "package: nightly\nkind: automation\nversion: 1\ntitle: Nightly\ndescription: D.\nneeds: {agents: [Nightly]}\non: {call: {}}\n" +
		"steps:\n  - id: look\n    uses: ask_agent\n    with: {agent: Nightly, prompt: look}\n"
	if code, raw := x.post("/api/v0/automations", map[string]any{"file": file}); code != http.StatusCreated {
		t.Fatalf("add: %d %s", code, raw)
	}
	x.stopRunner("server")
	code, raw = x.post("/api/v0/automations/nightly/runs", map[string]any{})
	var st struct{ Run string }
	if code != http.StatusAccepted || json.Unmarshal(raw, &st) != nil || st.Run == "" {
		t.Fatalf("run: %d %s", code, raw)
	}
	waitFor(t, "the step's turn", func() bool { return x.automationRun(st.Run).Steps[0].Turn != "" })
	step := x.automationRun(st.Run).Steps[0].Turn
	codeT, other := x.startTurnX(map[string]any{"agent": hand, "prompt": "hi"})
	if codeT != http.StatusAccepted || other.Turn == "" {
		t.Fatalf("the other turn: %d %+v", codeT, other)
	}
	x.waitTurnEnd(other.Turn, "completed")
	if _, machine := x.turnMachine(other.Turn); machine != laptop.ID {
		t.Fatalf("the turn with no needs ran on %q, want the laptop", machine)
	}
	if state, machine := x.turnMachine(step); state != "submitted" || machine != "" {
		t.Fatalf("the step's turn: %s on %q, want it waiting for the server", state, machine)
	}
	codeT, asked := x.startTurnX(map[string]any{"agent": nightly, "prompt": "hi"})
	if codeT != http.StatusAccepted || asked.Turn == "" {
		t.Fatalf("a turn of Nightly: %d %+v", codeT, asked)
	}
	x.runRunnerAt(x.base, "server", x.runnerHomes["server"])
	for _, turn := range []string{step, asked.Turn} {
		x.waitTurnEnd(turn, "completed")
		if _, machine := x.turnMachine(turn); machine != server.ID {
			t.Errorf("%s ran on %s, want the server %s", turn, machine, server.ID)
		}
	}
	// With the label gone no machine has it: a new turn is refused, in the
	// agent's words.
	if code, raw := x.do("DELETE", "/api/v0/runners/"+server.ID+"/labels/always-on", nil); code/100 != 2 {
		t.Fatalf("remove the label: %d %s", code, raw)
	}
	if code, raw := x.post("/api/v0/turns", map[string]any{"agent": nightly, "prompt": "hi"}); code != http.StatusConflict ||
		!strings.Contains(string(raw), "No machine has always-on, which Nightly needs.") || strings.Contains(string(raw), "package") {
		t.Errorf("a turn no machine has always-on for: %d %s", code, raw)
	}
}
