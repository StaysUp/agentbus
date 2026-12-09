package api

import (
	"encoding/json"
	"net/http"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/workspace"
)

// A turn's files say what truncated means once, the same in the diff as in
// turn.changed, and the number they name is the cap the code keeps
// (0.5.1 F1 P3s, evt_899557aacfd814fe).
func TestTurnFilesTruncatedSaysWhy(t *testing.T) {
	doc := func(v any, field string) string {
		f, _ := reflect.TypeOf(v).FieldByName(field)
		return f.Tag.Get("doc")
	}
	diff, changed := doc(TurnChangesPage{}, "Truncated"), doc(event.TurnChanges{}, "Truncated")
	if !strings.Contains(diff, "past "+strconv.Itoa(workspace.MaxChanges)+",") || !strings.Contains(diff, "count misses some too") {
		t.Errorf("TurnChangesPage.truncated: %s", diff)
	}
	if strings.TrimPrefix(diff, "changes") != strings.TrimPrefix(changed, "files") {
		t.Errorf("the changes route and turn.changed differ:\n%s\n%s", diff, changed)
	}
	if c := doc(TurnChangesPage{}, "Count"); c != doc(event.TurnChanges{}, "Count") || strings.HasPrefix(c, "Every") {
		t.Errorf("count: %s", c)
	}
}

// The gateway stores a call's tool.refused before its tool.requested: the
// diff still names the rule on that call, and its command.
func TestTurnDiffKeepsARefusalStoredFirst(t *testing.T) {
	e := newEnv(t)
	now := time.Now().UTC()
	for _, ev := range []event.Event{
		{ID: "evt_1", Kind: event.TurnStarted, Time: now, Session: "s1", Turn: "t_1", Text: "push it", Harness: "claude"},
		{ID: "evt_2", Kind: event.ToolRefused, Time: now, Session: "s1", Turn: "t_1", Vendor: "anthropic", ToolID: "toolu_1",
			ToolName: "Bash", ToolInput: json.RawMessage(`{"command":"git push"}`), Rule: "git push"},
		{ID: "evt_3", Kind: event.ToolRequested, Time: now, Session: "s1", Turn: "t_1", Vendor: "anthropic", ToolID: "toolu_1",
			ToolName: "Bash", ToolInput: json.RawMessage(`{"command":"git push"}`)},
	} {
		if _, _, err := e.store.Append(ev); err != nil {
			t.Fatal(err)
		}
	}
	// The diff summarises: one tool call counted, no list embedded.
	resp, body := do(t, e.req(t, "GET", "/api/v0/turns/t_1/diff", nil))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("%d %s", resp.StatusCode, body)
	}
	var d TurnDiff
	if err := json.Unmarshal([]byte(body), &d); err != nil {
		t.Fatal(err)
	}
	if d.Tools.Count != 1 || d.Files != nil || d.Apply.State != "none" {
		t.Fatalf("diff: %s", body)
	}
	// The tool calls route holds the call, its refusal and its command.
	resp, body = do(t, e.req(t, "GET", "/api/v0/turns/t_1/tools", nil))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("tools: %d %s", resp.StatusCode, body)
	}
	var tp TurnToolsPage
	if err := json.Unmarshal([]byte(body), &tp); err != nil {
		t.Fatal(err)
	}
	if tp.Count != 1 || len(tp.Calls) != 1 || tp.Calls[0].RefusedRule != "git push" ||
		len(tp.Calls[0].Commands) != 1 || tp.Calls[0].Commands[0] != "git push" || tp.NextBefore != nil {
		t.Fatalf("tools: %s", body)
	}
}

// A call recorded before #94 holds cost_usd 0 beside cost_complete false. The
// calls list reads it unknown, as the turn's own sum does, while a complete $0
// and an incomplete lower bound keep their number.
func TestTurnCallsOldUnknownCostReadsAbsent(t *testing.T) {
	e := newEnv(t)
	now := time.Now().UTC()
	zero, part, yes, no := 0.0, 0.25, true, false
	evs := []event.Event{{ID: "evt_0", Kind: event.TurnStarted, Time: now, Session: "s1", Turn: "t_1", Text: "go", Harness: "claude"}}
	for i, c := range []struct {
		usd      *float64
		complete *bool
	}{{&zero, &no}, {&zero, &yes}, {&part, &no}, {&zero, nil}} {
		x := "x-" + strconv.Itoa(i)
		evs = append(evs,
			event.Event{ID: "evt_q" + x, Kind: event.ModelRequested, Time: now, Session: "s1", Turn: "t_1", Exchange: x, Model: "m"},
			event.Event{ID: "evt_r" + x, Kind: event.ModelResponded, Time: now, Session: "s1", Turn: "t_1", Exchange: x, Status: 200,
				CostUSD: c.usd, CostComplete: c.complete})
	}
	for _, ev := range evs {
		if _, _, err := e.store.Append(ev); err != nil {
			t.Fatal(err)
		}
	}
	resp, body := do(t, e.req(t, "GET", "/api/v0/turns/t_1/calls", nil))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("%d %s", resp.StatusCode, body)
	}
	var p TurnCallsPage
	if err := json.Unmarshal([]byte(body), &p); err != nil {
		t.Fatal(err)
	}
	if len(p.Calls) != 4 {
		t.Fatalf("calls: %s", body)
	}
	show := func(f *float64) string {
		if f == nil {
			return "absent"
		}
		return strconv.FormatFloat(*f, 'f', -1, 64)
	}
	for i, want := range []string{"absent", "0", "0.25", "absent"} {
		if got := show(p.Calls[i].CostUSD); got != want {
			t.Errorf("call %d: cost_usd %s, want %s", i, got, want)
		}
	}
}

// Null cost_usd means nothing has a known cost above $0, not that no call has
// one: an incomplete sum of calls that each cost $0 is null too (#94 review).
func TestCostNullDocSaysAboveZero(t *testing.T) {
	f, _ := reflect.TypeOf(CallsSummary{}).FieldByName("CostUSD")
	if d := f.Tag.Get("doc"); !strings.Contains(d, "known cost above $0") || strings.Contains(d, "none of its calls") {
		t.Errorf("CallsSummary.cost_usd: %s", d)
	}
	f, _ = reflect.TypeOf(ModelCall{}).FieldByName("CostUSD")
	if d := f.Tag.Get("doc"); !strings.Contains(d, "Absent when it is unknown") {
		t.Errorf("ModelCall.cost_usd: %s", d)
	}
}

// A turn's /changes and /record routes both preserve symlink kind and target
// fields from turn.changed (#317).
func TestTurnChangesAndRecordKeepLinkFields(t *testing.T) {
	e := newJobsEnv(t)
	const con = "con_aaaaaaaaaaaaaaaa"
	r, err := e.q.RegisterRunner(queue.DefaultTeam, "r", nil, queue.HashToken(queue.NewID("tok_")), &queue.Capabilities{Wall: &queue.WallReport{Engine: "srt", Levels: []string{queue.WallCopy}}, Connector: con})
	if err != nil {
		t.Fatal(err)
	}
	j, _, err := e.q.Create(queue.DefaultTeam, queue.KindTurn, "", queue.Spec{Harness: "claude", FolderRef: "fld_0123456789abcdef",
		Machine: con, Isolate: true, Prompt: "link"}, queue.Links{})
	if err != nil {
		t.Fatal(err)
	}
	tj, at, ok, _, err := e.q.Take(r.ID, 30*time.Second, queue.LaneInteractive)
	if err != nil || !ok {
		t.Fatalf("take: ok=%v err=%v", ok, err)
	}
	if _, _, err := e.q.Start(r.ID, at.ID, at.Number, 30*time.Second); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	for _, ev := range []event.Event{
		{ID: "evt_s", Kind: event.TurnStarted, Time: now, Session: j.Session, Turn: j.Turn, Text: "link", Harness: "claude"},
		{ID: "evt_tc_1", Kind: event.TurnChanged, Time: now.Add(time.Second), Session: j.Session, Turn: j.Turn, Changes: &event.TurnChanges{
			Isolated: true, From: "base", To: j.Turn, Count: 1,
			Files: []event.ChangedFile{{
				Path: "retarget", Change: "modified", DiffLeftOut: true,
				Kind: "link", OldKind: "link", LinkTarget: "new-target", OldLinkTarget: "old-target",
			}},
		}},
	} {
		if _, _, err := e.store.Append(ev); err != nil {
			t.Fatal(err)
		}
	}
	res, err := json.Marshal(queue.Result{
		Session:      j.Session,
		ChangesEvent: "evt_tc_1",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.q.End(r.ID, at.ID, at.Number, queue.Finish{Status: queue.Finished, Result: res}); err != nil {
		t.Fatal(err)
	}
	var cp TurnChangesPage
	if code := getJSON(t, e, "/api/v0/turns/"+tj.Turn+"/changes", &cp); code != http.StatusOK {
		t.Fatalf("changes: %d", code)
	}
	if len(cp.Changes) != 1 || cp.Changes[0].Kind != "link" || cp.Changes[0].OldKind != "link" ||
		cp.Changes[0].LinkTarget != "new-target" || cp.Changes[0].OldLinkTarget != "old-target" {
		t.Fatalf("/changes lost link fields: %+v", cp.Changes)
	}
	var rec TurnRecord
	if code := getJSON(t, e, "/api/v0/turns/"+tj.Turn+"/record", &rec); code != http.StatusOK {
		t.Fatalf("record: %d", code)
	}
	if len(rec.Files) != 1 || rec.Files[0].Kind != "link" || rec.Files[0].OldKind != "link" ||
		rec.Files[0].LinkTarget != "new-target" || rec.Files[0].OldLinkTarget != "old-target" {
		t.Fatalf("/record lost link fields: %+v", rec.Files)
	}
}
