package queue

import (
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/staysup/agentbus/agentrow"
	"github.com/staysup/agentbus/policy"
)

// agentState is every agent, key and owed change, as one string.
func agentState(t *testing.T, q *Queue) string {
	t.Helper()
	var out string
	if err := q.db.QueryRow(`SELECT (SELECT COALESCE(group_concat(id || ' ' || state || ' ' || key || ' ' || COALESCE(data, ''), char(10)), '') FROM agents)
		|| '/' || (SELECT group_concat(id || ' ' || COALESCE(revoked, '') || ' ' || COALESCE(agent, ''), char(10)) FROM api_keys)
		|| '/' || (SELECT COUNT(*) FROM agent_changes)`).Scan(&out); err != nil {
		t.Fatal(err)
	}
	return out
}

// A stop between any two writes of an agent's making or removal leaves what was
// there before: never an agent without its key, a key without its agent, a
// removed agent whose key works, or a change the record is not owed.
func TestAStopBetweenTheWritesOfAnAgent(t *testing.T) {
	q := keysQueue(t)
	add := func() error {
		_, err := q.AddAgent("a_new", json.RawMessage(`{"id":"a_new"}`), policy.Spec{}, agentrow.Change{Keys: []string{"a_new"}})
		return err
	}
	remove := func() error { return q.RemoveAgent("a_new", agentrow.Change{Keys: []string{"a_new"}}) }
	stopped := func(what, before string, write func() error) {
		t.Helper()
		was := agentState(t, q)
		if _, err := q.db.Exec(`CREATE TRIGGER stop_here BEFORE ` + before + ` BEGIN SELECT RAISE(ABORT, 'stopped here'); END`); err != nil {
			t.Fatal(err)
		}
		if err := write(); err == nil || !strings.Contains(err.Error(), "stopped here") {
			t.Fatalf("%s before %s: %v, want it stopped there", what, before, err)
		}
		if _, err := q.db.Exec(`DROP TRIGGER stop_here`); err != nil {
			t.Fatal(err)
		}
		if now := agentState(t, q); now != was {
			t.Errorf("%s stopped before %s left:\n%s\nwant:\n%s", what, before, now, was)
		}
	}
	for _, w := range []string{`INSERT ON api_keys`, `INSERT ON agents`, `INSERT ON agent_changes`} {
		stopped("making", w, add)
	}
	if err := add(); err != nil {
		t.Fatal(err)
	}
	for _, w := range []string{`UPDATE OF state ON agents`, `UPDATE OF revoked ON api_keys`, `INSERT ON agent_changes`} {
		stopped("removing", w, remove)
	}
	if err := remove(); err != nil {
		t.Fatal(err)
	}
}

// The schema itself holds the rule: no agent row without a key of its own, and
// no agent's key that has a value or names no maker.
func TestNoAgentWithoutItsOwnKey(t *testing.T) {
	q := keysQueue(t)
	root, err := rootOf(q.db, DefaultTeam)
	if err != nil {
		t.Fatal(err)
	}
	for what, stmt := range map[string]string{
		"an agent with no key":               `INSERT INTO agents(id, ord, state, key, updated) VALUES ('a_x', 99, '', NULL, 0)`,
		"an agent with another's key":        `INSERT INTO agents(id, ord, state, key, updated) SELECT 'a_x', 99, '', id, 0 FROM api_keys WHERE agent = 'a_1'`,
		"an agent with a person's key":       `INSERT INTO agents(id, ord, state, key, updated) VALUES ('a_x', 99, '', '` + root + `', 0)`,
		"an agent's key that has a value":    `INSERT INTO api_keys(id, team, name, created, made_by, agent, key_hash) VALUES ('key_x', 'team_default', 'x', 0, '` + root + `', 'a_x', 'h')`,
		"an agent's key made by none":        `INSERT INTO api_keys(id, team, name, created, agent) VALUES ('key_x', 'team_default', 'x', 0, 'a_x')`,
		"taking an agent's key away":         `DELETE FROM api_keys WHERE agent = 'a_1'`,
		"a key made by a turn, not by a key": `INSERT INTO api_keys(id, team, name, created, made_by) VALUES ('key_x', 'team_default', 'x', 0, 't_x')`,
	} {
		if _, err := q.db.Exec(stmt); err == nil {
			t.Errorf("%s was stored", what)
		}
	}
}

// A turn of an agent the queue does not hold is never made: there is no key to
// act with, and none stands in for one.
func TestATurnNeedsItsAgentsKey(t *testing.T) {
	q := keysQueue(t)
	for _, spec := range []Spec{{Harness: "claude", AgentID: "a_nobody", Folder: "/x", Prompt: "hi"}, {Harness: "nothing", Folder: "/x", Prompt: "hi"}} {
		if _, _, err := q.Create(DefaultTeam, KindTurn, "", spec, Links{}); !errors.Is(err, ErrNoAgentKey) {
			t.Errorf("%+v: %v, want ErrNoAgentKey", spec, err)
		}
	}
	j := treeJob(t, q, Links{})
	var agent string
	if err := q.db.QueryRow(`SELECT agent FROM api_keys WHERE id = ?`, j.Spec.AgentKey).Scan(&agent); err != nil || agent != "claude" {
		t.Errorf("a turn on claude by name acts with %q (%v), want the built-in agent's key", agent, err)
	}
}

// A turn that waits acts with its agent's key, so it is refused when a runner
// would take it once that key has ended: by a revoke of it, of one above it, or
// by the agent's removal. Its result names the key. The end of the key that asked
// for it changes nothing.
func TestAWaitingTurnIsHeldToItsAgentsKeyAtTheTake(t *testing.T) {
	for _, c := range []struct {
		name string
		end  func(*Queue, Key, Key, string) (string, error) // answers the key that ended it, if one did
	}{
		{"the key that asked", func(q *Queue, first, _ Key, _ string) (string, error) {
			_, err := q.RevokeKey(DefaultTeam, first.ID, time.Now())
			return "", err
		}},
		{"its agent's key", func(q *Queue, _, _ Key, own string) (string, error) {
			_, err := q.RevokeKey(DefaultTeam, own, time.Now())
			return own, err
		}},
		{"the key above its agent's", func(q *Queue, _, maker Key, _ string) (string, error) {
			_, err := q.RevokeKey(DefaultTeam, maker.ID, time.Now())
			return maker.ID, err
		}},
		{"its agent removed", func(q *Queue, _, _ Key, own string) (string, error) {
			return own, q.RemoveAgent("a_waits", agentrow.Change{Keys: []string{"a_waits"}})
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			q, _ := open(t)
			first, _, err := q.CreateKey(DefaultTeam, "first", false, policy.Spec{}, "", "h-first", time.Now())
			if err != nil {
				t.Fatal(err)
			}
			maker, _, err := q.CreateKey(DefaultTeam, "maker", false, policy.Spec{}, "", "h-maker", time.Now())
			if err != nil {
				t.Fatal(err)
			}
			own, err := q.AddAgent("a_waits", json.RawMessage(`{"id":"a_waits"}`), policy.Spec{}, agentrow.Change{Ref: maker.ID, Keys: []string{"a_waits"}})
			if err != nil {
				t.Fatal(err)
			}
			j, _, err := q.Create(DefaultTeam, KindTurn, "", Spec{Harness: "claude", AgentID: "a_waits", AgentBox: "none", Folder: "/x", Prompt: "hi"}, Links{KeyID: first.ID})
			if err != nil {
				t.Fatal(err)
			}
			r := runner(t, q, 1)
			ended, err := c.end(q, first, maker, own)
			if err != nil {
				t.Fatal(err)
			}
			got, _, ok, _, err := q.Take(r.ID, lease, LaneInteractive)
			if err != nil || ok != (ended == "") {
				t.Fatalf("took %s %v (%v), want taken %v", got.ID, ok, err, ended == "")
			}
			if ok {
				return
			}
			got = get(t, q, j.ID)
			if res, _ := ReadResult(got.Result); got.State != Cancelled || got.Reason != ReasonRevoked || !strings.Contains(res.Refused, ended) || res.Status != 403 {
				t.Errorf("the waiting turn: %s %q %+v, want cancelled, revoked, naming %s", got.State, got.Reason, res, ended)
			}
		})
	}
}

// The record is owed every key's making and its end, each marked in the write
// that did it: a key with a value, a sign-in's, an agent's, a built-in one's, the
// root's and a new root's. A making comes before its end.
func TestEveryKeysMakingAndEndIsDue(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	q, err := Open(filepath.Join(t.TempDir(), "jobs.db"), func() time.Time { return now }, "own_0123456789abcdef")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { q.Close() })
	mk := func(name string, signIn bool, by string) Key {
		t.Helper()
		k, _, err := q.CreateKeyBy(DefaultTeam, name, signIn, policy.Spec{}, by, "h-"+name, json.RawMessage(`{"kind":"person"}`), now)
		if err != nil {
			t.Fatal(err)
		}
		return k
	}
	root := mk("first", false, "")
	mk("script", false, root.ID)
	if _, err := q.AddAgent("a_gone", json.RawMessage(`{"id":"a_gone"}`), policy.Spec{}, agentrow.Change{Keys: []string{"a_gone"}}); err != nil {
		t.Fatal(err)
	}
	if err := q.RemoveAgent("a_gone", agentrow.Change{Keys: []string{"a_gone"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := q.RevokeKey(DefaultTeam, root.ID, now); err != nil {
		t.Fatal(err)
	}
	mk("cockpit", true, "") // below a new root
	made, ended := map[string]bool{}, map[string]bool{}
	if _, err := q.SettleDue(100, func(d Due) error {
		switch d.What {
		case DueKeyMade:
			made[d.APIKey.ID] = true
			if d.APIKey.Name == "script" && string(d.Actor) != `{"kind":"person"}` {
				t.Errorf("script's making says by %s, want who asked", d.Actor)
			}
		case DueKeyRevoked:
			if ended[d.APIKey.ID] = true; !made[d.APIKey.ID] {
				t.Errorf("%s ended in the record before it was made", d.APIKey.Name)
			}
		}
		return nil
	}, nil); err != nil {
		t.Fatal(err)
	}
	rows, err := q.db.Query(`SELECT id, name, revoked IS NOT NULL FROM api_keys`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	n := 0
	for ; rows.Next(); n++ {
		var id, name string
		var over bool
		if err := rows.Scan(&id, &name, &over); err != nil {
			t.Fatal(err)
		}
		if !made[id] || ended[id] != over {
			t.Errorf("key %s: made told %v, end told %v; want its making, and its end %v", name, made[id], ended[id], over)
		}
	}
	// Two roots, script, the sign-in, the agent's, and the built-in ones twice.
	if want := 5 + 2*len(builtIns()); n != want {
		t.Errorf("%d keys, want %d", n, want)
	}
}

// A file of another release is refused, left as it is, and each kind by its own
// error, since the person does something else for each. An empty one is made with
// the shape's mark first, so a start cut short is not taken for an older one.
func TestAFileOfAnotherShapeIsRefused(t *testing.T) {
	path := filepath.Join(t.TempDir(), "jobs.db")
	q, err := Open(path, nil, "own_0123456789abcdef")
	if err != nil {
		t.Fatal(err)
	}
	q.Close()
	if err := CheckShape(path); err != nil {
		t.Fatalf("a file this build made: %v", err)
	}
	for _, c := range []struct {
		mark string
		want error
	}{{"0.7.4", ErrNotUpgraded}, {"0.7.3", ErrTooOld}, {"", ErrTooOld}, {"9.9.9", ErrOtherShape}} {
		db, err := OpenFile(path, false)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = db.Exec(`DELETE FROM meta WHERE key = ?`, ShapeKey); err == nil && c.mark != "" {
			_, err = db.Exec(`INSERT INTO meta(key, value) VALUES (?, ?)`, ShapeKey, c.mark)
		}
		db.Close()
		if err != nil {
			t.Fatal(err)
		}
		if err := CheckShape(path); !errors.Is(err, c.want) {
			t.Errorf("CheckShape of a file marked %q: %v, want %v", c.mark, err, c.want)
		}
		if _, err := Open(path, nil, "own_0123456789abcdef"); !errors.Is(err, c.want) {
			t.Errorf("Open of a file marked %q: %v, want %v", c.mark, err, c.want)
		}
	}
}
