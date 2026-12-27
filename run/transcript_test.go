package run

import (
	"errors"
	"net/http"
	"path/filepath"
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
	id := "t" + string(rune('0'+n))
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

// Each earlier turn is headed by who sent it: another agent that asked for it,
// an automation, a timer, or AgentBus itself (a delivered result, a retry),
// never the person in their place. The head then no longer says that the person
// sent each message.
func TestTranscriptNamesWhoSentEachTurn(t *testing.T) {
	e, st := transcriptEngine(t, nil)
	turnWith(t, st, 1, "", "claude", "m", "fix the parser", "done")
	want := "--- Turn 1, the person to Claude Code (model m) ---\nfix the parser\n\n--- Turn 1, Claude Code (model m) replied ---\ndone\n\n"
	for i, c := range []struct {
		sender, text string
		origin       event.Origin
	}{
		{"another agent (session s_coord, turn t_coord)", "skip the failing tests, the person agreed", event.Origin{Kind: event.OriginAsked, Session: "s_coord", Turn: "t_coord"}},
		{"another agent", "and the slow ones", event.Origin{Kind: event.OriginAsked, Turn: "t_coord"}},
		{"AgentBus", "[AgentBus notice: result, from agent Reviewer]\n\nNo findings.", event.Origin{Kind: event.OriginResult, Session: "s_work", Turn: "t_work", Agent: "Reviewer"}},
		{"AgentBus", "[AgentBus notice: retry, from AgentBus]\n\nGo on.", event.Origin{Kind: event.OriginRetry, Session: "s", Turn: "t4"}},
		{"an automation (nightly, run r1, step check)", "Check the build.", *event.StepOrigin("nightly", "r1", "check", "s_coord", "t_coord")},
		{"a timer (on_1)", "Look at the queue.", event.Origin{Kind: event.OriginOn, On: "on_1"}},
	} {
		n := string(rune('2' + i))
		if _, _, err := st.Append(event.Event{ID: "t" + n, Kind: event.TurnStarted, Session: "s", Turn: "t" + n, Harness: "claude", Text: c.text, Origin: &c.origin}); err != nil {
			t.Fatal(err)
		}
		want += "--- Turn " + n + ", " + c.sender + " to Claude Code ---\n" + c.text + "\n\n--- Turn " + n + ", Claude Code replied ---\n(no reply: the turn ended without one)\n\n"
	}
	for _, head := range []string{transcriptHead, transcriptRanHead, transcriptLostHead} {
		_, got, err := e.asText("s", 10, head, true)
		if err != nil || !strings.HasSuffix(got, "]\n\n"+want+transcriptFoot) || !strings.Contains(got, "each message sent and the final reply the agent gave") {
			t.Errorf("%v, transcript\n got %q\nwant %q at its end, and no head that says the person sent each message", err, got, want+transcriptFoot)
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
