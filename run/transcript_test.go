package run

import (
	"errors"
	"net/http"
	"path/filepath"
	"slices"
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
	cont, ctx, err := e.asText("s", near, head, true, "")
	if err != nil || cont != ByTranscript || ctx != head+transcriptNoneFit+transcriptFoot {
		t.Errorf("lost, no turn fits: continuity %q err %v context %q", cont, err, ctx)
	}
	if cont, ctx, err := e.asText("s", near, transcriptHead, false, ""); err != nil || cont != "" || ctx != "" {
		t.Errorf("whole history, no turn fits: continuity %q err %v context %q", cont, err, ctx)
	}
	_, _, err = e.asText("s", MaxPrompt-10, head, true, "")
	if r, ok := errors.AsType[*Refusal](err); !ok || r.Status != http.StatusRequestEntityTooLarge {
		t.Errorf("lost, no room for the notice: err %v, want a 413 refusal", err)
	}
}

// Each head tells a turn what became of its copy, in place of its words that
// the earlier turns' files are in the folder, and is unchanged in the same
// copy.
func TestHeadsInANewCopy(t *testing.T) {
	heads := []string{transcriptHead, transcriptRanHead, transcriptLostHead, lostHead("t_1", "its reply was not stored")}
	for _, head := range heads {
		if got := headNow(head, "", []store.TranscriptTurn{{Prompt: "one"}}); got != head {
			t.Errorf("the same copy changes the head: %q", got)
		}
		for _, line := range []string{newCopyLine(false, false), newCopyLine(true, true), copyResetLine} {
			got := headNow(head, line, []store.TranscriptTurn{{Prompt: "one", CopyGone: true}})
			if strings.Count(got, line) != 1 || strings.Contains(got, "in your current folder") || strings.Contains(got, "changed files in part") ||
				strings.Contains(got, "our earlier turns") || strings.Contains(got, "removed or reset after") || !strings.HasSuffix(got, "]\n\n") {
				t.Errorf("the head of a turn told of its copy: %q", got)
			}
		}
	}
}

// On a turn after the one that was told, no head says that the files of a turn
// whose copy was removed or reset since are in the folder, by asText from the
// record alone; and it does not tell the news again. Files changed since are
// still said to be there.
func TestAsTextFilesOfARemovedCopy(t *testing.T) {
	const ws = "ws_00000000000000aa"
	for _, kind := range []event.Kind{event.WorkspaceClosed, event.WorkspaceDiscarded} {
		for _, head := range []string{transcriptHead, transcriptRanHead, transcriptLostHead} {
			e, st := transcriptEngine(t, nil)
			start := func(turn, text string) {
				t.Helper()
				if _, _, err := st.Append(event.Event{ID: turn, Kind: event.TurnStarted, Session: "s", Turn: turn, Workspace: ws, Harness: "claude", Text: text}); err != nil {
					t.Fatal(err)
				}
			}
			text := func(promptLen int) string {
				t.Helper()
				_, got, err := e.asText("s", promptLen, head, true, "")
				if err != nil {
					t.Fatal(err)
				}
				return got
			}
			here := []string{filesHere, filesHereSwitched, filesHereLost}
			claims := func(got string) bool {
				return slices.ContainsFunc(here, func(s string) bool { return strings.Contains(got, s) })
			}
			start("t1", "one")
			start("t2", strings.Repeat("two ", 500))
			if got := text(10); !claims(got) {
				t.Errorf("%s: the same copy: %q", kind, got)
			}
			if _, _, err := st.Append(event.Event{ID: "end", Kind: kind, Workspace: ws}); err != nil {
				t.Fatal(err)
			}
			const after = "The working folder was removed or reset after turn 2, so files changed up to then may not be in your current folder"
			// With no room for any turn, the head alone is as true.
			for _, promptLen := range []int{10, MaxPrompt - 1500} {
				got := text(promptLen)
				if strings.Contains(got, transcriptNoneFit) != (promptLen > 10) {
					t.Errorf("%s: a prompt of %d: %q", kind, promptLen, got)
				}
				if claims(got) || !strings.Contains(got, after) || strings.Contains(got, "after that turn are") || strings.Contains(got, "files in part") {
					t.Errorf("%s: every turn before it, prompt of %d: %q", kind, promptLen, got)
				}
			}
			start("t3", "three")
			if got := text(10); claims(got) || !strings.Contains(got, after) || !strings.Contains(got, "Files changed after that turn are.") ||
				strings.Contains(got, "new copy") || strings.Contains(got, "was reset since") {
				t.Errorf("%s: a turn since: %q", kind, got)
			}
		}
	}
}
