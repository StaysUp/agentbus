package store

import (
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/staysup/agentbus/event"
)

// Keep goes with every other field of a query, an old turn by its id among them.
func TestKeepGoesWithATurnAndASession(t *testing.T) {
	t.Parallel()
	s, err := Open(filepath.Join(t.TempDir(), "events.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	at := time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC)
	start := func(session, turn string) {
		if _, _, err := s.Append(event.Event{ID: "ts_" + session + turn, Kind: event.TurnStarted, Time: at, Session: session, Turn: turn}); err != nil {
			t.Fatal(err)
		}
	}
	start("bob", "t_old")
	start("alice", "t_old") // the same id, in a newer session that is not kept
	for i := range 50 {
		start("alice", fmt.Sprintf("t_%d", i))
		start("bob", fmt.Sprintf("t_his%d", i))
	}
	keep := func(sessions []string) (map[string]bool, error) { return map[string]bool{"bob": true}, nil }
	for name, c := range map[string]struct {
		q    TurnQuery
		want int
	}{
		"a turn":                 {TurnQuery{Turn: "t_old", Limit: 1}, 1},
		"a turn that is not his": {TurnQuery{Turn: "t_7", Limit: 1}, 0},
		"a turn of a session":    {TurnQuery{Turn: "t_old", Session: "alice", Limit: 1}, 0},
		"a session":              {TurnQuery{Session: "bob", Before: 2, Limit: 1}, 1},
	} {
		c.q.Keep = keep
		list, err := s.Turns(c.q)
		if err != nil || len(list.Turns) != c.want || c.want == 1 && list.Turns[0].Session != "bob" || list.NextBefore != nil {
			t.Errorf("%s: %+v, %v", name, list, err)
		}
	}
}
