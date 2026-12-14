package queue

import (
	"errors"
	"fmt"
	"path/filepath"
	"sort"
	"testing"
	"time"

	"github.com/staysup/agentbus/ids"
)

// treeJob makes a turn job with links, as the API makes the person's and an
// agent's.
func treeJob(t *testing.T, q *Queue, l Links) Job {
	t.Helper()
	j, _, err := q.Create(DefaultTeam, KindTurn, "", Spec{Harness: "claude", Folder: "/x", Prompt: "hi"}, l)
	if err != nil {
		t.Fatal(err)
	}
	return j
}

// Revoking a key revokes its tree (his call, 2026-12-10): every key whose
// made_by chain leads to it, through keys and through the turns its keys
// started and those turns asked for, and it hands back the jobs of those
// turns not yet ended, to be stopped. A key or turn outside the tree is
// left alone, and an ended turn is not handed back.
func TestRevokeKeyTreeTakesItsWholeTree(t *testing.T) {
	q := keysQueue(t)
	now := time.Unix(1_800_000_000, 0)
	mk := func(name, madeBy string) Key {
		t.Helper()
		k, _, err := q.CreateKey(DefaultTeam, name, false, "direct", madeBy, "h-"+name, now)
		if err != nil {
			t.Fatal(err)
		}
		return k
	}
	root := mk("root", "")
	other := mk("other", "")
	byKey := mk("by key", root.ID)
	started := treeJob(t, q, Links{KeyID: root.ID, KeyName: root.Name})
	asked := treeJob(t, q, Links{Chain: &Chain{Root: "s_root", Depth: 1, By: started.Turn, BySession: "s_root"}})
	byTurn := mk("by turn", asked.Turn) // a key a Direct turn the tree asked made
	byTurnStarted := treeJob(t, q, Links{KeyID: byTurn.ID, KeyName: byTurn.Name})
	ended := treeJob(t, q, Links{KeyID: byKey.ID, KeyName: byKey.Name})
	if _, err := q.Cancel(DefaultTeam, ended.ID); err != nil {
		t.Fatal(err)
	}
	outside := treeJob(t, q, Links{KeyID: other.ID, KeyName: other.Name})
	outsideKey := mk("outside", outside.Turn)

	tree, err := q.RevokeKeyTree(DefaultTeam, root.ID, now)
	if err != nil {
		t.Fatal(err)
	}
	var below []string
	for _, k := range tree.Below {
		below = append(below, k.Name)
	}
	sort.Strings(below)
	if tree.Key.ID != root.ID || len(below) != 2 || below[0] != "by key" || below[1] != "by turn" {
		t.Fatalf("revoked %s and below it %v, want root, then by key and by turn", tree.Key.Name, below)
	}
	stop := append([]string{}, tree.Stopped...)
	sort.Strings(stop)
	want := []string{started.ID, asked.ID, byTurnStarted.ID}
	sort.Strings(want)
	if len(stop) != len(want) || stop[0] != want[0] || stop[1] != want[1] || stop[2] != want[2] {
		t.Fatalf("jobs to stop %v, want %v", stop, want)
	}
	for _, k := range []Key{root, byKey, byTurn} {
		if _, err := q.KeyByHash("h-" + k.Name); err == nil {
			t.Errorf("%s still works", k.Name)
		}
	}
	for _, k := range []Key{other, outsideKey} {
		if _, err := q.KeyByHash("h-" + k.Name); err != nil {
			t.Errorf("%s, outside the tree, was revoked: %v", k.Name, err)
		}
	}
	if _, err := q.RevokeKeyTree(DefaultTeam, root.ID, now); err != ErrNotFound {
		t.Errorf("a second revoke: %v, want ErrNotFound", err)
	}
}

// A turn that stopped ends nothing (his call, 2026-12-10): a stop is an
// action on running work, so a key made by a stopped turn is made. Only a
// revoked key ends a chain: once the key that started the turn is revoked,
// the turn makes no key, and the key it made before is refused at its use.
func TestKeyMadeByATurnFollowsItsChain(t *testing.T) {
	q := keysQueue(t)
	now := time.Unix(1_800_000_000, 0)
	root, _, err := q.CreateKey(DefaultTeam, "root", false, "direct", "", "h-root", now)
	if err != nil {
		t.Fatal(err)
	}
	j := treeJob(t, q, Links{KeyID: root.ID, KeyName: root.Name})
	if _, _, err := q.CreateKey(DefaultTeam, "live", false, "direct", j.Turn, "h-live", now); err != nil {
		t.Fatalf("a key made by a live turn: %v", err)
	}
	if _, err := q.Cancel(DefaultTeam, j.ID); err != nil {
		t.Fatal(err)
	}
	if _, _, err := q.CreateKey(DefaultTeam, "after stop", false, "direct", j.Turn, "h-after", now); err != nil {
		t.Fatalf("a key made by a stopped turn: %v, want made (a stop revokes nothing)", err)
	}
	if _, err := q.RevokeKey(DefaultTeam, root.ID, now); err != nil {
		t.Fatal(err)
	}
	if _, _, err := q.CreateKey(DefaultTeam, "late", false, "direct", j.Turn, "h-late", now); err != ErrMakerRevoked {
		t.Fatalf("a key made by a turn whose key is revoked: %v, want ErrMakerRevoked", err)
	}
	for _, h := range []string{"h-live", "h-after"} {
		if _, err := q.KeyByHash(h); err != ErrNotFound {
			t.Errorf("%s, made by the turn before its key was revoked: %v, want refused", h, err)
		}
	}
}

// A key made before 0.6.16 has no policy and no maker: the upgrade gives it
// direct, the person's, and no maker, so it works as it did.
func TestKeysMadeBeforePoliciesStayDirect(t *testing.T) {
	const owner ids.OwnerID = "own_0123456789abcdef"
	path := filepath.Join(t.TempDir(), "jobs.db")
	q, err := Open(path, nil, owner)
	if err != nil {
		t.Fatal(err)
	}
	// What 0.6.15 left: no policy or made_by column (nor the index on it),
	// and a key in it.
	if _, err := q.db.Exec(`DROP INDEX api_keys_made_by`); err != nil {
		t.Fatal(err)
	}
	for _, c := range []string{"policy", "made_by"} {
		if _, err := q.db.Exec(`ALTER TABLE api_keys DROP COLUMN ` + c); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := q.db.Exec(`INSERT INTO api_keys (id, team, name, signin, key_hash, created) VALUES (?, ?, ?, 0, ?, ?)`,
		"key_00000000000000aa", DefaultTeam, "old", "h-old", nanos(time.Unix(1_700_000_000, 0))); err != nil {
		t.Fatal(err)
	}
	q.Close()

	q, err = Open(path, nil, owner)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { q.Close() })
	k, err := q.KeyByHash("h-old")
	if err != nil || k.Policy != "direct" || k.MadeBy != "" {
		t.Fatalf("the older key after the upgrade: %+v %v, want direct, made by no one", k, err)
	}
}

// A message the tree sent that a working turn outside it already claimed as
// a note cannot be withdrawn (ErrClaimed): the revoke still revokes the key
// and stops its other turns in the same transaction, and names the message's
// turn as held, never a quiet success.
func TestRevokeKeyTreeNamesAHeldMessage(t *testing.T) {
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
	own := treeJob(t, q, Links{KeyID: k.ID, KeyName: k.Name})
	tree, err := q.RevokeKeyTree(DefaultTeam, k.ID, now)
	if err != nil {
		t.Fatal(err)
	}
	if len(tree.Held) != 1 || tree.Held[0] != held.Turn || len(tree.Stopped) != 1 || tree.Stopped[0] != own.ID {
		t.Fatalf("held %v stopped %v, want held %s, stopped %s", tree.Held, tree.Stopped, held.Turn, own.ID)
	}
	if _, err := q.KeyByHash("h-leaked"); err == nil {
		t.Fatal("the key still works")
	}
	if j := get(t, q, own.ID); j.Ended == nil {
		t.Fatalf("the tree's queued turn: %s, want stopped", j.State)
	}
	if j := get(t, q, a.ID); j.CancelRequested {
		t.Fatal("the person's own turn was stopped")
	}
}

// Work that traces back to a revoked key is not made after the revoke: a
// stopped builder's result, delivered back to the turn that asked for it,
// would start a fresh turn of the tree (found in review, 2026-12-10). The
// refusal reads the same links the tree walks down. Work of another key is
// made as before.
func TestNoWorkUnderARevokedKey(t *testing.T) {
	q := keysQueue(t)
	now := time.Unix(1_800_000_000, 0)
	k, _, err := q.CreateKey(DefaultTeam, "leaked", false, "direct", "", "h-leaked", now)
	if err != nil {
		t.Fatal(err)
	}
	other, _, err := q.CreateKey(DefaultTeam, "other", false, "direct", "", "h-other", now)
	if err != nil {
		t.Fatal(err)
	}
	parent := treeJob(t, q, Links{KeyID: k.ID, KeyName: k.Name})
	builder := treeJob(t, q, Links{Chain: &Chain{Root: "s_root", Depth: 1, By: parent.Turn, BySession: "s_root"}})
	if _, err := q.RevokeKeyTree(DefaultTeam, k.ID, now); err != nil {
		t.Fatal(err)
	}
	spec := Spec{Harness: "claude", Folder: "/x", Prompt: "the result"}
	for name, l := range map[string]Links{
		"the builder's result, delivered": {ResultOf: &ResultOf{Job: builder.ID, Turn: builder.Turn}, Chain: &Chain{Root: "s_root", Depth: 1, By: parent.Turn, BySession: "s_root"}},
		"the builder's own ask":           {Chain: &Chain{Root: "s_root", Depth: 2, By: builder.Turn}},
		"a continuation of the builder":   {Retry: &Retry{Of: builder.Turn, First: builder.Turn, Try: 1}},
		// An on the key registered: its delivery's only link up is made_by.
		"a delivery of an on the key made": {ResultOf: &ResultOf{Job: "job_other", Turn: "t_other"}, MadeBy: k.ID},
	} {
		if _, _, err := q.Create(DefaultTeam, KindTurn, "", spec, l); !errors.Is(err, ErrTreeRevoked) {
			t.Errorf("%s: %v, want ErrTreeRevoked", name, err)
		}
	}
	treeJob(t, q, Links{KeyID: other.ID, KeyName: other.Name})
}

// A sign-in past MaxSignInKeys evicts the oldest sign-in key with its tree,
// as a revoke does: a key it made and a turn that key started go with it.
// Before, only the key itself was revoked, and a later revoke of it found
// nothing (found in review, 2026-12-10).
func TestSignInEvictionTakesTheTree(t *testing.T) {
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
	below, _, err := q.CreateKey(DefaultTeam, "made by the sign-in", false, "direct", oldest.ID, "h-below", now)
	if err != nil {
		t.Fatal(err)
	}
	turn := treeJob(t, q, Links{KeyID: below.ID, KeyName: below.Name})
	_, revoked, err := q.CreateKey(DefaultTeam, "cockpit", true, "direct", "", "h-more", now.Add(time.Hour))
	if err != nil || revoked == nil || revoked.Key.ID != oldest.ID {
		t.Fatalf("the eleventh sign-in evicted %+v, err %v; want the oldest", revoked, err)
	}
	if len(revoked.Below) != 1 || revoked.Below[0].ID != below.ID {
		t.Errorf("evicted with it: %+v, want the key it made", revoked.Below)
	}
	if _, err := q.KeyByHash("h-below"); err == nil {
		t.Error("a key the evicted sign-in made still works")
	}
	if j := get(t, q, turn.ID); j.Ended == nil {
		t.Errorf("a turn of the evicted tree: %s, want stopped", j.State)
	}
}
