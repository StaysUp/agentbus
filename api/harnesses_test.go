package api

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/staysup/agentbus/harness"
	"github.com/staysup/agentbus/jobs"
	"github.com/staysup/agentbus/queue"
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

// GET /api/v0/harnesses answers at once when an online machine has not reported
// its tools yet, names that machine in not_reported, and marks unprobed tools
// checked=false rather than missing until reporting completes (#1007).
func TestHarnessesAnswersAtOnceBeforeFirstReport(t *testing.T) {
	t.Parallel()
	e := newJobsEnv(t)

	proto := strconv.Itoa(jobs.ProtocolVersion)
	register := func(name, machine string) jobs.Enrolled {
		t.Helper()
		e.api.cfg.Jobs.NewEnrollToken(enrollTok)
		r := e.req(t, "POST", "/api/v0/runner/register", strings.NewReader(
			`{"name":"`+name+`","capacity":1,"protocol":`+proto+`,"capabilities":{"os":"linux","arch":"amd64","machine":"`+machine+`"}}`))
		r.Header.Set("Authorization", "Bearer "+enrollTok)
		resp, raw := do(t, r)
		var out jobs.Enrolled
		if resp.StatusCode != http.StatusCreated || json.Unmarshal([]byte(raw), &out) != nil {
			t.Fatalf("register %s: %d %s", name, resp.StatusCode, raw)
		}
		return out
	}
	report := func(tok, machine, clis string) {
		t.Helper()
		hb := e.req(t, "POST", "/api/v0/runner/heartbeat", strings.NewReader(
			`{"capacity":1,"protocol":`+proto+`,"generation":1,"probed":true,"capabilities":{"os":"linux","arch":"amd64","machine":"`+machine+`","clis":[`+clis+`]}}`))
		hb.Header.Set("Authorization", "Bearer "+tok)
		if resp, raw := do(t, hb); resp.StatusCode != http.StatusOK {
			t.Fatalf("heartbeat %s: %d %s", machine, resp.StatusCode, raw)
		}
	}
	readHarnesses := func() (HarnessList, string, time.Duration) {
		t.Helper()
		start := time.Now()
		resp, raw := do(t, e.req(t, "GET", "/api/v0/harnesses", nil))
		elapsed := time.Since(start)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET /api/v0/harnesses: %d %s", resp.StatusCode, raw)
		}
		var list HarnessList
		if err := json.Unmarshal([]byte(raw), &list); err != nil {
			t.Fatalf("decode harnesses: %v (%s)", err, raw)
		}
		return list, raw, elapsed
	}
	byName := func(list HarnessList, name string) Harness {
		t.Helper()
		for _, h := range list.Harnesses {
			if h.Name == name {
				return h
			}
		}
		t.Fatalf("harness %q not in list", name)
		return Harness{}
	}

	// 0. Before any machine is online: not_reported is empty and every tool
	// reads checked=false (never missing).
	list, raw, elapsed := readHarnesses()
	if elapsed >= time.Second {
		t.Fatalf("GET /api/v0/harnesses waited %v with no machines, want immediate answer", elapsed)
	}
	if !strings.Contains(raw, `"not_reported":[]`) || len(list.NotReported) != 0 {
		t.Fatalf("with no machines, not_reported = %+v: %s", list.NotReported, raw)
	}
	for _, h := range list.Harnesses {
		if h.Found || h.Checked {
			t.Errorf("with no machines %s: found=%v checked=%v, want both false", h.Name, h.Found, h.Checked)
		}
	}

	// 1. One freshly enrolled machine has not reported yet: answer immediately,
	// list it in not_reported, and mark every harness checked=false (not missing).
	const m1 = "con_1111111111111111"
	r1 := register("fresh-box", m1)

	// Older-protocol machines (including one refused at protocol 0) and a
	// legacy connector (none can report) must not keep not_reported stuck.
	old, err := e.q.RegisterRunner(queue.DefaultTeam, "old-box", nil, queue.HashToken(queue.NewID("tok_")),
		&queue.Capabilities{OS: "linux", Arch: "amd64", Machine: "con_9999999999999999"})
	if err != nil {
		t.Fatal(err)
	}
	if err := e.q.RunnerRefused(old.ID, 15); err != nil {
		t.Fatal(err)
	}
	old0, err := e.q.RegisterRunner(queue.DefaultTeam, "old-zero-box", nil, queue.HashToken(queue.NewID("tok_")),
		&queue.Capabilities{OS: "linux", Arch: "amd64", Machine: "con_7777777777777777"})
	if err != nil {
		t.Fatal(err)
	}
	if err := e.q.RunnerRefused(old0.ID, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := e.q.RegisterRunner(queue.DefaultTeam, "old-connector", nil, queue.HashToken(queue.NewID("tok_")),
		&queue.Capabilities{Role: queue.RoleConnector, OS: "linux", Arch: "amd64", Machine: "con_8888888888888888"}); err != nil {
		t.Fatal(err)
	}

	list, raw, elapsed = readHarnesses()
	if elapsed >= time.Second {
		t.Fatalf("GET /api/v0/harnesses waited %v before first report, want immediate answer", elapsed)
	}
	if !strings.Contains(raw, `"checked":false`) {
		t.Fatalf("checked=false left out of JSON: %s", raw)
	}
	if len(list.NotReported) != 1 || list.NotReported[0].Runner != m1 || list.NotReported[0].Name != "fresh-box" {
		t.Fatalf("not_reported = %+v, want [{Runner:%s Name:fresh-box}]", list.NotReported, m1)
	}
	for _, h := range list.Harnesses {
		if h.Found || h.Checked {
			t.Errorf("before first report %s: found=%v checked=%v, want both false", h.Name, h.Found, h.Checked)
		}
	}

	// 2. A second machine reports claude=found, codex=not-found while fresh-box
	// is still probing: claude is already found+checked, but codex stays
	// checked=false because fresh-box has not reported yet.
	const m2 = "con_2222222222222222"
	r2 := register("ready-box", m2)
	report(r2.Token, m2, `{"name":"claude","installed":true,"version":"2.1.319","login":"yes"},{"name":"codex","installed":false}`)

	list, _, elapsed = readHarnesses()
	if elapsed >= time.Second {
		t.Fatalf("GET /api/v0/harnesses waited %v while one machine unreported", elapsed)
	}
	if len(list.NotReported) != 1 || list.NotReported[0].Runner != m1 {
		t.Fatalf("not_reported = %+v, want only %s", list.NotReported, m1)
	}
	if cl := byName(list, "claude"); !cl.Found || !cl.Checked {
		t.Errorf("claude while fresh-box unreported: found=%v checked=%v, want true/true", cl.Found, cl.Checked)
	}
	if cx := byName(list, "codex"); cx.Found || cx.Checked {
		t.Errorf("codex while fresh-box unreported: found=%v checked=%v, want false/false", cx.Found, cx.Checked)
	}

	// 3. fresh-box reports: not_reported empties to [] and codex now reads
	// checked=true, found=false (confirmed missing).
	report(r1.Token, m1, `{"name":"claude","installed":true,"version":"2.1.319","login":"yes"},{"name":"codex","installed":false}`)

	list, raw, _ = readHarnesses()
	if !strings.Contains(raw, `"not_reported":[]`) || len(list.NotReported) != 0 {
		t.Fatalf("after all reported, not_reported = %+v (raw has empty array?): %s", list.NotReported, raw)
	}
	if cl := byName(list, "claude"); !cl.Found || !cl.Checked || len(cl.Runners) != 2 {
		t.Errorf("claude after all reported: %+v", cl)
	}
	if cx := byName(list, "codex"); cx.Found || !cx.Checked || len(cx.Runners) != 2 {
		t.Errorf("codex after all reported: found=%v checked=%v runners=%d, want false/true/2", cx.Found, cx.Checked, len(cx.Runners))
	}
}
