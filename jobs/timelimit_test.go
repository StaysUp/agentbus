package jobs

import (
	"path/filepath"
	"testing"

	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/settings"
)

// Control makes a turn an agent asked for with the policy's time limit as it
// is when the turn is queued: the default when the person changed nothing,
// their own value, and none when they turned it off. The person's own turn
// gets none (#487).
func TestAskedTurnsTakeThePolicysTimeLimit(t *testing.T) {
	q, err := queue.Open(filepath.Join(t.TempDir(), "jobs.db"), nil, "own_0123456789abcdef")
	if err != nil {
		t.Fatal(err)
	}
	db, err := settings.OpenDB(filepath.Join(t.TempDir(), settings.DBFile), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { q.Close(); db.Close() })
	if _, err := New(Config{Queue: q, TurnKeys: TurnKeysOf(mainTok), EnrollToken: enrollTok, Settings: db}); err != nil {
		t.Fatal(err)
	}
	person, _, err := q.Create(queue.DefaultTeam, queue.KindTurn, "", queue.Spec{Harness: "claude", Folder: "/x", Prompt: "hi"}, queue.Links{})
	if err != nil {
		t.Fatal(err)
	}
	if person.Spec.TimeLimit != 0 {
		t.Fatalf("the person's turn has time limit %d, want none", person.Spec.TimeLimit)
	}
	links := queue.Links{Chain: &queue.Chain{Root: person.Session, Depth: 1, By: person.Turn, BySession: person.Session}}
	ask := func() int64 {
		t.Helper()
		j, _, err := q.CreateTurnLinked(queue.DefaultTeam, "", queue.Spec{Harness: "claude", Folder: "/x", Isolate: true, Prompt: "hi"}, links, queue.Limits{}, nil)
		if err != nil {
			t.Fatal(err)
		}
		return j.Spec.TimeLimit
	}
	if got := ask(); got != settings.DefaultAgentTurnMinutes*60 {
		t.Fatalf("asked work under the defaults: time limit %d, want %d", got, settings.DefaultAgentTurnMinutes*60)
	}
	for _, m := range []int{45, 0} {
		if _, _, err := db.ChangePolicy(settings.Policy{Limits: settings.Limits{MaxMinutesPerAgentTurn: &m}}, settings.Any); err != nil {
			t.Fatal(err)
		}
		if got := ask(); got != int64(m)*60 {
			t.Fatalf("asked work with max_minutes_per_agent_turn %d: time limit %d", m, got)
		}
	}
}
