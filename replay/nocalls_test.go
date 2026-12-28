package replay

import (
	"strings"
	"testing"

	"github.com/staysup/agentbus/store"
)

const answeredNote = "The message above was a command the agent's harness answered itself, without the model."

// builtIn adds a turn Claude Code answered itself: it ended normally with no
// model call, and its harness said so.
func (f *fakeSource) builtIn(id, prompt, from string) {
	f.addTurn(id, prompt, from)
	f.setEnd(id, store.TurnEnd{Closed: true, ExitCode: intp(0), NoModelCalls: true})
}

// A built-in command, such as /cost, keeps the session's whole history: the
// turn after it gets every earlier message, then the command and a note.
func TestBuiltInCommandKeepsHistory(t *testing.T) {
	src, r := twoTurns(t)
	delete(src.turns, "t2")
	src.order = src.order[1:]
	src.setEnd("t1", store.TurnEnd{Closed: true, ExitCode: intp(0)})
	m1 := mustElements(t, field([]byte(t1Last), "messages"))
	src.builtIn("t2", "/cost", "t1")

	plan, m3 := replayTurn(t, src, r, "t3", "go on", okReply, "end_turn", 200)
	src.setEnd("t3", store.TurnEnd{Closed: true, ExitCode: intp(0)})
	if plan.Turn != "t2" || plan.Failed != "" {
		t.Fatalf("plan %+v, want t2 and no failure", plan)
	}
	checkPrefix(t, "t3 after t1", m1, m3, len(m1))
	n := len(m1)
	if got := stripped(t, m3[n]); got != t1Reply {
		t.Errorf("t1's reply %s", got)
	}
	if got := string(m3[n+1]); got != `{"role":"user","content":"/cost"}` {
		t.Errorf("the command %s", got)
	}
	if got := stripped(t, m3[n+2]); !strings.Contains(got, answeredNote) {
		t.Errorf("note %s", got)
	}
	_, m4 := replayTurn(t, src, r, "t4", "more", okReply, "end_turn", 200)
	checkPrefix(t, "t4 after t3", m3, m4, len(m3))
}

// As a session's first turn, and twice in a row, it still leaves a history.
func TestBuiltInCommandFirst(t *testing.T) {
	src := newSource()
	src.builtIn("t1", "/help", "")
	src.builtIn("t2", "/cost", "t1")
	plan, m := replayTurn(t, src, New(src), "t3", "hi", okReply, "end_turn", 200)
	if plan.Turn != "t2" || plan.Failed != "" {
		t.Fatalf("plan %+v", plan)
	}
	if all := strings.Join(msgText(m), "\n"); strings.Count(all, answeredNote) != 2 || !strings.Contains(all, "/help") {
		t.Errorf("history %s", all)
	}
}

// After a turn that failed, the next model turn is still told of that turn.
func TestBuiltInCommandAfterFailedTurn(t *testing.T) {
	src, r := twoTurns(t)
	delete(src.turns, "t2")
	src.order = src.order[1:]
	src.setEnd("t1", store.TurnEnd{Closed: true, ExitCode: intp(0)})
	src.addTurn("t2", "fix the parser", "t1")
	src.setEnd("t2", store.TurnEnd{Closed: true, ExitCode: intp(1)})
	src.builtIn("t3", "/cost", "t2")
	h, err := r.history("s", "t3", false)
	if err != nil || !strings.HasPrefix(h.failed, "it was not acted on") || h.failedTurn != "t2" {
		t.Fatalf("history %+v, err %v: want t2 as the failed turn", h, err)
	}
}
