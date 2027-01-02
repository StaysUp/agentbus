package store

import (
	"fmt"
	"path/filepath"
	"slices"
	"testing"

	"github.com/staysup/agentbus/event"
)

// How the latest resume id's conversation began: by the first run that gave that id,
// whatever ran since, and what that run alone was given.
func TestContinuationTellsHowTheConversationBegan(t *testing.T) {
	s := open(t, filepath.Join(t.TempDir(), "events.db"))
	n := 0
	add := func(e event.Event) {
		n++
		e.ID, e.Session = fmt.Sprintf("e%d", n), "s"
		mustAppend(t, s, e)
	}
	turn := func(id, continuity, resume string, told ...string) {
		t.Helper()
		hold := fmt.Sprintf("h%d", n)
		add(event.Event{Kind: event.RunStarted, Turn: id, Hold: hold, Harness: "claude"})
		if id != "" {
			// A turn's second run stores none: the record keeps the first one's.
			n++
			if _, _, err := s.Append(event.Event{ID: fmt.Sprintf("e%d", n), Session: "s", Kind: event.TurnStarted, Turn: id, Text: "go", Harness: "claude", Continuity: continuity}); err != nil {
				t.Fatal(err)
			}
		}
		added := []event.Added{{Kind: event.AddedAskedBy, Text: "who"}}
		for _, x := range told {
			added = append(added, event.Added{Kind: event.AddedInstructions, Text: x})
		}
		add(event.Event{Kind: event.ContextAdded, Turn: id, Added: added})
		add(event.Event{Kind: event.RunEnded, Turn: id, Hold: hold, ResumeID: resume})
	}
	want := func(at, began string, told ...string) {
		t.Helper()
		c, err := s.Continuation("s")
		if err != nil || c.ResumeBegan != began || !slices.Equal(c.ResumeTold, told) {
			t.Errorf("%s: began %q, told %q, %v, want %q, %q", at, c.ResumeBegan, c.ResumeTold, err, began, told)
		}
	}
	turn("t1", "", "", "lost")
	want("no resume id", "")
	turn("t2", "", "c1", "A", "facts")
	want("a first turn", BeganFresh, "A", "facts")
	turn("t3", "resume", "c1", "said on a resume")
	turn("t4", "resume", "c1")
	want("two resumes later", BeganFresh, "A", "facts")
	turn("t5", "resume", "c2")
	want("a resumed run that began another", BeganResumed)
	turn("t6", "resume", "c2", "in its message")
	want("the turn after it", BeganResumed)
	turn("t7", "resume", "c1")
	want("back on the first", BeganFresh, "A", "facts")
	turn("t3", "transcript", "c3", "B")
	want("a second run of a turn that resumed", BeganFresh, "B")
	turn("t8", "transcript", "c4")
	want("a start with nothing recorded", BeganFresh)
	turn("", "", "c5")
	turn("t9", "resume", "c5", "in its message")
	want("no turn of ours", "")
}
