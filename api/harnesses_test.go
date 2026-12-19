package api

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/staysup/agentbus/harness"
)

// GET /api/v0/harnesses lists, for each harness, what it turns off on every
// turn, from the registry as data: a list on every harness, empty when it
// turns nothing off, agy's saying it cannot, and codex's apps and plugins
// among codex's.
func TestHarnessesListAlwaysOff(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	resp, raw := do(t, e.req(t, "GET", "/api/v0/harnesses", nil))
	if resp.StatusCode != 200 {
		t.Fatalf("%d %s", resp.StatusCode, raw)
	}
	var shape struct {
		Harnesses []map[string]json.RawMessage `json:"harnesses"`
	}
	if err := json.Unmarshal([]byte(raw), &shape); err != nil {
		t.Fatal(err)
	}
	for _, h := range shape.Harnesses {
		if _, ok := h["always_off"]; !ok || string(h["always_off"]) == "null" {
			t.Errorf("%s: always_off missing or null", h["name"])
		}
	}
	// The shape the cockpit's Agents tab reads: what, why, can.
	if !strings.Contains(raw, `"always_off":[{"what":"subagents","why":"`) || !strings.Contains(raw, `"can":false`) {
		t.Errorf("always_off is not shaped {what, why, can}: %s", raw)
	}
	var l HarnessList
	if err := json.Unmarshal([]byte(raw), &l); err != nil {
		t.Fatal(err)
	}
	got := map[string][]AlwaysOff{}
	for _, h := range l.Harnesses {
		got[h.Name] = h.AlwaysOff
	}
	for _, h := range harness.All() {
		info := h.Info()
		if len(got[info.Name]) != len(info.AlwaysOff) {
			t.Errorf("%s: always_off %+v, want the registry's %+v", info.Name, got[info.Name], info.AlwaysOff)
			continue
		}
		for i, o := range info.AlwaysOff {
			if g := got[info.Name][i]; g.What != o.Name || g.Can != o.Kept || g.Why != o.Note {
				t.Errorf("%s: always_off[%d] %+v, want %+v", info.Name, i, g, o)
			}
		}
	}
	if a := got["agy"]; len(a) != 1 || a[0].What != "subagents" || a[0].Can || a[0].Why != harness.AgySubagentsUnkept {
		t.Errorf("agy: %+v, want subagents it cannot keep", a)
	}
	apps := false
	for _, o := range got["codex"] {
		apps = apps || (o.What == "ChatGPT apps and plugins" && o.Can)
	}
	if !apps {
		t.Errorf("codex: %+v, want its ChatGPT apps and plugins", got["codex"])
	}
	for _, n := range []string{"claude", "codex", "opencode"} {
		if a := got[n]; len(a) == 0 || a[0].What != "subagents" || !a[0].Can {
			t.Errorf("%s: %+v, want its own subagents off", n, a)
		}
	}
	if len(got["shell"]) != 0 {
		t.Errorf("shell: %+v, want nothing", got["shell"])
	}
}

// GET /api/v0/harnesses answers every access's models as an array, never
// null and never missing: a screen reads it as one. The cockpit's agent form
// indexes into it, and a null one blanked its page when it opened the local
// provider's empty list (2026-12-17). An access with no models to offer
// answers [].
func TestHarnessesListModelsAreArrays(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	resp, raw := do(t, e.req(t, "GET", "/api/v0/harnesses", nil))
	if resp.StatusCode != 200 {
		t.Fatalf("%d %s", resp.StatusCode, raw)
	}
	var shape struct {
		Harnesses []map[string]json.RawMessage `json:"harnesses"`
	}
	if err := json.Unmarshal([]byte(raw), &shape); err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, h := range shape.Harnesses {
		rawAccess, ok := h["access"]
		if !ok {
			t.Errorf("%s: no access", h["name"])
			continue
		}
		var access []map[string]json.RawMessage
		if err := json.Unmarshal(rawAccess, &access); err != nil {
			t.Fatal(err)
		}
		for _, a := range access {
			n++
			models, ok := a["models"]
			if !ok {
				t.Errorf("%s %s: no models", h["name"], a["kind"])
				continue
			}
			if len(models) == 0 || models[0] != '[' {
				t.Errorf("%s %s: models is %s, want an array", h["name"], a["kind"], models)
			}
		}
	}
	if n == 0 {
		t.Fatal("no access checked")
	}
}

// GET /api/v0/harnesses says which harness, and which access, uses the
// tool's own login, from the registry's access lists: OpenCode runs on a key
// and the shell reaches no model, so neither has a login to sign in to
// (#303). It says the shell is no harness an agent is saved on (#303, #190).
func TestHarnessesListLoginAndForAgents(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	resp, raw := do(t, e.req(t, "GET", "/api/v0/harnesses", nil))
	if resp.StatusCode != 200 {
		t.Fatalf("%d %s", resp.StatusCode, raw)
	}
	// Both fields are always sent: false is an answer, not a field left out.
	if strings.Count(raw, `"uses_login":`) < 2*len(harness.All()) || strings.Count(raw, `"for_agents":`) != len(harness.All()) {
		t.Fatalf("uses_login or for_agents left out: %s", raw)
	}
	var l HarnessList
	if err := json.Unmarshal([]byte(raw), &l); err != nil {
		t.Fatal(err)
	}
	type want struct{ login, agents bool }
	wants := map[string]want{"claude": {true, true}, "codex": {true, true}, "agy": {true, true},
		"opencode": {false, true}, "shell": {false, false}}
	for _, h := range l.Harnesses {
		w, ok := wants[h.Name]
		if !ok {
			t.Errorf("%s: not expected", h.Name)
			continue
		}
		if h.UsesLogin != w.login || h.ForAgents != w.agents {
			t.Errorf("%s: uses_login %v for_agents %v, want %+v", h.Name, h.UsesLogin, h.ForAgents, w)
		}
		for _, a := range h.Access {
			if a.UsesLogin != (a.Kind == harness.Subscription && !a.Disabled) {
				t.Errorf("%s %s: uses_login %v", h.Name, a.Kind, a.UsesLogin)
			}
		}
	}
}
