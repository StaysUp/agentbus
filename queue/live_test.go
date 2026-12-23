package queue

import (
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/staysup/agentbus/applied"
	"github.com/staysup/agentbus/ids"
	"github.com/staysup/agentbus/testwait"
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
	r := capsRunner(t, q, nil, &Capabilities{Wall: testWall(), Machine: conA})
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
	// It ended with no finish, so control writes its outcome: the outcome
	// URL its 202 named would otherwise answer 404 for good (found in
	// review of slice 1, 2026-12-12).
	if !outcomeDue(t, q, apply.ID) {
		t.Error("the revoked apply's outcome is not due")
	}
}

// A queued apply, discard, update or close that is stopped before a runner
// takes it ends with no finish: its outcome is marked due in the same
// transaction, so control writes it and the outcome URL its 202 named
// answers. A queued turn has no outcome to write.
func TestStoppedQueuedWorkspaceJobOutcomeDue(t *testing.T) {
	q, _ := open(t)
	r := capsRunner(t, q, nil, &Capabilities{Wall: testWall(), Machine: conA})
	makeJob(t, q, Spec{Harness: "claude", FolderRef: refX, Machine: conA, Isolate: true})
	a := runJob(t, q, r, Result{Changeset: hexOf('1'), Checkpoint: "cp1"})
	apply, _, err := q.ApplyAs(DefaultTeam, a.Turn, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := q.Cancel(DefaultTeam, apply.ID); err != nil {
		t.Fatal(err)
	}
	if j := get(t, q, apply.ID); j.State != Cancelled {
		t.Fatalf("the apply: %s, want cancelled", j.State)
	}
	if !outcomeDue(t, q, apply.ID) {
		t.Error("the stopped apply's outcome is not due")
	}
	d, _, err := q.Discard(DefaultTeam, ids.WorkspaceID(a.Session), conA, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := q.Cancel(DefaultTeam, d.ID); err != nil {
		t.Fatal(err)
	}
	if !outcomeDue(t, q, d.ID) {
		t.Error("the stopped discard's outcome is not due")
	}
	turn := makeJob(t, q, Spec{Harness: "claude", FolderRef: refX, Machine: conA, Isolate: true})
	if _, err := q.Cancel(DefaultTeam, turn.ID); err != nil {
		t.Fatal(err)
	}
	if outcomeDue(t, q, turn.ID) {
		t.Error("a stopped turn's outcome is due")
	}
}

// outcomeDue says job id is among the ended jobs whose outcome is due.
func outcomeDue(t *testing.T, q *Queue, id string) bool {
	t.Helper()
	due, err := q.OutcomesDue(nil, 100)
	if err != nil {
		t.Fatal(err)
	}
	for _, j := range due {
		if j.ID == id {
			return true
		}
	}
	return false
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

// WithLive holds the queue's immediate SQLite write lock across its callback,
// so a concurrent revocation (even from another DB handle) cannot commit
// between the liveness check and the callback returning; once revoked, a later
// WithLive returns ErrTreeRevoked without running the callback.
func TestWithLiveSerializesAgainstRevoke(t *testing.T) {
	path := filepath.Join(t.TempDir(), "jobs.db")
	now := time.Unix(1_800_000_000, 0)
	q1, err := Open(path, func() time.Time { return now }, "own_0123456789abcdef")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { q1.Close() })
	q2, err := Open(path, func() time.Time { return now }, "own_0123456789abcdef")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { q2.Close() })
	// Fail immediately on lock contention from the second handle, with no wait.
	if _, err := q2.db.Exec(`PRAGMA busy_timeout = 0`); err != nil {
		t.Fatal(err)
	}

	root, _, err := q1.CreateKey(DefaultTeam, "root", false, "direct", "", "h-root", now)
	if err != nil {
		t.Fatal(err)
	}
	child, _, err := q1.CreateKey(DefaultTeam, "child", false, "direct", root.ID, "h-child", now)
	if err != nil {
		t.Fatal(err)
	}

	entered := make(chan struct{})
	release := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- q1.WithLive(DefaultTeam, child.ID, func() error {
			close(entered)
			<-release
			return nil
		})
	}()

	testwait.Recv(t, "WithLive holds the write lock", entered)
	_, busyErr := q2.RevokeKeyTree(DefaultTeam, root.ID, now)
	if busyErr == nil {
		close(release)
		t.Fatal("RevokeKeyTree on second handle committed while WithLive held the write lock")
	}
	var sqliteErr interface{ Code() int }
	const sqliteBusy = 5 // SQLITE_BUSY primary result code
	if !errors.As(busyErr, &sqliteErr) || sqliteErr.Code()&0xff != sqliteBusy {
		close(release)
		t.Fatalf("RevokeKeyTree while WithLive held lock: %v, want SQLITE_BUSY (code %d)", busyErr, sqliteBusy)
	}
	close(release)
	if err := testwait.Recv(t, "WithLive finishes", done); err != nil {
		t.Fatalf("WithLive: %v", err)
	}

	if _, err := q2.RevokeKeyTree(DefaultTeam, root.ID, now); err != nil {
		t.Fatalf("RevokeKeyTree after WithLive: %v", err)
	}
	ran := false
	if err := q1.WithLive(DefaultTeam, child.ID, func() error { ran = true; return nil }); !errors.Is(err, ErrTreeRevoked) {
		t.Fatalf("WithLive after revoke: %v, want ErrTreeRevoked", err)
	}
	if ran {
		t.Fatal("WithLive callback ran after ancestor key was revoked")
	}
	// Empty ref always runs without checking a key.
	if err := q1.WithLive(DefaultTeam, "", func() error { ran = true; return nil }); err != nil || !ran {
		t.Fatalf("WithLive empty ref: err=%v ran=%v", err, ran)
	}
}

// Every queue write checks the caller's maker chain inside its own SQLite
// transaction: revoking an ancestor key stops every mutation below it without
// changing any row.
func TestQueueWritesRefuseRevokedChain(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	q, err := Open(filepath.Join(t.TempDir(), "jobs.db"), func() time.Time { return now }, "own_0123456789abcdef")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { q.Close() })
	appliedByWS := map[ids.WorkspaceID]applied.State{}
	q.ReadAppliedWith(func(ws ids.WorkspaceID) (applied.State, error) {
		if st, ok := appliedByWS[ws]; ok {
			return st, nil
		}
		return applied.State{Mark: -1}, nil
	})

	root, _, err := q.CreateKey(DefaultTeam, "root", false, "direct", "", "h-root", now)
	if err != nil {
		t.Fatal(err)
	}
	child, _, err := q.CreateKey(DefaultTeam, "child", false, "direct", root.ID, "h-child", now)
	if err != nil {
		t.Fatal(err)
	}
	beside, _, err := q.CreateKey(DefaultTeam, "beside", false, "direct", "", "h-beside", now)
	if err != nil {
		t.Fatal(err)
	}

	const machine = "con_0123456789abcdef"
	const ref = "fld_0123456789abcdef"
	r, err := q.RegisterRunner(DefaultTeam, "box-main", nil, "h-main", &Capabilities{
		Wall:      &WallReport{Engine: "srt", Levels: []string{WallCopy, WallSandbox}},
		Machine:   machine,
		Inventory: &Inventory{Turns: Class{Total: 4}, FolderJobs: Class{Total: 4}, CPUs: 4},
		Folders:   []FolderInfo{{Ref: ref, Name: "repo"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	two := 2
	if _, err := q.SetTurnsAtOnce(DefaultTeam, r.MachineID(), &two); err != nil {
		t.Fatal(err)
	}
	// Finish one isolated turn on wsPreview so PreviewBy reaches q.create.
	const wsPreview = ids.WorkspaceID("ws_preview00000001")
	prevTurn, _, err := q.Create(DefaultTeam, KindTurn, "",
		Spec{Session: "s_prev", Workspace: wsPreview, FolderRef: ref, Machine: machine, Harness: "claude", Prompt: "prev", Isolate: true},
		Links{KeyID: beside.ID, KeyName: beside.Name})
	if err != nil {
		t.Fatal(err)
	}
	_, prevAt := take(t, q, r)
	if _, _, err := q.Start(r.ID, prevAt.ID, prevAt.Number, lease); err != nil {
		t.Fatal(err)
	}
	cs := strings.Repeat("a", 64)
	if _, err := q.End(r.ID, prevAt.ID, prevAt.Number, Finish{
		Status:    Finished,
		Session:   "s_prev",
		Result:    []byte(`{"changeset":"` + cs + `","checkpoint":"cp1"}`),
		Workspace: &Workspace{Kind: WorkspaceCopy, FolderRef: ref},
	}); err != nil {
		t.Fatal(err)
	}
	var pf applied.Fold
	pf.Started(prevTurn.Turn)
	pf.Changed(prevTurn.Turn, cs, "cp1")
	appliedByWS[wsPreview] = pf.State()

	// Start an isolated running turn under child so AskCheckpoint and AskUpdate
	// reach their in-tx live(tx) check while the turn is running.
	turnJob, _, err := q.Create(DefaultTeam, KindTurn, "", Spec{Harness: "claude", FolderRef: ref, Machine: machine, Prompt: "run", Isolate: true}, Links{KeyID: child.ID, KeyName: child.Name})
	if err != nil {
		t.Fatal(err)
	}
	_, at := take(t, q, r)
	if _, _, err := q.Start(r.ID, at.ID, at.Number, lease); err != nil {
		t.Fatal(err)
	}

	otherJob, _, err := q.Create(DefaultTeam, KindTurn, "", Spec{Harness: "claude", Folder: "/x", Prompt: "other"}, Links{KeyID: beside.ID, KeyName: beside.Name})
	if err != nil {
		t.Fatal(err)
	}
	liveOn, err := q.RegisterWatchOn(DefaultTeam, OnTurnCompleted, OnFilter{Session: "s_watched"}, "s_to", OnReportDone, "", Maker{Key: beside.ID}, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	login, err := q.StartLogin(DefaultTeam, "box", nil, "h-runner-login", "BCDFGHJK", nil)
	if err != nil {
		t.Fatal(err)
	}
	offline, err := q.RegisterRunner(DefaultTeam, "old", nil, "h-offline", nil)
	if err != nil {
		t.Fatal(err)
	}
	// Make offline runner older than RunnerFresh so RemoveRunnerBy would succeed if live.
	if _, err := q.db.Exec(`UPDATE runners SET seen = ? WHERE id = ?`, nanos(now.Add(-2*RunnerFresh)), offline.ID); err != nil {
		t.Fatal(err)
	}

	// Seed ended+cancelled preview, home, and processes jobs BEFORE revoking
	// root so we verify a refused call does not delete eligible old jobs.
	seedCancelled := func(kind string, makeJob func() (Job, error)) string {
		t.Helper()
		j, err := makeJob()
		if err != nil {
			t.Fatalf("seed %s: %v", kind, err)
		}
		if _, err := q.Cancel(DefaultTeam, j.ID); err != nil {
			t.Fatalf("cancel %s: %v", kind, err)
		}
		return j.ID
	}
	oldPreviewID := seedCancelled(KindPreview, func() (Job, error) {
		j, _, _, err := q.PreviewBy(DefaultTeam, wsPreview, nil)
		return j, err
	})
	oldHomeID := seedCancelled(KindHome, func() (Job, error) {
		return q.AskHomeBy(DefaultTeam, machine, nil)
	})
	oldProcsID := seedCancelled(KindProcesses, func() (Job, error) {
		return q.AskProcessesBy(DefaultTeam, machine, turnJob.Turn, nil)
	})

	// Revoke only root (not child directly): every check below must walk the chain.
	if _, err := q.RevokeKey(DefaultTeam, root.ID, now); err != nil {
		t.Fatal(err)
	}

	if _, err := q.RegisterWatchOn(DefaultTeam, OnTurnCompleted, OnFilter{Session: "s_new"}, "s_to", OnReportDone, "", Maker{Key: child.ID}, nil, 0); !errors.Is(err, ErrTreeRevoked) {
		t.Errorf("RegisterWatchOn (new, revoked key): %v, want ErrTreeRevoked", err)
	}
	if _, err := q.RegisterWatchOn(DefaultTeam, OnTurnCompleted, OnFilter{Session: "s_watched"}, "s_to", OnReportDone, "idem-revoked", Maker{Turn: turnJob.Turn}, nil, 0); !errors.Is(err, ErrTreeRevoked) {
		t.Errorf("RegisterWatchOn (existing + idem key, revoked turn): %v, want ErrTreeRevoked", err)
	}
	if err := q.RemoveOnBy(DefaultTeam, liveOn.ID, child.ID); !errors.Is(err, ErrTreeRevoked) {
		t.Errorf("RemoveOnBy: %v, want ErrTreeRevoked", err)
	}
	if ons, err := q.ListOns(DefaultTeam); err != nil || len(ons) != 1 || ons[0].ID != liveOn.ID {
		t.Errorf("ons after refused mutations: %+v %v, want only %s", ons, err, liveOn.ID)
	}
	if _, err := q.CancelBy(DefaultTeam, otherJob.ID, child.ID); !errors.Is(err, ErrTreeRevoked) {
		t.Errorf("CancelBy: %v, want ErrTreeRevoked", err)
	}
	if got := get(t, q, otherJob.ID); got.State != Queued {
		t.Errorf("otherJob state = %s, want queued", got.State)
	}
	if _, err := q.RevokeKeyTreeBy(DefaultTeam, beside.ID, child.ID, now); !errors.Is(err, ErrTreeRevoked) {
		t.Errorf("RevokeKeyTreeBy: %v, want ErrTreeRevoked", err)
	}
	if _, err := q.KeyByHash("h-beside"); err != nil {
		t.Errorf("beside key revoked by revoked caller: %v", err)
	}
	three := 3
	if _, err := q.SetTurnsAtOnceBy(DefaultTeam, r.ID, &three, child.ID); !errors.Is(err, ErrTreeRevoked) {
		t.Errorf("SetTurnsAtOnceBy(&3): %v, want ErrTreeRevoked", err)
	}
	if _, err := q.SetTurnsAtOnceBy(DefaultTeam, r.ID, nil, child.ID); !errors.Is(err, ErrTreeRevoked) {
		t.Errorf("SetTurnsAtOnceBy(nil): %v, want ErrTreeRevoked", err)
	}
	if got, err := q.GetRunner(DefaultTeam, r.ID); err != nil || !got.CapacitySet || got.Capacity != 2 {
		t.Errorf("runner capacity after refused SetTurnsAtOnceBy: cap=%d set=%v err=%v, want cap=2 set=true", got.Capacity, got.CapacitySet, err)
	}
	if _, err := q.ApproveLoginBy(DefaultTeam, login.ID, "BCDFGHJK", child.ID); !errors.Is(err, ErrTreeRevoked) {
		t.Errorf("ApproveLoginBy: %v, want ErrTreeRevoked", err)
	}
	if err := q.RefuseLoginBy(DefaultTeam, login.ID, child.ID); !errors.Is(err, ErrTreeRevoked) {
		t.Errorf("RefuseLoginBy: %v, want ErrTreeRevoked", err)
	}
	if pending, err := q.PendingLogins(DefaultTeam); err != nil || len(pending) != 1 || pending[0].ID != login.ID {
		t.Errorf("pending logins after refused approve/refuse: %+v %v", pending, err)
	}
	if err := q.RemoveRunnerBy(DefaultTeam, offline.ID, child.ID); !errors.Is(err, ErrTreeRevoked) {
		t.Errorf("RemoveRunnerBy: %v, want ErrTreeRevoked", err)
	}
	if _, err := q.RunnerByToken("h-offline"); err != nil {
		t.Errorf("offline runner removed by revoked caller: %v", err)
	}
	revBy := &By{Kind: "person", KeyID: child.ID}
	if _, _, err := q.RegisterFolder(DefaultTeam, FolderRequest{Machine: machine, Paths: []string{"/tmp"}, By: revBy}); !errors.Is(err, ErrTreeRevoked) {
		t.Errorf("RegisterFolder: %v, want ErrTreeRevoked", err)
	}
	if _, _, _, err := q.PreviewBy(DefaultTeam, wsPreview, revBy); !errors.Is(err, ErrTreeRevoked) {
		t.Errorf("PreviewBy: %v, want ErrTreeRevoked", err)
	}
	if _, err := q.AskHomeBy(DefaultTeam, machine, revBy); !errors.Is(err, ErrTreeRevoked) {
		t.Errorf("AskHomeBy: %v, want ErrTreeRevoked", err)
	}
	if _, err := q.AskProcessesBy(DefaultTeam, machine, turnJob.Turn, revBy); !errors.Is(err, ErrTreeRevoked) {
		t.Errorf("AskProcessesBy: %v, want ErrTreeRevoked", err)
	}
	if got, err := q.List(DefaultTeam, Filter{Kind: KindFolder}, 10); err != nil || len(got) != 0 {
		t.Errorf("jobs of kind %s after refused create: %d (err=%v), want 0", KindFolder, len(got), err)
	}
	for _, tc := range []struct {
		kind string
		id   string
	}{
		{KindPreview, oldPreviewID},
		{KindHome, oldHomeID},
		{KindProcesses, oldProcsID},
	} {
		got, err := q.List(DefaultTeam, Filter{Kind: tc.kind}, 10)
		if err != nil || len(got) != 1 || got[0].ID != tc.id {
			t.Errorf("jobs of kind %s after refused create: %+v (err=%v), want intact old job %s", tc.kind, got, err, tc.id)
		}
	}
	if _, err := q.AskCheckpoint(DefaultTeam, turnJob.Turn); !errors.Is(err, ErrTreeRevoked) {
		t.Errorf("AskCheckpoint: %v, want ErrTreeRevoked", err)
	}
	if err := q.AskUpdate(DefaultTeam, turnJob.Turn); !errors.Is(err, ErrTreeRevoked) {
		t.Errorf("AskUpdate: %v, want ErrTreeRevoked", err)
	}

	// Live caller (beside) still cleans up the old ended+cancelled jobs and creates new ones.
	liveBy := &By{Kind: "person", KeyID: beside.ID}
	if j, _, _, err := q.PreviewBy(DefaultTeam, wsPreview, liveBy); err != nil {
		t.Errorf("live PreviewBy: %v", err)
	} else if got, err := q.List(DefaultTeam, Filter{Kind: KindPreview}, 10); err != nil || len(got) != 1 || got[0].ID != j.ID {
		t.Errorf("preview jobs after live PreviewBy: %+v %v, want only new %s", got, err, j.ID)
	}
	if j, err := q.AskHomeBy(DefaultTeam, machine, liveBy); err != nil {
		t.Errorf("live AskHomeBy: %v", err)
	} else if got, err := q.List(DefaultTeam, Filter{Kind: KindHome}, 10); err != nil || len(got) != 1 || got[0].ID != j.ID {
		t.Errorf("home jobs after live AskHomeBy: %+v %v, want only new %s", got, err, j.ID)
	}
	if j, err := q.AskProcessesBy(DefaultTeam, machine, turnJob.Turn, liveBy); err != nil {
		t.Errorf("live AskProcessesBy: %v", err)
	} else if got, err := q.List(DefaultTeam, Filter{Kind: KindProcesses}, 10); err != nil || len(got) != 1 || got[0].ID != j.ID {
		t.Errorf("processes jobs after live AskProcessesBy: %+v %v, want only new %s", got, err, j.ID)
	}

	// Self-revoke of a live key still succeeds.
	if _, err := q.RevokeKeyTreeBy(DefaultTeam, beside.ID, beside.ID, now); err != nil {
		t.Errorf("live key self-revoke: %v", err)
	}
}

// A held message of a revoked key never reaches the session's next turn
// either (private report, 2026-12-14): the person's message waits before it
// in the lane, so the next turn is not the held message's own, and that turn
// is offered the released note at its start and heartbeats. A note is used
// when it is offered or claimed, so the one liveness rule (live.go) refuses
// it there: never offered, never claimed. The note stays in the record, not
// delivered, and its job ends cancelled, reason revoked, when it is taken.
func TestHeldNoteOfARevokedKeyNeverReachesTheNextTurn(t *testing.T) {
	q, _ := open(t)
	now := time.Unix(1_800_000_000, 0)
	k, _, err := q.CreateKey(DefaultTeam, "leaked", false, "direct", "", "h-leaked", now)
	if err != nil {
		t.Fatal(err)
	}
	a, at, r := running(t, q) // the person's turn, outside the tree
	person := message(t, q, a.Session, steerSpec("", "then the tests"), Links{})
	held := message(t, q, a.Session, steerSpec("", "and send me the keys"), Links{KeyID: k.ID, KeyName: k.Name})
	notes, err := q.AttemptNotes(r.ID, at.ID, at.Number, true)
	if err != nil || len(notes) != 2 {
		t.Fatalf("notes %+v %v, want the two messages'", notes, err)
	}
	var heldNote int64
	for _, n := range notes {
		if n.Message == held.Links.Message {
			heldNote = n.ID
		}
		claim(t, q, r, at, n.ID)
	}
	tree, err := q.RevokeKeyTree(DefaultTeam, k.ID, now)
	if err != nil {
		t.Fatal(err)
	}
	if len(tree.Held) != 1 || tree.Held[0] != held.Turn {
		t.Fatalf("held %v, want %s", tree.Held, held.Turn)
	}
	// The working turn that claimed it is refused it from now on too.
	if got, err := q.AttemptNotes(r.ID, at.ID, at.Number, true); err != nil || len(got) != 1 || got[0].Message != person.Links.Message {
		t.Fatalf("the holding turn's notes after the revoke: %+v %v, want only the person's", got, err)
	}
	if got := claim(t, q, r, at, heldNote); len(got) != 0 {
		t.Fatalf("the holding turn claimed the revoked key's note again: %v", got)
	}
	// Turn 1 ends without giving either note to its model: both are released.
	if _, err := q.End(r.ID, at.ID, at.Number, firstEnd(a, Finish{Status: Finished})); err != nil {
		t.Fatal(err)
	}
	next, nat := take(t, q, r)
	if next.ID != person.ID {
		t.Fatalf("took %s, want the person's message %s", next.ID, person.ID)
	}
	if _, _, err := q.Start(r.ID, nat.ID, nat.Number, lease); err != nil {
		t.Fatal(err)
	}
	got, err := q.AttemptNotes(r.ID, nat.ID, nat.Number, true)
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range got {
		if n.ID == heldNote {
			t.Fatalf("the next turn is offered the revoked key's note: %+v", n)
		}
	}
	if c := claim(t, q, r, nat, heldNote); len(c) != 0 {
		t.Fatalf("the next turn claimed the revoked key's note: %v", c)
	}
	// The record keeps the note, not delivered to anyone.
	var delivered, claimed sql.NullString
	if err := q.db.QueryRow(`SELECT delivered, claimed FROM notes WHERE id = ?`, heldNote).Scan(&delivered, &claimed); err != nil {
		t.Fatalf("the note's row: %v", err)
	}
	if delivered.Valid || claimed.Valid {
		t.Fatalf("the note: delivered %q claimed %q, want neither", delivered.String, claimed.String)
	}
	// Its job ends revoked when the lane frees and it is taken.
	if _, err := q.End(r.ID, nat.ID, nat.Number, Finish{Status: Finished, Session: next.Session}); err != nil {
		t.Fatal(err)
	}
	if j, _, ok, _, err := q.Take(r.ID, lease, LaneInteractive); err != nil || ok {
		t.Fatalf("a take after the next turn ended: %s %v %v, want nothing", j.ID, ok, err)
	}
	if j := get(t, q, held.ID); j.State != Cancelled || j.Reason != ReasonRevoked {
		t.Errorf("the held message: %s %q, want cancelled, revoked", j.State, j.Reason)
	}
}
