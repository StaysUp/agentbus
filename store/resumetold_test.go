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
		added := []event.Added{{Kind: event.AddedAskedBy, Text: "who"}, {Kind: event.AddedMCPInstructions, Text: "server"}}
		for i, x := range told { // each kind a turn is given again
			added = append(added, event.Added{Kind: toldKinds[i%len(toldKinds)], Text: x})
		}
		add(event.Event{Kind: event.ContextAdded, Turn: id, Added: added})
		add(event.Event{Kind: event.RunEnded, Turn: id, Hold: hold, ResumeID: resume})
	}
	want := func(at string, fresh bool, told ...string) {
		t.Helper()
		c, err := s.Continuation("s")
		if err != nil || c.ResumeFresh != fresh || !slices.Equal(c.ResumeTold, told) {
			t.Errorf("%s: fresh %v, told %q, %v, want %v, %q", at, c.ResumeFresh, c.ResumeTold, err, fresh, told)
		}
	}
	turn("t1", "", "", "lost")
	want("no resume id", false)
	turn("t2", "", "c1", "doc", "A")
	want("a first turn", true, "doc", "A")
	turn("t3", "resume", "c1", "said on a resume")
	turn("t4", "resume", "c1")
	want("two resumes later", true, "doc", "A")
	turn("t5", "resume", "c2")
	want("a resumed run that began another", false)
	turn("t6", "resume", "c2", "in its message")
	want("the turn after it", false)
	turn("t7", "resume", "c1")
	want("back on the first", true, "doc", "A")
	turn("t3", "transcript", "c3", "B")
	want("a second run of a turn that resumed", true, "B")
	turn("t8", "transcript", "c4")
	want("a start with nothing recorded", true)
	turn("", "", "c5")
	turn("t9", "resume", "c5", "in its message")
	want("no turn of ours", false)
}
