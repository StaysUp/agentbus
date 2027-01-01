package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/staysup/agentbus/harness"
	"github.com/staysup/agentbus/jobs"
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

// GET /api/v0/harnesses answers at once on a machine that has not reported its
// tools yet, and says so: the machine is in not_reported, and a tool no machine
// has found reads checking, not missing. Once the report lands, the list holds
// it and neither is said (#1007). The clock is held still, so a wait for the
// report would never end.
func TestHarnessesListAnswersBeforeTheFirstReport(t *testing.T) {
	t.Parallel()
	e := newJobsEnv(t)
	r := e.req(t, "POST", "/api/v0/runner/register", strings.NewReader(`{"name":"mac","capacity":2,"protocol":26,"capabilities":{"os":"darwin","arch":"arm64","machine":"con_fedcba9876543210"}}`))
	r.Header.Set("Authorization", "Bearer "+enrollTok)
	var mac jobs.Enrolled
	if resp, raw := do(t, r); resp.StatusCode != http.StatusCreated || json.Unmarshal([]byte(raw), &mac) != nil {
		t.Fatalf("register: %d %s", resp.StatusCode, raw)
	}
	held := time.Now()
	e.api.cfg.Now = func() time.Time { return held }
	list := func() (HarnessList, string) {
		t.Helper()
		resp, raw := do(t, e.req(t, "GET", "/api/v0/harnesses", nil))
		var l HarnessList
		if resp.StatusCode != http.StatusOK || json.Unmarshal([]byte(raw), &l) != nil {
			t.Fatalf("%d %s", resp.StatusCode, raw)
		}
		return l, raw
	}

	l, raw := list()
	if len(l.NotReported) != 1 || l.NotReported[0].Runner != "con_fedcba9876543210" || l.NotReported[0].Name != "mac" {
		t.Fatalf("not_reported before the report: %s", raw)
	}
	for _, h := range l.Harnesses {
		if h.Found || len(h.Runners) != 0 || h.Checking == h.Disabled {
			t.Errorf("%s before the report: found %v, %d runners, checking %v (disabled %v)", h.Name, h.Found, len(h.Runners), h.Checking, h.Disabled)
		}
	}

	hb := e.req(t, "POST", "/api/v0/runner/heartbeat", strings.NewReader(`{"capacity":2,"protocol":26,"generation":1,"probed":true,"capabilities":{"os":"darwin","arch":"arm64","machine":"con_fedcba9876543210",`+
		`"clis":[{"name":"claude","installed":true,"version":"2.1.319","login":"yes"}]}}`))
	hb.Header.Set("Authorization", "Bearer "+mac.Token)
	if resp, raw := do(t, hb); resp.StatusCode != http.StatusOK {
		t.Fatalf("report: %d %s", resp.StatusCode, raw)
	}
	l, raw = list()
	if len(l.NotReported) != 0 || !strings.Contains(raw, `"not_reported":[]`) || strings.Contains(raw, `"checking"`) {
		t.Fatalf("after the report: %s", raw)
	}
	for _, h := range l.Harnesses {
		if h.Found != (h.Name == "claude") {
			t.Errorf("%s after the report: found %v", h.Name, h.Found)
		}
	}
}
