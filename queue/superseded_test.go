package queue

import (
	"errors"
	"testing"

	"github.com/staysup/agentbus/ids"
)

// An agent's status is judged by the queue's start numbers, which control
// gives as a runner takes a turn, before any turn.started reaches the record
// (review t_1eefeda96af22a71, item 3). A turn is superseded only once a later
// turn of its session has been taken by a runner: a later turn still queued,
// or a turn of another session, does not supersede it.
func TestAgentStatusHeldToItsTurn(t *testing.T) {
	q, _ := open(t)
	r := runner(t, q, 1)
	first, _, err := q.Create(DefaultTeam, KindTurn, "", Spec{Harness: "claude", Repo: "/r", Base: "main", Prompt: "one"}, Links{})
	if err != nil {
		t.Fatal(err)
	}
	set := func(turn, status string) error {
		_, _, err := q.SetStatus(DefaultTeam, first.Session, turn, status, &By{Kind: "agent", Session: first.Session, Turn: turn}, AnyStatus)
		return err
	}
	if err := set(first.Turn, "working"); err != nil {
		t.Fatalf("a queued first turn: %v, want its status stored", err)
	}
	_, a := take(t, q, r)
	if _, _, err := q.Start(r.ID, a.ID, 1, lease); err != nil {
		t.Fatal(err)
	}
	// Another session's turn changes nothing.
	other := job(t, q, "")
	next, _, err := q.Create(DefaultTeam, KindTurn, "", Spec{Harness: "claude", Session: ids.SessionID(first.Session), Prompt: "next"}, Links{})
	if err != nil {
		t.Fatal(err)
	}
	if err := set(first.Turn, "answered"); err != nil {
		t.Fatalf("a later turn still queued: %v, want the status stored", err)
	}
	ws := &Workspace{Kind: WorkspaceWorktree, Folder: "/w/first", Repo: "/r", Base: "main"}
	if _, err := q.End(r.ID, a.ID, 1, Finish{Status: Finished, Session: first.Session, Workspace: ws}); err != nil {
		t.Fatal(err)
	}
	// The runner takes the next turn of the session (or the other session's
	// first); take until the session's next is taken.
	for i := 0; i < 2; i++ {
		j, a2 := take(t, q, r)
		if _, _, err := q.Start(r.ID, a2.ID, 1, lease); err != nil {
			t.Fatal(err)
		}
		if j.ID == next.ID {
			break
		}
		if j.ID != other.ID {
			t.Fatalf("took %s, want %s or %s", j.ID, next.ID, other.ID)
		}
		if _, err := q.End(r.ID, a2.ID, 1, Finish{Status: Finished}); err != nil {
			t.Fatal(err)
		}
	}
	// P2 #4 (Codex review t_2bd9562200c6a6bd): the check and the write are
	// one queue transaction, so once a later turn is taken the old turn's
	// write is refused and stores nothing.
	before, err := q.SessionStatus(DefaultTeam, first.Session)
	if err != nil {
		t.Fatal(err)
	}
	if err := set(first.Turn, "rejected"); !errors.Is(err, ErrSuperseded) {
		t.Fatalf("a later turn taken: %v, want ErrSuperseded", err)
	}
	if after, err := q.SessionStatus(DefaultTeam, first.Session); err != nil || after != before {
		t.Fatalf("a refused write changed the status: %+v, was %+v (%v)", after, before, err)
	}
	if err := set(next.Turn, "answered"); err != nil {
		t.Fatalf("the latest turn: %v, want its status stored", err)
	}
	if err := set("t_nowhere", "answered"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no job: %v, want ErrNotFound", err)
	}
}
