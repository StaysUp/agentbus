package replay

import (
	"errors"
	"strings"
	"testing"

	"github.com/staysup/agentbus/body"
	"github.com/staysup/agentbus/store"
)

// unbuiltWhy is what the history's note says of a reply the gateway could
// not rebuild, for a turn whose agent exited 0.
const unbuiltWhy = "its last reply could not be read back, so that reply is left out"

// basePlan reads the session's plan, which must recover turn with unbuiltWhy:
// never ErrPending, which refused every later turn of the session for good.
func basePlan(t *testing.T, r *Replayer, turn string) Plan {
	t.Helper()
	plan, err := r.Base("s")
	if errors.Is(err, ErrPending) {
		t.Fatalf("base %v: an unbuilt reply was read as not stored yet", err)
	}
	if err != nil || plan.Turn != turn || plan.Failed != unbuiltWhy {
		t.Fatalf("plan %+v %v, want %s failed with %q", plan, err, turn, unbuiltWhy)
	}
	return plan
}

// Claude: a stream whose tool input is not JSON (stop tool_use) reads whole
// (status 200, a stop, no error), but its reply cannot be rebuilt, so the
// gateway keeps body.Unbuilt. The turn is recovered with a note, and the next
// turn's history has the request without the reply.
func TestUnbuiltReplyClaude(t *testing.T) {
	src := newSource()
	src.addTurn("t1", "remember the word kiwi", "")
	src.addCall(t, "t1", "x-1", t1Last, string(body.Unbuilt), "tool_use")
	src.setEnd("t1", store.TurnEnd{Closed: true, ExitCode: intp(0)})
	r := New(src)
	basePlan(t, r, "t1")

	src.addTurn("t2", "which word?", "t1")
	rw := r.Rewrite("s", "t2", []byte(t2First("which word?")))
	if rw.Refuse != nil || rw.Body == nil {
		t.Fatalf("t2 not spliced: %+v", rw.Events)
	}
	ms := mustElements(t, field(rw.Body, "messages"))
	// turn 1's request, the note, then turn 2's prompt and its system
	// message.
	note := ms[len(ms)-3]
	if role(note) != "assistant" || !strings.Contains(stripped(t, note), "The turn above did not finish: "+unbuiltWhy+".") {
		t.Errorf("note %s", note)
	}
	if countIn(ms, "null") != 0 {
		t.Errorf("the Unbuilt marker reached the history: %s", msgText(ms))
	}
}

// Codex: the same for a Responses reply the gateway could not rebuild.
func TestUnbuiltReplyCodex(t *testing.T) {
	src := newSource()
	src.addTurn("t1", p1, "")
	src.addCodexCall(t, "t1", "x1", t1Req(), completedCall, string(body.Unbuilt))
	src.setEnd("t1", store.TurnEnd{Closed: true, ExitCode: intp(0)})
	basePlan(t, NewCodex(src), "t1")
}

// OpenCode (Chat Completions): the same.
func TestUnbuiltReplyChatCompletions(t *testing.T) {
	src := newSource()
	src.addTurn("t1", chatP1, "")
	src.addChatCall(t, "t1", "x1", chatReq("glm", chatSysMsg(chatSys), chatUser(chatP1)), chatStop, string(body.Unbuilt))
	src.setEnd("t1", store.TurnEnd{Closed: true, ExitCode: intp(0)})
	basePlan(t, NewChatCompletions(src), "t1")
}

// A reply not stored at all is still pending: it may be on its way (a
// runner's bodies can land after the turn's end).
func TestReplyNotStoredStillPending(t *testing.T) {
	src := newSource()
	src.addTurn("t1", "remember the word kiwi", "")
	src.addCall(t, "t1", "x-1", t1Last, "", "end_turn")
	src.setEnd("t1", store.TurnEnd{Closed: true, ExitCode: intp(0)})
	if _, err := New(src).Base("s"); !errors.Is(err, ErrPending) {
		t.Fatalf("err %v, want ErrPending", err)
	}
}

// Codex compacted its context, then the main thread's last reply could not
// be rebuilt: the turn still continues, the marker stays out of the history,
// and the compaction's note says that reply was left out (CodeRabbit, #350
// on 5a868c3: the note said only that the last call did not finish).
func TestUnbuiltReplyAfterACompaction(t *testing.T) {
	src := newSource()
	src.addTurn("t1", p1, "")
	call := `{"type":"function_call","id":"fc_1","call_id":"call_1","name":"shell","arguments":"{\"command\":\"ls\"}"}`
	r := NewCodex(src)
	src.through(t, r, "t1", "x0", t1Req(), func(b string) { src.addCodexCall(t, "t1", "x0", b, completedCall, items(call)) })
	compacted := codexReq(thread1, append(context("a", "read-only"), prompt("a", p1),
		`{"type":"compaction","encrypted_content":"Q09NUA=="}`)...)
	src.through(t, r, "t1", "x1", compacted, func(b string) { src.addCodexCall(t, "t1", "x1", b, completedCall, string(body.Unbuilt)) })
	src.setEnd("t1", store.TurnEnd{Closed: true, ExitCode: intp(0)})
	src.addTurn("t2", p2, "t1")
	rw := r.Rewrite("s", "t2", []byte(codexReq(thread2, append(context("b", "read-only"), prompt("b", p2))...)))
	if rw.Body == nil {
		t.Fatalf("not spliced: %+v", rw.Events)
	}
	in := strings.Join(inputOf(t, rw.Body), "\n")
	if !strings.Contains(in, "compacted its context") || !strings.Contains(in, unbuiltWhy) {
		t.Errorf("the compaction's note does not say the reply was left out:\n%s", in)
	}
}
