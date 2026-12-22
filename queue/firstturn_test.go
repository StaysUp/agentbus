package queue

import (
	"errors"
	"path/filepath"
	"strconv"
	"sync"
	"testing"

	"github.com/staysup/agentbus/ids"
)

func firstSpec(session string) Spec {
	return Spec{Session: ids.SessionID(session), Workspace: ids.WorkspaceID("ws_1"), Harness: "shell", Prompt: "make gate"}
}

// First turns sent at once to one new session, through two handles on one
// queue file as control and a second process would hold it: one is made,
// every other gets ErrSessionHasTurns, and the session holds one turn job
// (#159: the API read the session's turns before the write, and 8 of 8 got
// in).
func TestFirstTurnsAtOnceMakeOne(t *testing.T) {
	path := filepath.Join(t.TempDir(), "jobs.db")
	a, err := Open(path, nil, "own_0123456789abcdef")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Close() })
	withRecord(t, a)
	b, err := Open(path, nil, "own_0123456789abcdef")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { b.Close() })
	withRecord(t, b)
	for round := range 10 {
		session := "s_" + strconv.Itoa(round)
		var wg sync.WaitGroup
		errs := make([]error, 16)
		made := make([]bool, 16)
		start := make(chan struct{})
		for i := range errs {
			q := a
			if i%2 == 1 {
				q = b
			}
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				_, made[i], errs[i] = q.CreateFirstTurn(DefaultTeam, Asked{Key: session + "/k" + strconv.Itoa(i), Sent: "make check"}, firstSpec(session), Links{}, Limits{})
			}()
		}
		close(start)
		wg.Wait()
		n := 0
		for i, err := range errs {
			switch {
			case err == nil && made[i]:
				n++
			case errors.Is(err, ErrSessionHasTurns):
			default:
				t.Fatalf("round %d, call %d: made %v, %v", round, i, made[i], err)
			}
		}
		jobs, err := a.List(DefaultTeam, Filter{Session: session, Kind: KindTurn}, 100)
		if err != nil {
			t.Fatal(err)
		}
		if n != 1 || len(jobs) != 1 {
			t.Fatalf("round %d: %d made, %d turn jobs in the session; want one", round, n, len(jobs))
		}
	}
}

// A retry of the key that made the first turn gets that turn, not a 409; the
// same key with other fields is still a key conflict; a key that was refused
// made nothing, so sent again it is refused again.
func TestFirstTurnRetried(t *testing.T) {
	q, _ := open(t)
	j, made, err := q.CreateFirstTurn(DefaultTeam, Asked{Key: "k1", Sent: "make check"}, firstSpec("s_1"), Links{}, Limits{})
	if err != nil || !made {
		t.Fatalf("first: made %v, %v", made, err)
	}
	again, made, err := q.CreateFirstTurn(DefaultTeam, Asked{Key: "k1", Sent: "make check"}, firstSpec("s_1"), Links{}, Limits{})
	if err != nil || made || again.ID != j.ID {
		t.Fatalf("retry: job %s made %v, %v; want job %s, not made", again.ID, made, err, j.ID)
	}
	other := firstSpec("s_1")
	other.Prompt = "make test"
	if _, _, err := q.CreateFirstTurn(DefaultTeam, Asked{Key: "k1", Sent: "make test"}, other, Links{}, Limits{}); !errors.Is(err, ErrKeyConflict) {
		t.Fatalf("same key, other fields: %v, want ErrKeyConflict", err)
	}
	for range 2 {
		if _, _, err := q.CreateFirstTurn(DefaultTeam, Asked{Key: "k2", Sent: "make check"}, firstSpec("s_1"), Links{}, Limits{}); !errors.Is(err, ErrSessionHasTurns) {
			t.Fatalf("a second key: %v, want ErrSessionHasTurns", err)
		}
	}
}

// Any turn job of the session counts, ended ones too, and only that
// session's: a first turn of another session is made.
func TestFirstTurnAfterAnyTurn(t *testing.T) {
	q, _ := open(t)
	earlier, _, err := q.CreateTurnLinked(DefaultTeam, "", firstSpec("s_1"), Links{}, Limits{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := q.Cancel(DefaultTeam, earlier.ID); err != nil {
		t.Fatal(err)
	}
	if j, err := q.Get(DefaultTeam, earlier.ID); err != nil || j.Ended == nil {
		t.Fatalf("the earlier turn did not end: %+v %v", j, err)
	}
	if _, _, err := q.CreateFirstTurn(DefaultTeam, Asked{}, firstSpec("s_1"), Links{}, Limits{}); !errors.Is(err, ErrSessionHasTurns) {
		t.Fatalf("after an ended turn: %v, want ErrSessionHasTurns", err)
	}
	if _, made, err := q.CreateFirstTurn(DefaultTeam, Asked{}, firstSpec("s_2"), Links{}, Limits{}); err != nil || !made {
		t.Fatalf("another session's first turn: made %v, %v", made, err)
	}
}
