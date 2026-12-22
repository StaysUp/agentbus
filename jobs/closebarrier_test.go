package jobs

import (
	"encoding/json"
	"testing"

	"github.com/staysup/agentbus/ids"
	"github.com/staysup/agentbus/queue"
)

func TestCloseOutcomeIsRecordedOnce(t *testing.T) {
	e := newMigEnv(t)
	ws := ids.WorkspaceID("ws_1111111111111111")
	if _, _, err := e.q.Create(queue.DefaultTeam, queue.KindClose, "", queue.Spec{Workspace: ws, Machine: migCon}, queue.Links{}); err != nil {
		t.Fatal(err)
	}
	j, a := e.take(false)
	for range 2 {
		ended, err := EndAs(e.st, e.q, e.r.ID, a.ID, a.Number, j, queue.Finish{Status: queue.Finished})
		if err != nil {
			t.Fatal(err)
		}
		var result queue.Result
		if json.Unmarshal(ended.Result, &result) != nil || result.ClosedEvent != closedID(j) {
			t.Fatalf("close result: %s", ended.Result)
		}
	}
	if state, err := e.st.Applied(ws); err != nil || state.ClosedAt == nil {
		t.Fatalf("closed state: %+v %v", state, err)
	}
}
