package queue

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

// The eviction case, as review found it (2026-12-10): at the sign-in limit,
// a code made by a key below the oldest sign-in key is traded. The trade's
// eviction revokes that oldest key, so the maker is below a revoked key, and
// the new key must not be live, whatever order CreateKey reads things in.
// The key below the oldest lives or goes with it.
func TestEvictedMakersCodeMakesNoLiveKey(t *testing.T) {
	q := keysQueue(t)
	now := time.Unix(1_800_000_000, 0)
	var oldest Key
	for i := 0; i < MaxSignInKeys; i++ {
		k, _, err := q.CreateKey(DefaultTeam, "cockpit", true, "direct", "", fmt.Sprintf("h-sign-%d", i), now.Add(time.Duration(i)*time.Second))
		if err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			oldest = k
		}
	}
	below, _, err := q.CreateKey(DefaultTeam, "below the oldest", false, "direct", oldest.ID, "h-below", now)
	if err != nil {
		t.Fatal(err)
	}
	// The trade of a code below made: a sign-in key, made by below, which
	// evicts the oldest.
	k, revoked, err := q.CreateKey(DefaultTeam, "cockpit", true, "direct", below.ID, "h-traded", now.Add(time.Hour))
	if err == nil {
		if revoked == nil || revoked.Key.ID != oldest.ID {
			t.Fatalf("the trade evicted %+v, want the oldest", revoked)
		}
		if _, err := q.KeyByHash("h-traded"); !errors.Is(err, ErrNotFound) {
			t.Errorf("the key traded from a code below the evicted key works: %+v %v", k, err)
		}
	} else if !errors.Is(err, ErrMakerRevoked) {
		t.Fatalf("the trade: %v, want ErrMakerRevoked or a key that is refused at use", err)
	}
	if _, err := q.KeyByHash("h-traded"); !errors.Is(err, ErrNotFound) {
		t.Errorf("a live key under the evicted key: %v", err)
	}
	// Refused, the trade rolls back with its eviction: the oldest key and
	// the key below it are as they were. Made, the eviction stands, and
	// the key below it is refused at its use.
	_, oldErr := q.KeyByHash("h-sign-0")
	_, belowErr := q.KeyByHash("h-below")
	if (oldErr == nil) != (belowErr == nil) {
		t.Errorf("the oldest key %v and the key below it %v: they live or go together", oldErr, belowErr)
	}
}

// tenLinks is a chain of ten links above its last key, keys and turns in
// turn: root, a turn root started, a key that turn made, and so on. It
// answers the root and the last key's hash, and the last turn.
func tenLinks(tb testing.TB, q *Queue) (root Key, lastHash, lastTurn string) {
	tb.Helper()
	now := time.Unix(1_800_000_000, 0)
	root, _, err := q.CreateKey(DefaultTeam, "root", false, "direct", "", "h-root", now)
	if err != nil {
		tb.Fatal(err)
	}
	key := root
	for i := 0; i < 5; i++ {
		j, _, err := q.Create(DefaultTeam, KindTurn, "", Spec{Harness: "claude", Folder: "/x", Prompt: "hi"}, Links{KeyID: key.ID, KeyName: key.Name})
		if err != nil {
			tb.Fatal(err)
		}
		lastTurn = j.Turn
		lastHash = fmt.Sprintf("h-link-%d", i)
		key, _, err = q.CreateKey(DefaultTeam, fmt.Sprintf("link %d", i), false, "direct", j.Turn, lastHash, now)
		if err != nil {
			tb.Fatal(err)
		}
	}
	return root, lastHash, lastTurn
}

// A key ten links deep, under keys and turns, is refused once its root is
// revoked: only the root is marked, and the walk finds it. New work under
// the chain's last turn is refused too. A key outside the chain still works.
func TestTenLinksDeepIsRefusedWhenItsRootIs(t *testing.T) {
	q := keysQueue(t)
	root, last, lastTurn := tenLinks(t, q)
	beside, _, err := q.CreateKey(DefaultTeam, "beside", false, "direct", "", "h-beside", time.Unix(1_800_000_000, 0))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := q.KeyByHash(last); err != nil {
		t.Fatalf("the deep key before the revoke: %v", err)
	}
	if _, err := q.RevokeKey(DefaultTeam, root.ID, time.Unix(1_800_000_001, 0)); err != nil {
		t.Fatal(err)
	}
	if _, err := q.KeyByHash(last); !errors.Is(err, ErrNotFound) {
		t.Errorf("the key ten links below a revoked root: %v, want refused", err)
	}
	var marked int
	if err := q.db.QueryRow(`SELECT COUNT(*) FROM api_keys WHERE revoked IS NOT NULL`).Scan(&marked); err != nil || marked != 1 {
		t.Errorf("keys marked revoked: %d %v, want only the root", marked, err)
	}
	if _, _, err := q.Create(DefaultTeam, KindTurn, "", Spec{Harness: "claude", Folder: "/x", Prompt: "more"},
		Links{Chain: &Chain{Root: "s_x", Depth: 1, By: lastTurn}}); !errors.Is(err, ErrTreeRevoked) {
		t.Errorf("work asked by the chain's last turn: %v, want ErrTreeRevoked", err)
	}
	if err := q.Live(DefaultTeam, beside.ID); err != nil {
		t.Errorf("a key outside the chain: %v", err)
	}
}

// BenchmarkLiveTenLinks is the walk of a live key ten links deep: the
// longest it takes, since a live chain is read to its top.
func BenchmarkLiveTenLinks(b *testing.B) {
	q, err := Open(b.TempDir()+"/jobs.db", nil, "own_0123456789abcdef")
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { q.Close() })
	_, last, _ := tenLinks(b, q)
	k, err := q.KeyByHash(last)
	if err != nil {
		b.Fatal(err)
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := q.Live(DefaultTeam, k.ID); err != nil {
			b.Fatal(err)
		}
	}
}

// A turn that finished ends nothing (his call, 2026-12-10): a key it made,
// or the sign-in code it made traded after it finished, is made and works.
func TestFinishedTurnsMakingStaysLive(t *testing.T) {
	q, _ := open(t)
	a, at, r := running(t, q)
	if _, err := q.End(r.ID, at.ID, at.Number, firstEnd(a, Finish{Status: Finished})); err != nil {
		t.Fatal(err)
	}
	if j := get(t, q, a.ID); j.Ended == nil {
		t.Fatal("the turn did not end")
	}
	if _, _, err := q.CreateKey(DefaultTeam, "cockpit", true, "direct", a.Turn, "h-after-finish", time.Now()); err != nil {
		t.Fatalf("a key made by a finished turn (its code traded after it ended): %v", err)
	}
	if _, err := q.KeyByHash("h-after-finish"); err != nil {
		t.Errorf("the key made by a finished turn: %v, want live", err)
	}
}

// A stopped coordinator does not cut off what it asked for (his call,
// 2026-12-10): its builder keeps working, and the builder's result is
// delivered back to the coordinator's session as a new turn.
func TestStoppedCoordinatorsBuilderStillDelivers(t *testing.T) {
	q := keysQueue(t)
	now := time.Unix(1_800_000_000, 0)
	k, _, err := q.CreateKey(DefaultTeam, "person", false, "direct", "", "h-person", now)
	if err != nil {
		t.Fatal(err)
	}
	coord := treeJob(t, q, Links{KeyID: k.ID, KeyName: k.Name})
	builder := treeJob(t, q, Links{Chain: &Chain{Root: "s_root", Depth: 1, By: coord.Turn, BySession: "s_root"}})
	if _, err := q.Cancel(DefaultTeam, coord.ID); err != nil {
		t.Fatal(err)
	}
	if err := q.Live(DefaultTeam, builder.Turn); err != nil {
		t.Fatalf("the builder after its coordinator stopped: %v, want live", err)
	}
	if _, _, err := q.Create(DefaultTeam, KindTurn, "", Spec{Harness: "claude", Folder: "/x", Prompt: "the result"},
		Links{ResultOf: &ResultOf{Job: builder.ID, Turn: builder.Turn}, Chain: &Chain{Root: "s_root", Depth: 1, By: coord.Turn}, MadeBy: coord.Turn}); err != nil {
		t.Fatalf("the builder's result, delivered to the stopped coordinator: %v, want made", err)
	}
}

// A job is used when it is taken (live.go): a queued apply a key asked for,
// that key revoked before a runner takes it, never runs. The take ends it,
// cancelled with reason revoked, and hands the runner nothing (found in
// review, 2026-12-12).
func TestQueuedApplyOfARevokedKeyNeverRuns(t *testing.T) {
	q, _ := open(t)
	now := time.Unix(1_800_000_000, 0)
	k, _, err := q.CreateKey(DefaultTeam, "leaked", false, "direct", "", "h-leaked", now)
	if err != nil {
		t.Fatal(err)
	}
	r := capsRunner(t, q, nil, &Capabilities{Wall: testWall(), Connector: conA})
	makeJob(t, q, Spec{Harness: "claude", FolderRef: refX, Machine: conA, Isolate: true})
	a := runJob(t, q, r, Result{Changeset: hexOf('1'), Checkpoint: "cp1"})
	apply, _, err := q.ApplyAs(DefaultTeam, a.Turn, &By{Kind: "person", KeyID: k.ID, KeyName: k.Name})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := q.RevokeKey(DefaultTeam, k.ID, now); err != nil {
		t.Fatal(err)
	}
	if j, _, ok, _, err := q.Take(r.ID, lease, LaneFolders); err != nil || ok {
		t.Fatalf("a take after the key was revoked: %s %v %v, want nothing", j.ID, ok, err)
	}
	if j := get(t, q, apply.ID); j.State != Cancelled || j.Reason != ReasonRevoked {
		t.Errorf("the apply: %s %q, want cancelled, revoked", j.State, j.Reason)
	}
}

// A message a revoke could not withdraw (another turn held it as a note) is
// refused when it is used: released after that turn ends without giving it
// to its model, it is never taken as a turn (found in review, 2026-12-12).
func TestHeldMessageOfARevokedKeyNeverRuns(t *testing.T) {
	q, _ := open(t)
	now := time.Unix(1_800_000_000, 0)
	k, _, err := q.CreateKey(DefaultTeam, "leaked", false, "direct", "", "h-leaked", now)
	if err != nil {
		t.Fatal(err)
	}
	a, at, r := running(t, q) // the person's turn, outside the tree
	held := message(t, q, a.Session, steerSpec("", "and the docs"), Links{KeyID: k.ID, KeyName: k.Name})
	notes, _ := q.AttemptNotes(r.ID, at.ID, at.Number, true)
	for _, n := range notes {
		if n.Message == held.Links.Message {
			claim(t, q, r, at, n.ID)
		}
	}
	tree, err := q.RevokeKeyTree(DefaultTeam, k.ID, now)
	if err != nil {
		t.Fatal(err)
	}
	if len(tree.Held) != 1 || tree.Held[0] != held.Turn {
		t.Fatalf("held %v, want %s", tree.Held, held.Turn)
	}
	// The turn ends without giving the note to its model: it is released.
	if _, err := q.End(r.ID, at.ID, at.Number, firstEnd(a, Finish{Status: Finished})); err != nil {
		t.Fatal(err)
	}
	if j, _, ok, _, err := q.Take(r.ID, lease, LaneInteractive); err != nil || ok {
		t.Fatalf("a take after the held turn ended: %s (%s) %v %v, want nothing", j.ID, j.Turn, ok, err)
	}
	if j := get(t, q, held.ID); j.State != Cancelled || j.Reason != ReasonRevoked {
		t.Errorf("the held message: %s %q, want cancelled, revoked", j.State, j.Reason)
	}
}

// manyTurns copies job tmpl n times in one statement, each with its own id
// and turn, ended (finished history) unless open, and links links: a large
// history made in milliseconds.
func manyTurns(t *testing.T, q *Queue, tmpl Job, n int, links string, open bool) {
	t.Helper()
	rows, err := q.db.Query(`SELECT name FROM pragma_table_info('jobs')`)
	if err != nil {
		t.Fatal(err)
	}
	var cols, vals []string
	for rows.Next() {
		var c string
		if err := rows.Scan(&c); err != nil {
			t.Fatal(err)
		}
		v := c
		switch c {
		case "id":
			v = `'job_big' || i`
		case "turn":
			v = `'t_big' || i`
		case "links":
			v = `?2`
		case "idem_key", "end_seq", "attempt":
			v = `NULL`
		case "state":
			if !open {
				v = `'` + Finished + `'`
			}
		case "ended":
			if !open {
				v = `updated`
			}
		}
		cols, vals = append(cols, c), append(vals, v)
	}
	if err := rows.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := q.db.Exec(`WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < ?3)
		INSERT INTO jobs (`+strings.Join(cols, ", ")+`) SELECT `+strings.Join(vals, ", ")+` FROM jobs, n WHERE jobs.id = ?1`,
		tmpl.ID, links, n); err != nil {
		t.Fatal(err)
	}
}

// A key whose tree holds more turns than SQLite takes parameters in one
// statement (32,766) revokes, and its running turns stop: the tree is read
// by one recursive query with no list (treeCTE). Before, the revoke
// failed and rolled back, and the key kept working (found in review,
// 2026-12-12).
func TestRevokeOfAHugeTreeStopsItsTurns(t *testing.T) {
	q := keysQueue(t)
	now := time.Unix(1_800_000_000, 0)
	k, _, err := q.CreateKey(DefaultTeam, "busy", false, "direct", "", "h-busy", now)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := treeJob(t, q, Links{KeyID: k.ID, KeyName: k.Name})
	manyTurns(t, q, tmpl, 33_000, `{"key_id":"`+k.ID+`"}`, false)
	// One turn deep in the history asks a builder that still runs.
	builder := treeJob(t, q, Links{Chain: &Chain{Root: "s_root", Depth: 1, By: "t_big32999"}})
	tree, err := q.RevokeKeyTree(DefaultTeam, k.ID, now)
	if err != nil {
		t.Fatalf("revoke a tree of 33,000 turns: %v", err)
	}
	stopped := map[string]bool{}
	for _, j := range tree.Stopped {
		stopped[j] = true
	}
	if !stopped[tmpl.ID] || !stopped[builder.ID] || len(tree.Stopped) != 2 {
		t.Errorf("stopped %d jobs, want the key's open turn and the builder", len(tree.Stopped))
	}
	if _, err := q.KeyByHash("h-busy"); !errors.Is(err, ErrNotFound) {
		t.Errorf("the key after its revoke: %v", err)
	}
	if j := get(t, q, builder.ID); j.Ended == nil && !j.CancelRequested {
		t.Errorf("the builder: %s, want stopped", j.State)
	}
}

// Only live keys hold a place under the limit (found in review,
// 2026-12-12): 200 keys made below a root, the root revoked, and new keys
// can be made up to the limit again, then no more.
func TestKeysBelowARevokedKeyHoldNoPlace(t *testing.T) {
	q := keysQueue(t)
	now := time.Unix(1_800_000_000, 0)
	root, _, err := q.CreateKey(DefaultTeam, "root", false, "direct", "", "h-root", now)
	if err != nil {
		t.Fatal(err)
	}
	made := 1
	for ; made < MaxKeys; made++ {
		if _, _, err := q.CreateKey(DefaultTeam, fmt.Sprintf("below %d", made), false, "direct", root.ID, fmt.Sprintf("h-below-%d", made), now); err != nil {
			t.Fatalf("key %d below the root: %v", made, err)
		}
	}
	if _, _, err := q.CreateKey(DefaultTeam, "one too many", false, "direct", "", "h-over", now); !errors.Is(err, ErrTooManyKeys) {
		t.Fatalf("a key past the limit: %v, want ErrTooManyKeys", err)
	}
	if _, err := q.RevokeKey(DefaultTeam, root.ID, now); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < MaxKeys; i++ {
		if _, _, err := q.CreateKey(DefaultTeam, fmt.Sprintf("new %d", i), false, "direct", "", fmt.Sprintf("h-new-%d", i), now); err != nil {
			t.Fatalf("new key %d after the root was revoked: %v, want made", i, err)
		}
	}
	if _, _, err := q.CreateKey(DefaultTeam, "past the limit", false, "direct", "", "h-past", now); !errors.Is(err, ErrTooManyKeys) {
		t.Errorf("a key past the limit of live keys: %v, want ErrTooManyKeys", err)
	}
}
