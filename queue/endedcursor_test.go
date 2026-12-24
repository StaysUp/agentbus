package queue

import (
	"path/filepath"
	"slices"
	"testing"
	"time"
)

// A turn ended after the reconciler's cursor is still new work when the
// wall clock steps backward. Its end number, unlike its time, increases.
func TestEndedTurnsAfterClockMovesBack(t *testing.T) {
	q, c := open(t)
	first := job(t, q, "")
	if _, err := q.Cancel(DefaultTeam, first.ID); err != nil {
		t.Fatal(err)
	}
	page, err := q.EndedTurns(nil, c.now(), 1)
	if err != nil || len(page) != 1 || page[0].ID != first.ID {
		t.Fatalf("first page: %+v, %v", page, err)
	}
	c.add(-time.Minute)
	next := job(t, q, "")
	if _, err := q.Cancel(DefaultTeam, next.ID); err != nil {
		t.Fatal(err)
	}
	got, err := q.EndedTurns(&page[0], c.now().Add(time.Hour), 1)
	if err != nil || len(got) != 1 || got[0].ID != next.ID {
		t.Fatalf("a later cancellation disappeared behind the cursor: %+v, %v; want %s", got, err, next.ID)
	}
}

// A clock correction can put a later end outside the grace period before an
// earlier one. Do not pass the earlier end: it would then never be visited.
// Unrelated job kinds do not hold up turn/command completion recovery.
func TestEndedTurnsWaitsAtGracePeriod(t *testing.T) {
	q, c := open(t)
	end := func(kind string) Job {
		t.Helper()
		j, _, err := q.Create(DefaultTeam, kind, "", Spec{Harness: "claude", Folder: "/x", Prompt: "hi"}, Links{})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := q.Cancel(DefaultTeam, j.ID); err != nil {
			t.Fatal(err)
		}
		return j
	}
	first := end(KindTurn)
	c.add(time.Minute)
	_ = end(KindHome) // not part of this completion stream
	recent := end(KindExec)
	c.add(-time.Minute)
	later := end(KindTurn)
	page, err := q.EndedTurns(nil, c.now(), 10)
	if err != nil || len(page) != 1 || page[0].ID != first.ID {
		t.Fatalf("page passed an end still in grace: %+v, %v; want only %s", page, err, first.ID)
	}
	if got, err := q.EndedTurns(&page[0], c.now(), 10); err != nil || len(got) != 0 {
		t.Fatalf("cursor passed the pending end: %+v, %v", got, err)
	}
	// At the boundary itself the end is eligible. Pages keep the order of
	// commits, including a command, and skip the unrelated home job.
	c.add(time.Minute)
	var got []string
	last := &page[0]
	for range 3 {
		page, err := q.EndedTurns(last, c.now(), 1)
		if err != nil {
			t.Fatal(err)
		}
		if len(page) == 0 {
			break
		}
		got = append(got, page[0].ID)
		last = &page[0]
	}
	if !slices.Equal(got, []string{recent.ID, later.ID}) {
		t.Fatalf("released pages %v, want %v", got, []string{recent.ID, later.ID})
	}
}

// End numbers are database facts, so a saved cursor still works after the
// queue handle is reopened and another job ends at an earlier wall time.
func TestEndedTurnsCursorSurvivesReopen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "jobs.db")
	c := &clock{t: time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)}
	q, err := openRooted(path, c.now, "own_0123456789abcdef")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { q.Close() }()
	first := job(t, q, "")
	if _, err := q.Cancel(DefaultTeam, first.ID); err != nil {
		t.Fatal(err)
	}
	page, err := q.EndedTurns(nil, c.now(), 1)
	if err != nil || len(page) != 1 {
		t.Fatalf("first page: %+v, %v", page, err)
	}
	if err := q.Close(); err != nil {
		t.Fatal(err)
	}
	c.add(-time.Minute)
	reopened, err := openRooted(path, c.now, "own_0123456789abcdef")
	if err != nil {
		t.Fatal(err)
	}
	q = reopened
	next := job(t, q, "")
	if _, err := q.Cancel(DefaultTeam, next.ID); err != nil {
		t.Fatal(err)
	}
	got, err := q.EndedTurns(&page[0], c.now(), 1)
	if err != nil || len(got) != 1 || got[0].ID != next.ID || got[0].EndSeq <= page[0].EndSeq {
		t.Fatalf("reopened cursor missed the later end: %+v, %v", got, err)
	}
}

// A timestamp tie is not an ordering rule either. End the larger id first,
// then the smaller id at the same clock reading, after the first page.
func TestEndedTurnsAfterEqualTime(t *testing.T) {
	q, c := open(t)
	first, next := job(t, q, ""), job(t, q, "")
	if first.ID < next.ID {
		first, next = next, first
	}
	if _, err := q.Cancel(DefaultTeam, first.ID); err != nil {
		t.Fatal(err)
	}
	page, err := q.EndedTurns(nil, c.now(), 1)
	if err != nil || len(page) != 1 {
		t.Fatalf("first page: %+v, %v", page, err)
	}
	if _, err := q.Cancel(DefaultTeam, next.ID); err != nil {
		t.Fatal(err)
	}
	got, err := q.EndedTurns(&page[0], c.now(), 1)
	if err != nil || len(got) != 1 || got[0].ID != next.ID {
		t.Fatalf("a later cancellation at the same time disappeared: %+v, %v; want %s", got, err, next.ID)
	}
}

// A message already given as a note is hidden, not a completion to backfill.
// Even a hidden end still in grace must not block a visible end behind it.
func TestEndedTurnsSkipsHiddenEndBeforeGrace(t *testing.T) {
	q, c := open(t)
	a, at, r := running(t, q)
	b := message(t, q, a.Session, steerSpec("", "also fix the docs"), Links{})
	notes, err := q.AttemptNotes(r.ID, at.ID, at.Number, true)
	if err != nil || len(notes) != 1 {
		t.Fatalf("steer notes: %+v, %v", notes, err)
	}
	c.add(time.Minute)
	if err := q.NotesDelivered(DefaultTeam, a.Session, a.Turn, []int64{notes[0].ID}); err != nil {
		t.Fatal(err)
	}
	b = get(t, q, b.ID)
	if !b.Hidden() || b.Ended == nil {
		t.Fatalf("delivered message is not a hidden end: %+v", b)
	}
	c.add(-time.Minute)
	visible := job(t, q, "")
	if _, err := q.Cancel(DefaultTeam, visible.ID); err != nil {
		t.Fatal(err)
	}
	page, err := q.EndedTurns(nil, c.now(), 1)
	if err != nil || len(page) != 1 || page[0].ID != visible.ID {
		t.Fatalf("hidden end blocked the visible completion: %+v, %v; want %s", page, err, visible.ID)
	}
	if page, err := q.EndedTurns(&page[0], c.now().Add(time.Hour), 1); err != nil || len(page) != 0 {
		t.Fatalf("hidden end appeared in completion recovery: %+v, %v", page, err)
	}
}

// LastEnd is the newest end's number whatever its time, and EndedTurnsCleared
// lists the ends up to a number though their times are still to come.
func TestEndedTurnsCleared(t *testing.T) {
	q, c := open(t)
	if n, err := q.LastEnd(); err != nil || n != 0 {
		t.Fatalf("no end yet: %d, %v", n, err)
	}
	var seqs []int64
	for range 3 {
		j := job(t, q, "")
		if _, err := q.Cancel(DefaultTeam, j.ID); err != nil {
			t.Fatal(err)
		}
		n, err := q.LastEnd()
		if err != nil || n != get(t, q, j.ID).EndSeq {
			t.Fatalf("last end %d, %v; want %s's", n, err, j.ID)
		}
		seqs = append(seqs, n)
		c.add(-time.Second)
	}
	for i := range 4 {
		var cleared int64
		if i > 0 {
			cleared = seqs[i-1]
		}
		page, err := q.EndedTurnsCleared(nil, c.now().Add(-time.Hour), cleared, 10)
		if err != nil || len(page) != i {
			t.Fatalf("cleared to %d: %d ends, %v; want %d", cleared, len(page), err, i)
		}
	}
}

// A job dropped once ended gives its number to the next that ends. LastEnd
// never says such a number, so a turn that ends after it has a higher one.
func TestLastEndIsNeverGivenAgain(t *testing.T) {
	q, _ := open(t)
	last := func() int64 {
		t.Helper()
		n, err := q.LastEnd()
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	end := func(kind string) Job {
		t.Helper()
		j, _, err := q.Create(DefaultTeam, kind, "", Spec{Harness: "claude", Folder: "/x", Prompt: "hi"}, Links{})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := q.Cancel(DefaultTeam, j.ID); err != nil {
			t.Fatal(err)
		}
		return get(t, q, j.ID)
	}
	for _, kind := range []string{KindTurn, KindExec} {
		home := end(KindHome)
		before := last()
		if before >= home.EndSeq {
			t.Fatalf("last end %d counts the home job's, %d", before, home.EndSeq)
		}
		if err := q.DropHome(DefaultTeam, home.ID); err != nil {
			t.Fatal(err)
		}
		j := end(kind)
		if j.EndSeq != home.EndSeq || j.EndSeq <= before || last() != j.EndSeq {
			t.Fatalf("%s ended as %d after a last end of %d and a dropped %d; last end %d", kind, j.EndSeq, before, home.EndSeq, last())
		}
	}
}
