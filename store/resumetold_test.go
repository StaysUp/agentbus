package store

import (
	"path/filepath"
	"slices"
	"testing"

	"github.com/staysup/agentbus/event"
)

// What the latest resume id's conversation was told as it began: by the newest run that
// gave a resume id and did not itself resume, however many turns ago, and only what
// that run was told.
func TestContinuationTellsWhatTheConversationBeganWith(t *testing.T) {
	s := open(t, filepath.Join(t.TempDir(), "events.db"))
	n := 0
	add := func(e event.Event) {
		n++
		e.ID, e.Session = "e"+string(rune('a'+n)), "s"
		mustAppend(t, s, e)
	}
	turn := func(id, continuity, resume string, told ...string) {
		t.Helper()
		add(event.Event{Kind: event.RunStarted, Turn: id, Hold: "h-" + id, Harness: "claude"})
		add(event.Event{Kind: event.TurnStarted, Turn: id, Text: "go", Harness: "claude", Continuity: continuity})
		added := []event.Added{{Kind: event.AddedAgentsMD, Text: "doc"}}
		for _, x := range told {
			added = append(added, event.Added{Kind: event.AddedInstructions, Text: x})
		}
		add(event.Event{Kind: event.ContextAdded, Turn: id, Added: added})
		add(event.Event{Kind: event.RunEnded, Turn: id, Hold: "h-" + id, ResumeID: resume})
	}
	want := func(at string, told ...string) {
		t.Helper()
		c, err := s.Continuation("s")
		if err != nil || !slices.Equal(c.ResumeTold, told) {
			t.Errorf("%s: told %q, %v, want %q", at, c.ResumeTold, err, told)
		}
	}
	turn("t1", "", "", "lost")
	want("no resume id")
	turn("t2", "", "c1", "A", "facts")
	want("a first turn", "A", "facts")
	turn("t3", "resume", "c1", "said on a resume")
	turn("t4", "resume", "c1")
	want("two resumes later", "A", "facts")
	turn("t5", "", "", "B")
	turn("t6", "resume", "c1")
	want("a fresh run that gave no resume id began nothing", "A", "facts")
	turn("t7", "transcript", "c2", "B")
	turn("t8", "resume", "c2")
	want("a new conversation", "B")
	turn("t9", "transcript", "c3")
	want("a start with nothing recorded")
}
