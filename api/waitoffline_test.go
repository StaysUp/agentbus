package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/staysup/agentbus/packages/packagestest"
)

// A turn that one machine alone may run says so while that machine is not connected, an
// agent's turn and a shell command alike: that the machine joined and never ran, or that
// it ran and went away, and what to run there. A key that may not list machines reads no
// name and no address. Once the machine is back nothing is said, and a removed one is not
// this case: its turns have ended.
func TestATurnSaysItsMachineIsOffline(t *testing.T) {
	t.Parallel()
	var skew atomic.Int64
	now := func() time.Time { return time.Now().Add(time.Duration(skew.Load())) }
	e := newJobsEnvAt(t, now)
	e.api.cfg.Now = now
	withAgents(t, e)
	_, in, raw := joinWith(t, e, joinCodeAs(t, e, token, ""), newBox)
	if in.Token == "" {
		t.Fatalf("join: %s", raw)
	}
	plain := keyWith(t, e, token, "plain", `"policy":{"forbid":[{"action":"listRunners"}]}`).Key
	if code, raw := with(t, e, plain, "POST", "/api/v0/agents", packagestest.Agent(`{"name":"Mine","harness":"claude","access":"subscription","mode":"direct"}`)); code != http.StatusCreated {
		t.Fatalf("save an agent: %d %s", code, raw)
	}
	ask := func(body string) Started {
		t.Helper()
		code, raw := with(t, e, plain, "POST", "/api/v0/turns", `{`+body+`}`)
		var st Started
		if code != http.StatusAccepted || json.Unmarshal([]byte(raw), &st) != nil || st.Turn == "" {
			t.Fatalf("ask %s: %d %s", body, code, raw)
		}
		return st
	}
	agents := ask(`"agent":"Mine","prompt":"hi","scratch":"own","on":"` + newBox + `"`)
	turns := map[string]string{"an agent's turn": agents.Turn, "a command": ask(`"session":"` + agents.Session + `","command":"ls"`).Turn}
	anywhere := ask(`"agent":"Mine","prompt":"anywhere"`)
	says := func(when, reason, named, unnamed string) {
		t.Helper()
		for what, turn := range turns {
			for tok, want := range map[string]string{token: named, plain: unnamed} {
				got, why := waitsOf(t, e, tok, turn)
				if got != reason || why != want && (want == "" || !strings.HasPrefix(why, want)) {
					t.Errorf("%s, %s, named %t: %q %q, want %q %q", when, what, tok == token, got, why, reason, want)
				}
				if tok == plain && (strings.Contains(why, "box") || strings.Contains(why, newBox)) {
					t.Errorf("%s, %s: a machine is named to who may not list them: %q", when, what, why)
				}
			}
		}
		if got, why := waitsOf(t, e, token, anywhere.Turn); got != "" {
			t.Errorf("%s, a turn any machine may run: %q %q", when, got, why)
		}
	}
	says("joined, never ran", "machine_offline", "box has joined, but its runner is not running. ", "A machine has joined, but its runner is not running. ")
	if !beats(t, e, in.Token) {
		t.Fatal("its token is refused")
	}
	says("running", "", "", "")
	skew.Store(int64(2 * time.Minute))
	says("gone", "machine_offline", "box was connected and went away", "The machine that must run this was connected and went away. ")
	if !beats(t, e, in.Token) {
		t.Fatal("its token is refused")
	}
	says("back", "", "", "")
	skew.Store(int64(4 * time.Minute))
	if code, raw := with(t, e, token, "POST", "/api/v0/runners/"+newBox+"/remove", ""); code != http.StatusNoContent {
		t.Fatalf("remove: %d %s", code, raw)
	}
	says("removed", "", "", "")
}

// What its agent needs comes first: a machine that is off and lacks it is not one to start.
func TestUnmetNeedsComeBeforeAnOfflineMachine(t *testing.T) {
	t.Parallel()
	e := newJobsEnv(t)
	withAgents(t, e)
	servePackage(t, e, "1", `{"runner":[{"name":"claude","version":">=2","how":"Update it."}]}`)
	ag := saveAgent(t, e, "POST", "/api/v0/agents", `{"from":{"package":"test_role"}}`)
	machineWith(t, e.q, "box", newBox, "linux", "claude 2")
	code, raw := with(t, e, token, "POST", "/api/v0/turns", `{"agent":"`+string(ag.ID)+`","prompt":"hi","scratch":"own","on":"box"}`)
	var st Started
	if code != http.StatusAccepted || json.Unmarshal([]byte(raw), &st) != nil {
		t.Fatalf("%d %s", code, raw)
	}
	onJobs(t, e, `UPDATE runners SET created = ?1 - 1, seen = ?1`, time.Now().Add(-time.Hour).UnixNano())
	if got, why := waitsOf(t, e, token, st.Turn); got != "machine_offline" || !strings.HasPrefix(why, "box was connected") {
		t.Errorf("a machine that has all it needs, and is off: %q %q", got, why)
	}
	onJobs(t, e, `UPDATE runners SET caps = replace(caps, '"version":"2"', '"version":"1"')`)
	if got, why := waitsOf(t, e, token, st.Turn); got != "needs_unmet" {
		t.Errorf("one that lacks it, and is off: %q %q", got, why)
	}
}
