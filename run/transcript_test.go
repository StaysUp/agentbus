package run

import (
	"errors"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/ids"
	"github.com/staysup/agentbus/store"
)

func transcriptEngine(t *testing.T, names map[string]string) (*Engine, *store.Store) {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "events.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	e, err := New(Config{TurnTempRoot: testTurnTempRoot(t), TurnTempOwner: "test", Store: st, AgentName: func(id string) string { return names[id] }})
	if err != nil {
		t.Fatal(err)
	}
	return e, st
}

func turnWith(t *testing.T, st *store.Store, n int, agentID, agent, model, prompt, reply string) {
	t.Helper()
	id := "t" + strconv.Itoa(n)
	evs := []event.Event{{ID: id + "a", Kind: event.TurnStarted, Session: "s", Turn: id, Text: prompt, Harness: agent, AgentID: ids.AgentID(agentID)}}
	if model != "" {
		evs = append(evs, event.Event{ID: id + "b", Kind: event.ModelRequested, Session: "s", Turn: id, Exchange: "x-" + id, Model: model},
			event.Event{ID: id + "c", Kind: event.ModelResponded, Session: "s", Turn: id, Exchange: "x-" + id, Status: 200, Text: reply})
	}
	for _, e := range evs {
		if _, _, err := st.Append(e); err != nil {
			t.Fatal(err)
		}
	}
}

// The transcript names each turn's agent by its saved name and model, or by
// its harness, gives the person's words and the final reply, oldest first,
// says when a turn had no reply, and sits between a head and a foot that
// say what it is: a switch of agent, or a history that cannot be rebuilt.
func TestTranscript(t *testing.T) {
	e, st := transcriptEngine(t, map[string]string{"a_1": "Claude Code · haiku"})
	turnWith(t, st, 1, "a_1", "claude", "claude-haiku", "remember OSPREY-9", "OK")
	turnWith(t, st, 2, "", "codex", "gpt-x", "which word?", "OSPREY-9")
	turnWith(t, st, 3, "a_gone", "claude", "", "stopped early", "")
	turns, err := st.Transcript("s")
	if err != nil {
		t.Fatal(err)
	}
	for _, head := range []string{transcriptHead, transcriptLostHead} {
		got := e.transcript(turns, 10, head)
		want := head +
			"--- Turn 1, the person to Claude Code · haiku (model claude-haiku) ---\nremember OSPREY-9\n\n" +
			"--- Turn 1, Claude Code · haiku (model claude-haiku) replied ---\nOK\n\n" +
			"--- Turn 2, the person to Codex (model gpt-x) ---\nwhich word?\n\n" +
			"--- Turn 2, Codex (model gpt-x) replied ---\nOSPREY-9\n\n" +
			"--- Turn 3, the person to Claude Code ---\nstopped early\n\n" +
			"--- Turn 3, Claude Code replied ---\n(no reply: the turn ended without one)\n\n" +
			transcriptFoot
		if got != want {
			t.Errorf("transcript\n got %q\nwant %q", got, want)
		}
	}
}

// Past its budget the transcript keeps the newest turns and says how many
// it left out; a long reply is cut and marked; and a prompt near MaxPrompt
// leaves no room, so there is no transcript.
func TestTranscriptBudget(t *testing.T) {
	e, st := transcriptEngine(t, nil)
	big := strings.Repeat("r", transcriptReplyMax+100)
	for i := 1; i <= 9; i++ {
		turnWith(t, st, i, "", "claude", "m", "q"+string(rune('0'+i)), big)
	}
	turns, err := st.Transcript("s")
	if err != nil {
		t.Fatal(err)
	}
	for _, head := range []string{transcriptHead, transcriptLostHead} {
		got := e.transcript(turns, 10, head)
		if len(got) > TranscriptMax {
			t.Errorf("%d bytes, over %d", len(got), TranscriptMax)
		}
		if !strings.Contains(got, "--- Turn 9, the person") || strings.Contains(got, "--- Turn 1, the person") ||
			!strings.Contains(got, " earlier turns are left out: they do not fit.]") || !strings.Contains(got, " [… cut]") {
			t.Errorf("transcript kept the wrong turns or marks:\n%.600s", got)
		}
		if got := e.transcript(turns, MaxPrompt-100, head); got != "" {
			t.Errorf("a prompt near MaxPrompt still got %d bytes of transcript", len(got))
		}
	}
}

// A turn whose history is lost is told so even when no earlier turn fits
// beside its prompt, and its continuity says transcript, so its record gets
// history.missing too. With no room for that notice, the turn does not start.
// A turn whose history is whole gets nothing in that case, as before.
// (Codex review, 2026-12-14, P1: a prompt near MaxPrompt dropped both.)
func TestAsTextLostAlwaysSaid(t *testing.T) {
	e, st := transcriptEngine(t, nil)
	turnWith(t, st, 1, "", "claude", "m", "q1", strings.Repeat("r", 4000))
	head := lostHead("t1", "its call was refused")
	near := MaxPrompt - 1000
	cont, ctx, err := e.asText("s", near, head, true)
	if err != nil || cont != ByTranscript || ctx != head+transcriptNoneFit+transcriptFoot {
		t.Errorf("lost, no turn fits: continuity %q err %v context %q", cont, err, ctx)
	}
	if cont, ctx, err := e.asText("s", near, transcriptHead, false); err != nil || cont != "" || ctx != "" {
		t.Errorf("whole history, no turn fits: continuity %q err %v context %q", cont, err, ctx)
	}
	_, _, err = e.asText("s", MaxPrompt-10, head, true)
	if r, ok := errors.AsType[*Refusal](err); !ok || r.Status != http.StatusRequestEntityTooLarge {
		t.Errorf("lost, no room for the notice: err %v, want a 413 refusal", err)
	}
}

// After /clear on a harness with a verified ClearCommand (Claude Code),
// asText starts after the last turn that cleared the conversation (#1051).
// A /clear that failed, crashed/unsettled, had replay.failed, carried text
// ahead of it, made a main model call (even with empty model), had leading
// whitespace, or ran on a harness without ClearCommand does not clear earlier turns.
func TestTranscriptStartsAfterClear(t *testing.T) {
	t.Parallel()
	appendEv := func(t *testing.T, st *store.Store, ev event.Event) {
		t.Helper()
		if _, _, err := st.Append(ev); err != nil {
			t.Fatal(err)
		}
	}
	endClean := func(t *testing.T, st *store.Store, turn string) {
		t.Helper()
		zero := 0
		appendEv(t, st, event.Event{ID: turn + "e", Kind: event.RunEnded, Session: "s", Turn: turn, ExitCode: &zero})
	}
	t.Run("nothing after clear gives no continuity", func(t *testing.T) {
		e, st := transcriptEngine(t, nil)
		turnWith(t, st, 1, "", "claude", "claude-haiku", "remember PINEAPPLE", "OK")
		turnWith(t, st, 2, "", "claude", "", "/clear", "")
		endClean(t, st, "t2")
		cont, ctx, err := e.asText("s", 10, transcriptRanHead, false)
		if err != nil || cont != "" || ctx != "" {
			t.Fatalf("after /clear: continuity %q err %v context %q, want empty", cont, err, ctx)
		}
	})
	t.Run("only turns after the last clear are included", func(t *testing.T) {
		e, st := transcriptEngine(t, nil)
		turnWith(t, st, 1, "", "claude", "claude-haiku", "remember PINEAPPLE", "OK")
		turnWith(t, st, 2, "", "claude", "", "/clear", "")
		endClean(t, st, "t2")
		turnWith(t, st, 3, "", "claude", "claude-haiku", "remember MANGO", "OK MANGO")
		turnWith(t, st, 4, "", "claude", "", "/clear\n", "")
		endClean(t, st, "t4")
		turnWith(t, st, 5, "", "claude", "claude-haiku", "remember KIWI", "OK KIWI")
		cont, ctx, err := e.asText("s", 10, transcriptRanHead, false)
		if err != nil || cont != ByTranscript {
			t.Fatalf("continuity %q err %v, want %q", cont, err, ByTranscript)
		}
		if strings.Contains(ctx, "PINEAPPLE") || strings.Contains(ctx, "MANGO") || strings.Contains(ctx, "/clear") {
			t.Errorf("transcript kept cleared turns:\n%s", ctx)
		}
		if !strings.Contains(ctx, "remember KIWI") || !strings.Contains(ctx, "OK KIWI") {
			t.Errorf("transcript missed post-clear turn:\n%s", ctx)
		}
		if strings.Contains(ctx, "earlier turns are left out") {
			t.Errorf("transcript counted cleared turns as left out:\n%s", ctx)
		}
	})
	t.Run("non-clearing /clear variants preserve earlier turns", func(t *testing.T) {
		for name, setup := range map[string]func(t *testing.T, st *store.Store){
			"unclosed": func(t *testing.T, st *store.Store) {
				turnWith(t, st, 2, "", "claude", "", "/clear", "")
			},
			"nonzero exit": func(t *testing.T, st *store.Store) {
				turnWith(t, st, 2, "", "claude", "", "/clear", "")
				one := 1
				appendEv(t, st, event.Event{ID: "t2e", Kind: event.RunEnded, Session: "s", Turn: "t2", ExitCode: &one})
			},
			"unsettled crash": func(t *testing.T, st *store.Store) {
				turnWith(t, st, 2, "", "claude", "", "/clear", "")
				appendEv(t, st, event.Event{ID: "t2e", Kind: event.RunEnded, Session: "s", Turn: "t2", Unsettled: true, State: store.TurnFailed})
			},
			"replay failed": func(t *testing.T, st *store.Store) {
				turnWith(t, st, 2, "", "claude", "", "/clear", "")
				appendEv(t, st, event.Event{ID: "t2rf", Kind: event.ReplayFailed, Session: "s", Turn: "t2", Error: "bad"})
				endClean(t, st, "t2")
			},
			"prefixed": func(t *testing.T, st *store.Store) {
				appendEv(t, st, event.Event{ID: "t2a", Kind: event.TurnStarted, Session: "s", Turn: "t2", Text: "/clear", Context: "[AgentBus: rules]\n\n", Harness: "claude"})
				endClean(t, st, "t2")
			},
			"leading whitespace": func(t *testing.T, st *store.Store) {
				turnWith(t, st, 2, "", "claude", "", " /clear", "")
				endClean(t, st, "t2")
			},
			"reached model": func(t *testing.T, st *store.Store) {
				turnWith(t, st, 2, "", "claude", "claude-haiku", "/clear", "I cannot clear")
				endClean(t, st, "t2")
			},
			"main call with empty model": func(t *testing.T, st *store.Store) {
				turnWith(t, st, 2, "", "claude", "", "/clear", "")
				appendEv(t, st, event.Event{ID: "t2q", Kind: event.ModelRequested, Session: "s", Turn: "t2", Exchange: "x-t2"})
				endClean(t, st, "t2")
			},
			"codex harness": func(t *testing.T, st *store.Store) {
				turnWith(t, st, 2, "", "codex", "", "/clear", "")
				endClean(t, st, "t2")
			},
			"agy harness": func(t *testing.T, st *store.Store) {
				turnWith(t, st, 2, "", "agy", "", "/clear", "")
				endClean(t, st, "t2")
			},
			"no-model shell": func(t *testing.T, st *store.Store) {
				appendEv(t, st, event.Event{ID: "t2a", Kind: event.TurnStarted, Session: "s", Turn: "t2", Text: "/clear", Harness: "shell", Continuity: ByNone})
				endClean(t, st, "t2")
			},
		} {
			t.Run(name, func(t *testing.T) {
				e, st := transcriptEngine(t, nil)
				turnWith(t, st, 1, "", "claude", "claude-haiku", "remember PINEAPPLE", "OK")
				setup(t, st)
				cont, ctx, err := e.asText("s", 10, transcriptRanHead, false)
				if err != nil || cont != ByTranscript || !strings.Contains(ctx, "PINEAPPLE") {
					t.Errorf("%s: continuity %q err %v context %q, want PINEAPPLE kept", name, cont, err, ctx)
				}
			})
		}
	})
	t.Run("pre-clear shell turn stays dropped past TranscriptTurns model turns", func(t *testing.T) {
		addShell := func(t *testing.T, st *store.Store, id, line, out string) {
			t.Helper()
			zero := 0
			appendEv(t, st, event.Event{ID: id + "a", Kind: event.TurnStarted, Session: "s", Turn: id, Text: line, Harness: "shell", Continuity: ByNone})
			appendEv(t, st, event.Event{ID: id + "r", Kind: event.RunStarted, Session: "s", Turn: id, Harness: "shell", Continuity: ByNone})
			appendEv(t, st, event.Event{ID: id + "e", Kind: event.RunEnded, Session: "s", Turn: id, ExitCode: &zero, Output: out, OutputBytes: int64(len(out))})
		}
		// Claude /clear before TranscriptTurns model turns drops the earlier shell turn
		// and keeps a shell turn that ran after /clear.
		e, st := transcriptEngine(t, nil)
		addShell(t, st, "sh0", "echo PRE_CLEAR_SHELL", "PRE_CLEAR_SHELL_OUT\n")
		turnWith(t, st, 1, "", "claude", "", "/clear", "")
		endClean(t, st, "t1")
		addShell(t, st, "sh1", "echo POST_CLEAR_SHELL", "POST_CLEAR_SHELL_OUT\n")
		for i := 0; i < store.TranscriptTurns; i++ {
			turnWith(t, st, 10+i, "", "claude", "claude-haiku", "p"+strconv.Itoa(i), "r"+strconv.Itoa(i))
		}
		cont, ctx, err := e.asText("s", 10, transcriptRanHead, false)
		if err != nil || cont != ByTranscript {
			t.Fatalf("continuity %q err %v, want %q", cont, err, ByTranscript)
		}
		if strings.Contains(ctx, "PRE_CLEAR_SHELL") {
			t.Errorf("transcript leaked pre-clear shell turn past %d model turns:\n%s", store.TranscriptTurns, ctx)
		}
		if !strings.Contains(ctx, "POST_CLEAR_SHELL_OUT") || !strings.Contains(ctx, "p"+strconv.Itoa(store.TranscriptTurns-1)) {
			t.Errorf("transcript missed post-clear turns:\n%s", ctx)
		}
		// Codex /clear before TranscriptTurns model turns does not drop the earlier shell turn.
		e2, st2 := transcriptEngine(t, nil)
		addShell(t, st2, "sh0", "echo KEEP_SHELL", "KEEP_SHELL_OUT\n")
		turnWith(t, st2, 1, "", "codex", "", "/clear", "")
		endClean(t, st2, "t1")
		for i := 0; i < store.TranscriptTurns; i++ {
			turnWith(t, st2, 10+i, "", "codex", "gpt-x", "p"+strconv.Itoa(i), "r"+strconv.Itoa(i))
		}
		cont2, ctx2, err := e2.asText("s", 10, transcriptRanHead, false)
		if err != nil || cont2 != ByTranscript || !strings.Contains(ctx2, "KEEP_SHELL_OUT") {
			t.Errorf("codex /clear dropped pre-clear shell turn: continuity %q err %v", cont2, err)
		}
	})
}
