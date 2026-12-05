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
