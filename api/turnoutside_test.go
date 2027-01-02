package api

import (
	"testing"

	"github.com/staysup/agentbus/event"
)

// A turn's tools summary shows a call's mark whether its tool.outside is stored
// before its tool.requested or after, and on no other call: a tool id can repeat in
// another reply of the turn.
func TestToolsSummarySaysOutside(t *testing.T) {
	e := newEnv(t)
	for i, ev := range []event.Event{
		{Kind: event.ToolOutside, Exchange: "x-1", ToolID: "before", ToolName: "Write"},
		{Kind: event.ToolRequested, Exchange: "x-1", ToolID: "before", ToolName: "Write"},
		{Kind: event.ToolRequested, Exchange: "x-1", ToolID: "after", ToolName: "Write"},
		{Kind: event.ToolRequested, Exchange: "x-1", ToolID: "none", ToolName: "Write"},
		{Kind: event.ToolRequested, Exchange: "x-2", ToolID: "after", ToolName: "Write"},
		{Kind: event.ToolOutside, Exchange: "x-1", ToolID: "after", ToolName: "Write"},
	} {
		ev.ID, ev.Session, ev.Turn = "e"+string(rune('0'+i)), "s1", "t1"
		if _, _, err := e.store.Append(ev); err != nil {
			t.Fatal(err)
		}
	}
	act, err := e.api.buildActivity("t1", "s1")
	if err != nil {
		t.Fatal(err)
	}
	var got []bool
	for _, c := range act.Tools {
		got = append(got, c.Outside)
	}
	if len(got) != 4 || !got[0] || !got[1] || got[2] || got[3] {
		t.Errorf("outside of each call: %v, want true true false false", got)
	}
}
