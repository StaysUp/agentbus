package store

import (
	"fmt"
	"testing"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/testwait"
)

// 2026-12-08, the person's control: GET /api/v0/sessions took 15 to 45 s
// for about a minute, a dozen lists piled up and all answered at once. A
// list pinned below every kept fold folded the record from the start while
// holding the folds' lock (43 s at 200,000 events), and every other list
// waited on that lock. A fold now holds it only to choose and to keep: a
// latest list beside a fold in progress answers from the kept fold.
func TestListDoesNotWaitForAFold(t *testing.T) {
	s := newStore(t)
	for i := range 20 {
		mustAppend(t, s, event.Event{ID: fmt.Sprintf("nw%d", i), Kind: event.TurnStarted, Session: fmt.Sprintf("s%d", i%3),
			Turn: fmt.Sprintf("t%d", i), Text: "words", Time: t0})
	}
	pin := s.Last() - 10
	for i := range keptFolds {
		mustAppend(t, s, event.Event{ID: fmt.Sprintf("nr%d", i), Kind: event.SessionRenamed, Session: "s0", Title: "r", Time: t0})
		if _, err := s.Snapshot(); err != nil { // the kept folds are all above pin
			t.Fatal(err)
		}
	}
	entered, release := make(chan struct{}), make(chan struct{})
	s.foldStarts = func(lo, hi int64) {
		if hi == pin {
			close(entered)
			<-release
		}
	}
	pinned := make(chan error, 1)
	go func() {
		_, err := s.Sessions(pin, 0, 10, nil)
		pinned <- err
	}()
	<-entered // the pinned fold reads the record from the start, and holds
	// A latest list, and one after a new event, answer while it holds.
	for range 2 {
		snap, err := s.Snapshot()
		if err != nil || snap.Seq != s.Last() {
			t.Fatalf("latest list: seq %d, %v; want %d", snap.Seq, err, s.Last())
		}
		mustAppend(t, s, event.Event{ID: "nw-late", Kind: event.SessionRenamed, Session: "s1", Title: "late", Time: t0})
	}
	close(release)
	if err := <-pinned; err != nil {
		t.Fatal(err)
	}
}

// Two lists that need the same fold make it once: the second waits for the
// first's and reads only what lies past it, never the same events again.
func TestListsShareAFoldInProgress(t *testing.T) {
	s := newStore(t)
	for i := range 10 {
		mustAppend(t, s, event.Event{ID: fmt.Sprintf("sh%d", i), Kind: event.TurnStarted, Session: "a", Turn: fmt.Sprintf("t%d", i), Time: t0})
	}
	hi := s.Last()
	entered, release := make(chan struct{}), make(chan struct{})
	var folds [][2]int64
	s.foldStarts = func(lo, h int64) {
		folds = append(folds, [2]int64{lo, h})
		if len(folds) == 1 {
			close(entered)
			<-release
		}
	}
	first := make(chan error, 1)
	go func() {
		_, err := s.snapshotAt(hi)
		first <- err
	}()
	<-entered
	mustAppend(t, s, event.Event{ID: "sh-late", Kind: event.SessionRenamed, Session: "a", Title: "r", Time: t0})
	second := make(chan error, 1)
	go func() {
		_, err := s.Snapshot()
		second <- err
	}()
	// The second waits for the first's fold and makes none of its own.
	testwait.Until(t, "the second list waits for the first's fold", func() bool {
		s.folds.mu.Lock()
		defer s.folds.mu.Unlock()
		m := s.folds.making[hi]
		return m != nil && m.waiters == 1
	})
	close(release)
	if err := <-first; err != nil {
		t.Fatal(err)
	}
	if err := <-second; err != nil {
		t.Fatal(err)
	}
	want := [][2]int64{{0, hi}, {hi, hi + 1}}
	if fmt.Sprint(folds) != fmt.Sprint(want) {
		t.Fatalf("folds made %v, want %v: the second reads only past the first", folds, want)
	}
}

// Last takes no lock: a list reads it while a write holds the store's lock.
func TestLastDoesNotWaitForAWrite(t *testing.T) {
	s := newStore(t)
	mustAppend(t, s, event.Event{ID: "lw", Kind: event.TurnStarted, Session: "a", Turn: "t1", Time: t0})
	s.mu.Lock()
	got := s.Last()
	s.mu.Unlock()
	if got != 1 {
		t.Fatalf("Last = %d, want 1", got)
	}
}
