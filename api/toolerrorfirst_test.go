package api

import (
	"testing"

	"github.com/staysup/agentbus/event"
)

// A runner sends a file tool's tool.requested itself, so control can store the
// call's result before it: the tool's error is kept for it, whichever comes first.
func TestToolErrorStoredBeforeItsCall(t *testing.T) {
	e := newEnv(t)
	yes := true
	for _, ev := range []event.Event{{ID: "e1", Kind: event.ToolCompleted, Session: "s1", Turn: "t1", ToolID: "c1", ToolError: &yes},
		{ID: "e2", Kind: event.ToolRequested, Session: "s1", Turn: "t1", ToolID: "c1", ToolName: "Write"}} {
		if _, _, err := e.store.Append(ev); err != nil {
			t.Fatal(err)
		}
	}
	act, err := e.api.buildActivity("t1", "s1")
	if err != nil {
		t.Fatal(err)
	}
	if len(act.Tools) != 1 || act.Tools[0].Error == nil || !*act.Tools[0].Error {
		t.Errorf("the call: %+v, want one with its error", act.Tools)
	}
}
