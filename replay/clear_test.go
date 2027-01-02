package replay

import (
	"errors"
	"strings"
	"testing"

	"github.com/staysup/agentbus/store"
)

// In Claude Code own replay, a standalone /clear that exited cleanly with no
// model calls clears the session's history: the next turn starts fresh
// (Plan.Cleared), and a no-model command turn after /clear replays only that
// command without the cleared turns before it (#1051).
func TestClaudeClearStartsFreshInOwnReplay(t *testing.T) {
	t.Parallel()
	src := newSource()
	src.addTurn("t1", "remember the word kiwi", "")
	src.addCall(t, "t1", "x-1", t1Last, t1Reply, "end_turn")
	src.setEnd("t1", store.TurnEnd{Closed: true, ExitCode: intp(0)})
	src.addTurn("t2", "/clear", "t1")
	src.setEnd("t2", store.TurnEnd{Closed: true, ExitCode: intp(0)})

	r := New(src)
	plan, err := r.Base("s")
	if err != nil || !plan.Cleared || plan.Turn != "" || plan.Failed != "" {
		t.Fatalf("after /clear: plan %+v err %v, want Cleared", plan, err)
	}

	// A shell command after /clear carries only that command, not t1.
	src.addRan("t_sh", "go test ./...", "all green\n")
	plan, msgs := replayTurn(t, src, r, "t3", "what ran?", okReply, "end_turn", 200)
	if plan.Turn != "t_sh" || plan.Cleared || plan.Failed != "" {
		t.Fatalf("after /clear + shell: plan %+v, want Turn=t_sh", plan)
	}
	for _, m := range msgs {
		if strings.Contains(string(m), "kiwi") {
			t.Fatalf("replayed cleared turn t1 after /clear: %s", m)
		}
	}
	if len(msgs) != 4 || !strings.Contains(blockText(t, msgs[0]), "all green") || !strings.HasPrefix(blockText(t, msgs[1]), notePrefix) || !hasPrompt(msgs[2:], "what ran?") {
		t.Fatalf("after /clear + shell: want [ran, note, system/prompt], got %d messages", len(msgs))
	}
}

// A /clear that failed, carried text ahead of it, or ran on a non-slash format
// (codex, opencode) does not clear the session's history.
func TestNonClearingClearDoesNotDropHistory(t *testing.T) {
	t.Parallel()
	t.Run("failed /clear keeps t1", func(t *testing.T) {
		src := newSource()
		src.addTurn("t1", "remember the word kiwi", "")
		src.addCall(t, "t1", "x-1", t1Last, t1Reply, "end_turn")
		src.setEnd("t1", store.TurnEnd{Closed: true, ExitCode: intp(0)})
		src.addTurn("t2", "/clear", "t1")
		src.setEnd("t2", store.TurnEnd{Closed: true, ExitCode: intp(1)})

		plan, err := New(src).Base("s")
		if err != nil || plan.Cleared || plan.Turn != "t2" || plan.Failed == "" {
			t.Fatalf("failed /clear: plan %+v err %v, want Turn=t2 Failed", plan, err)
		}
	})
	t.Run("prefixed /clear is unusable when no call stored", func(t *testing.T) {
		src := newSource()
		src.addTurn("t1", "remember the word kiwi", "")
		src.addCall(t, "t1", "x-1", t1Last, t1Reply, "end_turn")
		src.setEnd("t1", store.TurnEnd{Closed: true, ExitCode: intp(0)})
		src.addTurn("t2", "[AgentBus: rules]\n\n/clear", "t1")
		ft := src.turns["t2"]
		ft.context = len("[AgentBus: rules]\n\n")
		src.turns["t2"] = ft
		src.setEnd("t2", store.TurnEnd{Closed: true, ExitCode: intp(0)})

		_, err := New(src).Base("s")
		if !errors.Is(err, ErrUnusable) {
			t.Fatalf("prefixed /clear: err %v, want ErrUnusable", err)
		}
	})
	t.Run("codex /clear is not treated as clear", func(t *testing.T) {
		src, _ := codexTwoTurns(t)
		delete(src.turns, "t2")
		src.order = src.order[1:]
		src.addTurn("t2", "/clear", "t1")
		src.setEnd("t2", store.TurnEnd{Closed: true, ExitCode: intp(0)})

		_, err := NewCodex(src).Base("s")
		if !errors.Is(err, ErrUnusable) {
			t.Fatalf("codex /clear: err %v, want ErrUnusable", err)
		}
	})
	t.Run("opencode /clear is not treated as clear", func(t *testing.T) {
		src, _ := chatTwoTurns(t)
		delete(src.turns, "t2")
		src.order = src.order[1:]
		src.addTurn("t2", "/clear", "t1")
		src.setEnd("t2", store.TurnEnd{Closed: true, ExitCode: intp(0)})

		_, err := NewChatCompletions(src).Base("s")
		if !errors.Is(err, ErrUnusable) {
			t.Fatalf("opencode /clear: err %v, want ErrUnusable", err)
		}
	})
}
