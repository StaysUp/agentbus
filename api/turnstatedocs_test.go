package api

import (
	"encoding/json"
	"net/http"
	"sort"
	"strings"
	"testing"

	"github.com/staysup/agentbus/queue"
)

// A field that gives a turn's state "as GET /api/v0/turns/{id}" gives it
// lists every state that route can give. /diff and /record listed all but
// submitted, which they give for a turn no runner has started.
func TestOpenAPITurnStateFieldsNameEveryState(t *testing.T) {
	t.Parallel()
	states := []string{queue.TurnSubmitted, queue.TurnWorking, queue.TurnWaitingForApproval,
		queue.TurnCompleted, queue.TurnFailed, queue.TurnCanceled}
	doc := loadSpec(t)
	names := make([]string, 0, len(doc.Components.Schemas))
	for name := range doc.Components.Schemas {
		names = append(names, name)
	}
	sort.Strings(names)
	n := 0
	for _, name := range names {
		s := doc.Components.Schemas[name].Value
		if s == nil {
			continue
		}
		f := s.Properties["state"]
		if f == nil || f.Value == nil || !strings.Contains(f.Value.Description, "GET /api/v0/turns/{id}") {
			continue
		}
		n++
		for _, st := range states {
			if !strings.Contains(f.Value.Description, st) {
				t.Errorf("%s.state does not name %s: %q", name, st, f.Value.Description)
			}
		}
	}
	if n == 0 {
		t.Fatal("no state field described as GET /api/v0/turns/{id} gives it")
	}
}

// /diff and /record give submitted for a turn no runner has started, as
// GET /api/v0/turns/{id} does.
func TestDiffAndRecordSaySubmitted(t *testing.T) {
	t.Parallel()
	e := newJobsEnv(t)
	e.q.ReadAppliedWith(e.store.Applied) // as the server wires it
	ref, machine := e.folderRef(t, t.TempDir())
	if _, err := e.q.RegisterRunner(queue.DefaultTeam, "studio mac", nil, queue.HashToken(queue.NewID("tok_")),
		&queue.Capabilities{Wall: &queue.WallReport{Engine: "srt", Levels: []string{queue.WallCopy}}, Connector: machine}); err != nil {
		t.Fatal(err)
	}
	sess := e.makeSession(t, e.makeWorkspace(t, ref, machine, true))
	resp, raw := do(t, e.req(t, "POST", "/api/v0/turns", strings.NewReader(
		`{"session":"`+sess+`","agent":"claude","prompt":"first"}`)))
	var st Started
	if resp.StatusCode != http.StatusAccepted || json.Unmarshal([]byte(raw), &st) != nil || st.Turn == "" {
		t.Fatalf("POST /api/v0/turns: %d %s", resp.StatusCode, raw)
	}
	for _, route := range []string{"diff", "record"} {
		resp, raw := do(t, e.req(t, "GET", "/api/v0/turns/"+st.Turn+"/"+route, nil))
		var got struct{ State string }
		if resp.StatusCode != http.StatusOK || json.Unmarshal([]byte(raw), &got) != nil || got.State != queue.TurnSubmitted {
			t.Errorf("GET /%s: %d %s, want state %s", route, resp.StatusCode, raw, queue.TurnSubmitted)
		}
	}
}
