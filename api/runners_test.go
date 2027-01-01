package api

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/jobs"
	"github.com/staysup/agentbus/queue"
)

// GET /api/v0/runners lists each runner for a person, one per machine: its
// machine, role, labels, harnesses and whether it is online. A connector of
// a build before 0.5 is listed only while no runner reports its machine,
// and none can register now. It never holds a token, and only the main
// token reads it.
func TestListRunners(t *testing.T) {
	t.Parallel()
	e := newJobsEnv(t)
	register := func(body string) (int, string) {
		t.Helper()
		r := e.req(t, "POST", "/api/v0/runner/register", strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer "+enrollTok)
		resp, raw := do(t, r)
		return resp.StatusCode, raw
	}
	const machine, gone = "con_0123456789abcdef", "con_fedcba9876543210"
	code, raw := register(`{"name":"mac","capacity":4,"labels":["gpu"],"protocol":26,"capabilities":{"os":"darwin","arch":"arm64","machine":"` + machine + `"}}`)
	var run jobs.Enrolled
	if code != http.StatusCreated || json.Unmarshal([]byte(raw), &run) != nil || run.Token == "" {
		t.Fatalf("register: %d %s", code, raw)
	}
	// Its report comes on a heartbeat, once it has probed its CLIs.
	r0 := e.req(t, "POST", "/api/v0/runner/heartbeat", strings.NewReader(`{"capacity":4,"protocol":26,"generation":1,"probed":true,"capabilities":{"os":"darwin","arch":"arm64","machine":"`+machine+`",`+
		`"inventory":{"turns":{"total":4},"folder_jobs":{"total":4},"cpus":8},`+
		`"wall":{"engine":"srt","levels":["copy","sandbox"]},`+
		`"clis":[{"name":"claude","installed":true,"version":"2.1.319","login":"yes"},{"name":"codex","installed":false}]}}`))
	r0.Header.Set("Authorization", "Bearer "+run.Token)
	if resp, raw := do(t, r0); resp.StatusCode != http.StatusOK {
		t.Fatalf("report: %d %s", resp.StatusCode, raw)
	}
	// The token added one runner; a new one is not spent, and the role is
	// refused on its body.
	e.api.cfg.Jobs.NewEnrollToken(enrollTok)
	if code, raw := register(`{"name":"mac","capacity":1,"protocol":26,"capabilities":{"role":"connector","machine":"` + machine + `"}}`); code != http.StatusBadRequest ||
		!strings.Contains(raw, "agentbus connector was retired") {
		t.Fatalf("a connector registered: %d %s", code, raw)
	}
	// Connectors a 0.4 control enrolled: one on the runner's machine, one on
	// a machine with no runner yet.
	for _, c := range []string{machine, gone} {
		if _, err := e.q.RegisterRunner(queue.DefaultTeam, "old", nil, queue.HashToken(queue.NewID("tok_")),
			&queue.Capabilities{Role: queue.RoleConnector, Machine: c}); err != nil {
			t.Fatal(err)
		}
	}

	resp, raw := do(t, e.req(t, "GET", "/api/v0/runners", nil))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/v0/runners: %d %s", resp.StatusCode, raw)
	}
	noToken(t, resp, raw)
	for _, tok := range []string{run.Token, enrollTok} {
		if strings.Contains(raw, tok) {
			t.Fatalf("a token in the answer: %s", raw)
		}
	}
	var list RunnerList
	if err := json.Unmarshal([]byte(raw), &list); err != nil || len(list.Runners) != 2 {
		t.Fatalf("answer %s, %v; want the runner and the connector of a machine with no runner", raw, err)
	}
	// Control's record, beside the machines: its size and the free disk.
	if rec := list.Record; rec == nil || rec.DataFolder == "" || rec.FileBytes <= 0 || rec.UsedBytes <= 0 || rec.FreeDiskBytes <= 0 || rec.MeasuredSince == nil {
		t.Errorf("the record's size: %+v", rec)
	}
	var r, c RunnerInfo
	for _, rn := range list.Runners {
		if rn.ID == machine {
			r = rn
		} else {
			c = rn
		}
	}
	if strings.Contains(raw, run.Runner.ID) {
		t.Errorf("the runner's sign-in id %s is in the answer: %s", run.Runner.ID, raw)
	}
	if r.Name != "mac" || r.Role != "runner" || r.Machine != machine || !r.Online || r.Capacity != 4 || len(r.Labels) != 1 || r.Labels[0] != "gpu" ||
		r.OS != "darwin" || r.Arch != "arm64" || r.LastSeen.IsZero() || r.Enrolled.IsZero() {
		t.Errorf("runner %+v", r)
	}
	if len(r.Harnesses) != 2 || r.Harnesses[0].Name != "claude" || !r.Harnesses[0].Found || r.Harnesses[0].Version != "2.1.319" ||
		r.Harnesses[0].SignedIn == nil || !*r.Harnesses[0].SignedIn || r.Harnesses[0].Login != "yes" || r.Harnesses[0].Since == nil || r.Harnesses[0].Reason != "" ||
		r.Harnesses[1].Name != "codex" || r.Harnesses[1].Found || r.Harnesses[1].Login != "unknown" || r.Harnesses[1].Reason != queue.ReasonNotInstalled || r.Harnesses[1].SignedIn != nil {
		t.Errorf("runner harnesses %+v", r.Harnesses)
	}
	want := []string{"ARCH_ARM64", "CLI_CLAUDE", "CLI_CLAUDE_LOGGED_IN", "OS_DARWIN", "WALL_COPY", "WALL_SANDBOX"}
	// Its turns at once is the default its runner reported (4), never the
	// capacity its beat sent, and never worked out by control.
	if r.CapacitySet || r.Delegated.AtOnce != 4 {
		t.Errorf("runner turns at once: set %v, delegated %+v, want its default 4", r.CapacitySet, r.Delegated)
	}
	if r.ReportedAt == nil || r.Inventory == nil || r.Inventory.Turns.Total != 4 || r.Inventory.CPUs != 8 || r.Inventory.FolderJobs.Total != 4 || !slices.Equal(r.Traits, want) || r.OlderProtocol != 0 {
		t.Errorf("runner report: reported %v inventory %+v traits %v older %d", r.ReportedAt, r.Inventory, r.Traits, r.OlderProtocol)
	}
	if c.Role != "connector" || c.Machine != gone || c.Labels == nil || c.Harnesses == nil || len(c.Harnesses) != 0 {
		t.Errorf("connector %+v, want role connector of the machine with no runner, with empty lists", c)
	}

	// A minute and more without a word: offline, still listed.
	later := time.Now().Add(2 * time.Minute)
	e.api.cfg.Now = func() time.Time { return later }
	_, raw = do(t, e.req(t, "GET", "/api/v0/runners", nil))
	if err := json.Unmarshal([]byte(raw), &list); err != nil || len(list.Runners) != 2 || list.Runners[0].Online || list.Runners[1].Online {
		t.Errorf("two minutes on: %s, want both listed offline", raw)
	}

	r2 := e.req(t, "GET", "/api/v0/runners", nil)
	r2.Header.Set("Authorization", "Bearer "+turnsTok)
	if resp, raw := do(t, r2); resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("with the turns token: %d %s, want 401", resp.StatusCode, raw)
	}
	r3 := e.req(t, "GET", "/api/v0/runners", nil)
	r3.Header.Set("Authorization", "Bearer "+run.Token)
	if resp, raw := do(t, r3); resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("with a runner's token: %d %s, want 401", resp.StatusCode, raw)
	}
}

// No machine waits: one that asks with no code is told to bring one and is listed
// nowhere, pending is there and empty, as a cockpit of 0.8.0 reads it, and the
// routes that approved and refused are gone. A machine that joined is listed at
// once. One of a build before 0.6.5 reports the retired wall: control takes it and
// lists nothing of it. Only the main token removes one.
func TestNoMachineWaits(t *testing.T) {
	t.Parallel()
	e := newJobsEnv(t)
	post := func(path, body, tok string) (int, string) {
		t.Helper()
		var r *http.Request
		if body == "" {
			r = e.req(t, "POST", path, nil)
		} else {
			r = e.req(t, "POST", path, strings.NewReader(body))
		}
		if tok != "" {
			r.Header.Set("Authorization", "Bearer "+tok)
		}
		resp, raw := do(t, r)
		return resp.StatusCode, raw
	}
	list := func() (l RunnerList, raw string) {
		t.Helper()
		resp, raw := do(t, e.req(t, "GET", "/api/v0/runners", nil))
		if resp.StatusCode != 200 || json.Unmarshal([]byte(raw), &l) != nil || !strings.Contains(raw, `"pending":[]`) {
			t.Fatalf("list: %d %s", resp.StatusCode, raw)
		}
		return l, raw
	}
	if code, _, raw := joinWith(t, e, "", "con_00000000000000aa"); code != http.StatusBadRequest || !strings.Contains(raw, "Add machine") {
		t.Fatalf("a join with no code: %d %s", code, raw)
	}
	if l, _ := list(); len(l.Runners) != 0 {
		t.Fatalf("a machine that did not join is listed: %+v", l.Runners)
	}
	for _, path := range []string{"/api/v0/runners/pending/lgn_0000000000000000/approve", "/api/v0/runners/pending/lgn_0000000000000000/refuse"} {
		if code, _ := post(path, `{"code":"BBBB-CCCC"}`, ""); code != http.StatusNotFound {
			t.Errorf("%s: %d, want 404", path, code)
		}
	}
	// What join of 0.8.0 sends, and the answer it takes for another release.
	old := e.req(t, "POST", "/api/v0/runner/login", strings.NewReader(`{"name":"vm","protocol":28,"capabilities":{"machine":"con_00000000000000aa"}}`))
	old.Header.Del("Authorization")
	old.Header.Set("Content-Type", "application/json")
	if resp, raw := do(t, old); resp.StatusCode != http.StatusNotFound {
		t.Errorf("join of 0.8.0: %d %s, want 404", resp.StatusCode, raw)
	}

	const machine = "con_00000000000000aa"
	code, in, raw := joinWith(t, e, joinCodeAs(t, e, token, ""), machine)
	if code != http.StatusCreated {
		t.Fatalf("join: %d %s", code, raw)
	}
	hb := e.req(t, "POST", "/api/v0/runner/heartbeat", strings.NewReader(`{"protocol":26,"generation":1,"probed":true,"capabilities":{"os":"linux","arch":"arm64","machine":"`+machine+`",`+
		`"sandbox":{"can":false,"why":"AppArmor refuses user namespaces"}}}`))
	hb.Header.Set("Authorization", "Bearer "+in.Token)
	if resp, raw := do(t, hb); resp.StatusCode != http.StatusOK {
		t.Fatalf("report: %d %s", resp.StatusCode, raw)
	}
	rn := RunnerInfo{ID: machine}
	if l, raw := list(); len(l.Runners) != 1 || l.Runners[0].ID != rn.ID || l.Runners[0].Name != "box" || l.Runners[0].OS != "linux" || strings.Contains(raw, "sandbox") || strings.Contains(raw, in.Token) {
		t.Fatalf("after: %s", raw)
	}

	// Remove: main token only, and an online runner is refused.
	remove := "/api/v0/runners/" + rn.ID + "/remove"
	if code, _ := post(remove, "", turnsTok); code != http.StatusUnauthorized {
		t.Fatalf("turns token removes: %d", code)
	}
	if code, raw := post(remove, "", ""); code != http.StatusConflict || !strings.Contains(raw, "online") {
		t.Fatalf("remove online: %d %s", code, raw)
	}
	if code, _ := post("/api/v0/runners/run_0000000000000000/remove", "", ""); code != http.StatusNotFound {
		t.Fatalf("remove none: %d", code)
	}
}

// A machine's turns at once is set on its row by the main token, 1 to 64, or
// returned to its default with null; the list shows it at once, and a beat
// does not change it. A turn token, or a body out of range, is refused.
func TestSetTurnsAtOnce(t *testing.T) {
	t.Parallel()
	e := newJobsEnv(t)
	const machine = "con_00000000000000bb"
	rn, err := e.q.RegisterRunner(queue.DefaultTeam, "mac", nil, queue.HashToken(queue.NewID("tok_")),
		&queue.Capabilities{OS: "darwin", Machine: machine, Inventory: &queue.Inventory{Turns: queue.Class{Total: 3}, FolderJobs: queue.Class{Total: 4}, CPUs: 6}})
	if err != nil {
		t.Fatal(err)
	}
	put := func(body, tok string) (int, string) {
		t.Helper()
		r := e.req(t, "PUT", "/api/v0/runners/"+machine+"/turns-at-once", strings.NewReader(body))
		if tok != "" {
			r.Header.Set("Authorization", "Bearer "+tok)
		}
		resp, raw := do(t, r)
		return resp.StatusCode, raw
	}
	listed := func() RunnerInfo {
		t.Helper()
		_, raw := do(t, e.req(t, "GET", "/api/v0/runners", nil))
		var list RunnerList
		if err := json.Unmarshal([]byte(raw), &list); err != nil || len(list.Runners) != 1 {
			t.Fatalf("list %s %v", raw, err)
		}
		return list.Runners[0]
	}
	if r := listed(); r.Capacity != 3 || r.CapacitySet || r.Delegated.AtOnce != 3 || r.Inventory.Turns.Total != 3 {
		t.Fatalf("before: %+v, want the reported default 3", r)
	}
	code, raw := put(`{"turns_at_once":5}`, "")
	var got RunnerInfo
	if code != 200 || json.Unmarshal([]byte(raw), &got) != nil || got.Capacity != 5 || !got.CapacitySet {
		t.Fatalf("set 5: %d %s", code, raw)
	}
	// The inventory stays the runner's report: its default, beside the value set.
	if r := listed(); r.Capacity != 5 || !r.CapacitySet || r.Delegated.AtOnce != 5 || r.Inventory.Turns.Total != 3 {
		t.Fatalf("listed after set: %+v", r)
	}
	if _, err := e.q.RunnerBeat(rn.ID, queue.Beat{}); err != nil {
		t.Fatal(err)
	}
	if r := listed(); r.Capacity != 5 {
		t.Fatalf("after a beat: %d, want 5", r.Capacity)
	}
	for _, bad := range []string{`{"turns_at_once":0}`, `{"turns_at_once":65}`, `{"turns_at_once":"4"}`, `{"turns_at_once":2.5}`, `{}`, `{"turns_at_once":4,"x":1}`, `[]`} {
		if code, raw := put(bad, ""); code != 400 {
			t.Errorf("%s: %d %s, want 400", bad, code, raw)
		}
	}
	if code, raw := put(`{"turns_at_once":4}`, turnsTok); code != http.StatusUnauthorized {
		t.Errorf("with the turns token: %d %s, want 401", code, raw)
	}
	if code, _ := put(`{"turns_at_once":null}`, ""); code != 200 {
		t.Fatalf("null: %d", code)
	}
	if r := listed(); r.Capacity != 3 || r.CapacitySet {
		t.Fatalf("after null: %+v, want the default 3", r)
	}
	r := e.req(t, "PUT", "/api/v0/runners/run_0000000000000000/turns-at-once", strings.NewReader(`{"turns_at_once":4}`))
	if resp, raw := do(t, r); resp.StatusCode != 404 {
		t.Errorf("no such runner: %d %s", resp.StatusCode, raw)
	}
}

// A label set through the API is on the machine's row, beside its runner's
// -labels, stays across a beat, and each set and removal is recorded with who
// did it. Only a key that may set permissions sets one.
func TestMachineLabels(t *testing.T) {
	t.Parallel()
	e := newJobsEnv(t)
	const machine = "con_00000000000000cc"
	rn, err := e.q.RegisterRunner(queue.DefaultTeam, "box", []string{"agentbus"}, queue.HashToken(queue.NewID("tok_")), &queue.Capabilities{Machine: machine})
	if err != nil {
		t.Fatal(err)
	}
	installer := makeKeyAs(t, e, token, "installer")
	giveMachine(t, e, machine, installer.ID)
	reader := func() string {
		code, raw := with(t, e, token, "POST", "/api/v0/keys", `{"name":"reader","policy":{"allow":[{"action":"read"}]}}`)
		var m MadeKey
		if code != http.StatusCreated || json.Unmarshal([]byte(raw), &m) != nil {
			t.Fatalf("make the reader: %d %s", code, raw)
		}
		return m.Key
	}()
	path := "/api/v0/runners/" + machine + "/labels/"
	row := func(raw string) RunnerInfo {
		t.Helper()
		var v RunnerInfo
		if err := json.Unmarshal([]byte(raw), &v); err != nil {
			t.Fatalf("%s: %v", raw, err)
		}
		return v
	}
	code, raw := with(t, e, installer.Key, "PUT", path+"claude@2.1.358", "")
	if v := row(raw); code != 200 || !slices.Equal(v.Labels, []string{"agentbus", "claude@2.1.358"}) || !slices.Equal(v.LabelsSet, []string{"claude@2.1.358"}) {
		t.Fatalf("set: %d %s", code, raw)
	}
	if code, raw := with(t, e, installer.Key, "PUT", path+"claude@2.1.358", ""); code != 200 {
		t.Fatalf("set again: %d %s", code, raw)
	}
	if _, err := e.q.RunnerBeat(rn.ID, queue.Beat{Labels: []string{"gpu"}}); err != nil {
		t.Fatal(err)
	}
	_, raw = with(t, e, reader, "GET", "/api/v0/runners/"+machine, "")
	if v := row(raw); !slices.Equal(v.Labels, []string{"claude@2.1.358", "gpu"}) || !slices.Equal(v.LabelsSet, []string{"claude@2.1.358"}) {
		t.Fatalf("after a beat: %s", raw)
	}
	for _, c := range []struct {
		method, label, key string
		want               int
		says               string
	}{
		{"PUT", "claude@", token, 400, "a label is a name"},
		{"PUT", strings.Repeat("a", 130), token, 400, "a label is a name"},
		{"PUT", "claude@.1", token, 400, "a version, 1 to 64 of A-Z, a-z, 0-9 and . + -, starting with a letter or digit"},
		{"DELETE", "claude@", token, 400, "a label is a name"},
		{"PUT", "gpu", reader, 403, ""},
		{"DELETE", "claude@2.1.358", reader, 403, ""},
		{"DELETE", "gpu", token, 404, "-labels"},
		{"DELETE", "nothing", token, 404, "no label of that name"},
	} {
		if code, raw := with(t, e, c.key, c.method, path+c.label, ""); code != c.want || !strings.Contains(raw, c.says) {
			t.Errorf("%s %s: %d %s, want %d saying %q", c.method, c.label, code, raw, c.want, c.says)
		}
	}
	if code, raw := with(t, e, token, "PUT", "/api/v0/runners/con_00000000000000dd/labels/gpu", ""); code != 404 {
		t.Errorf("no such machine: %d %s", code, raw)
	}
	code, raw = with(t, e, installer.Key, "DELETE", path+"claude@2.1.358", "")
	if v := row(raw); code != 200 || !slices.Equal(v.Labels, []string{"gpu"}) || len(v.LabelsSet) != 0 {
		t.Fatalf("remove: %d %s", code, raw)
	}
	if _, err := jobs.RecordDue(e.q, e.store, nil); err != nil {
		t.Fatal(err)
	}
	for _, kind := range []event.Kind{event.RunnerLabelSet, event.RunnerLabelRemoved} {
		evs := recorded(t, e, kind)
		if len(evs) != 1 {
			t.Fatalf("%d %s, want 1", len(evs), kind)
		}
		if ev := evs[0]; ev.Runner != machine || ev.Label != "claude@2.1.358" || ev.By == nil || ev.By.Kind != event.ByPerson || ev.By.KeyID != installer.ID || ev.By.KeyName != "installer" {
			t.Errorf("%s: %+v by %+v", kind, ev, ev.By)
		}
	}
}
