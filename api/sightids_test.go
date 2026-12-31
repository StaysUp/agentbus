package api

import (
	"net/http"
	"strings"
	"testing"

	"github.com/staysup/agentbus/policy"
)

// The findings of the second review of sight at 729311c7, each as it was found.

// An agent may be named as another's id reads. Whose it is, is asked by its own id.
func TestAnAgentNamedAsAnothersIDIsItsMakers(t *testing.T) {
	t.Parallel()
	x := newSightEnv(t)
	a, b := x.alice, x.bob
	hers := string(x.agentBy(t, a.key.Key, string(b.agent)))
	his := string(x.agentBy(t, b.key.Key, string(a.agent)))
	if _, list := with(t, x.env, b.key.Key, "GET", "/api/v0/agents", ""); strings.Contains(list, hers) || !strings.Contains(list, his) {
		t.Errorf("Bob lists: %s", list)
	}
	if _, made := with(t, x.env, b.key.Key, "GET", "/api/v0/keys/"+a.key.ID+"/made", ""); strings.Contains(made, hers) {
		t.Errorf("what Alice's key made, to Bob: %s", made)
	}
	for _, c := range []struct {
		method, path, body string
		hers, his          int
	}{
		{"GET", "/api/v0/agents/ID", "", http.StatusNotFound, http.StatusOK},
		{"POST", "/api/v0/turns", `{"agent":"ID","prompt":"hi"}`, http.StatusBadRequest, http.StatusAccepted},
		{"POST", "/api/v0/sessions", `{"agent":"ID"}`, http.StatusBadRequest, http.StatusCreated},
		{"DELETE", "/api/v0/agents/ID", "", http.StatusNotFound, http.StatusNoContent},
	} {
		for id, want := range map[string]int{hers: c.hers, his: c.his} {
			if code, raw := with(t, x.env, b.key.Key, c.method, strings.Replace(c.path, "ID", id, 1), strings.Replace(c.body, "ID", id, 1)); code != want {
				t.Errorf("%s %s of %s: %d %s, want %d", c.method, c.path, id, code, raw, want)
			}
		}
	}
	// A name in other letters is the agent that has it now, not one removed.
	gone := x.agentBy(t, a.key.Key, "Dup")
	if code, raw := with(t, x.env, a.key.Key, "DELETE", "/api/v0/agents/"+string(gone), ""); code != http.StatusNoContent {
		t.Fatalf("%d %s", code, raw)
	}
	x.agentBy(t, b.key.Key, "dup")
	x.turnBy(t, b.key.Key, `{"agent":"Dup","prompt":"hi"}`)
}

// nothing else, and a line that forbids it there holds.
func TestACommandInASharedSessionIsAskedAsOne(t *testing.T) {
	t.Parallel()
	x := newSightEnv(t)
	s := x.turnBy(t, token, `{"agent":"Writer","prompt":"hi"}`).Session
	on := func(action string) policy.Rule { return policy.Rule{Action: action, On: "Session::" + s} }
	agent := policy.Rule{Action: "startTurn", On: "Agent::Writer"}
	forbidden := allowing(on("runShell"))
	forbidden.Forbid = []policy.Rule{on("runShell")}
	for name, c := range map[string]struct {
		lines         policy.Spec
		command, turn int
	}{
		"for turns":               {allowing(on("startTurn"), agent), http.StatusForbidden, http.StatusAccepted},
		"for commands":            {allowing(on("runShell"), agent), http.StatusAccepted, http.StatusForbidden},
		"for commands, forbidden": {forbidden, http.StatusForbidden, http.StatusForbidden},
		"to read":                 {allowing(on("read"), agent), http.StatusForbidden, http.StatusForbidden},
	} {
		x.lines(t, x.keyID(t), c.lines)
		if code, raw := with(t, x.env, x.bob.key.Key, "POST", "/api/v0/turns", `{"session":"`+s+`","command":"ls"}`); code != c.command || code == http.StatusForbidden && !strings.Contains(raw, `"action":"runShell"`) {
			t.Errorf("shared %s, a command: %d %s, want %d", name, code, raw, c.command)
		}
		if code, raw := with(t, x.env, x.bob.key.Key, "POST", "/api/v0/turns", `{"session":"`+s+`","prompt":"more"}`); code != c.turn {
			t.Errorf("shared %s, a turn: %d %s, want %d", name, code, raw, c.turn)
		}
	}
	// In its own a key runs one with no line on it.
	if code, raw := with(t, x.env, x.bob.key.Key, "POST", "/api/v0/turns", `{"session":"`+x.bob.session+`","command":"ls"}`); code != http.StatusAccepted {
		t.Errorf("in its own: %d %s", code, raw)
	}
}

// An automation that was removed is not there, whatever was shared of it.
func TestARemovedAutomationIsNotThere(t *testing.T) {
	t.Parallel()
	x := newSightEnv(t)
	x.added(t, token, gapScan, nil)
	x.lines(t, x.keyID(t), allowing(policy.Rule{Action: "read", On: "Automation::gap_scan"}))
	act := func() (int, string) {
		return with(t, x.env, x.bob.key.Key, "POST", "/api/v0/automations/gap_scan/runs", `{}`)
	}
	if code, raw := act(); code != http.StatusForbidden {
		t.Errorf("while it is there: %d %s", code, raw)
	}
	if code, raw := with(t, x.env, token, "DELETE", "/api/v0/automations/gap_scan", ""); code != http.StatusNoContent {
		t.Fatalf("%d %s", code, raw)
	}
	_, none := with(t, x.env, x.bob.key.Key, "POST", "/api/v0/automations/nobody/runs", `{}`)
	if code, raw := act(); code != http.StatusNotFound || raw != none {
		t.Errorf("once it is removed: %d %s", code, raw)
	}
}
