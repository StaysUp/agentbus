package queue

import (
	"encoding/json"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/staysup/agentbus/agentrow"
	"github.com/staysup/agentbus/policy"
)

// Replacing a key's secret ends only the old secret: the key keeps its id,
// name, policy, version and parent, and its keys below (an agent's own among
// them), its cockpit sign-ins and its work go on. The secret in force stays in
// api_keys.key_hash, where 0.7.7 looks for it, and the old one is a row of
// signins that has ended, which 0.7.7 neither takes, lists nor counts.
func TestReplaceKeySecretKeepsKeyTreeAndSignIns(t *testing.T) {
	q := keysQueue(t)
	now := time.Unix(1_800_000_000, 0)
	root := testRoot(t, q)
	parent, err := q.CreateKey(DefaultTeam, "parent", policy.Spec{}, byRef(root.ID), "h-parent-old", now)
	if err != nil {
		t.Fatal(err)
	}
	child := madeKey(t, q, "child", parent.ID, policy.Spec{})
	agentKey, err := q.AddAgent("a_sub", json.RawMessage(`{"id":"a_sub"}`), policy.Spec{}, agentrow.Change{Asker: byRef(parent.ID), Keys: []string{"a_sub"}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	si := signInOf(t, q, byRef(parent.ID), "h-parent-signin", now)
	turn := treeJob(t, q, Links{KeyID: parent.ID, KeyName: parent.Name})

	// The API secret is not listed, counted, or resolved as a cockpit sign-in.
	if _, _, err := q.SignInByHash("h-parent-old"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("API secret resolved as sign-in: %v", err)
	}
	if ss, err := q.SignIns(DefaultTeam, parent.ID, byRef(parent.ID)); err != nil || len(ss) != 1 || ss[0].ID != si.ID {
		t.Fatalf("SignIns = %+v, err=%v; want only cockpit sign-in %s", ss, err, si.ID)
	}
	if n, err := q.CountSignIns(DefaultTeam, []string{parent.ID}); err != nil || n != 1 {
		t.Fatalf("CountSignIns = %d, err=%v; want 1", n, err)
	}
	// Clear earlier due facts so we inspect only the replacement event.
	if _, err := q.SettleDue(100, func(Due) error { return nil }, nil); err != nil {
		t.Fatal(err)
	}

	actor := json.RawMessage(`{"kind":"person","key_id":"` + root.ID + `"}`)
	replaced, err := q.ReplaceKeySecret(DefaultTeam, parent.ID, byRef(root.ID), "", "h-parent-new", actor, now.Add(time.Minute))
	if err != nil {
		t.Fatalf("ReplaceKeySecret: %v", err)
	}
	if replaced.ID != parent.ID || replaced.Name != parent.Name || replaced.Version != parent.Version || replaced.MadeBy != parent.MadeBy {
		t.Fatalf("key identity changed: got %+v, want %+v", replaced, parent)
	}

	// Old secret stops working; new secret works immediately.
	if _, err := q.KeyByHash("h-parent-old"); !errors.Is(err, ErrNotFound) {
		t.Errorf("old secret still worked: %v", err)
	}
	if got, err := q.KeyByHash("h-parent-new"); err != nil || got.ID != parent.ID || len(got.Chain) != 2 {
		t.Errorf("new secret lookup: %+v %v, want %s with chain of 2", got, err, parent.ID)
	}

	var force, id, why string
	var ended int64
	if err := q.db.QueryRow(`SELECT key_hash FROM api_keys WHERE id = ?`, parent.ID).Scan(&force); err != nil || force != "h-parent-new" {
		t.Errorf("api_keys.key_hash = %q, %v; want the new hash", force, err)
	}
	if err := q.db.QueryRow(`SELECT id, COALESCE(ended, 0), ended_why FROM signins WHERE token_hash = 'h-parent-old'`).Scan(&id, &ended, &why); err != nil || ended == 0 || why != SecretReplaced {
		t.Errorf("the old hash's row: ended %d why %q, %v", ended, why, err)
	}
	if _, _, err := q.SignInByHash("h-parent-old"); !errors.Is(err, ErrNotFound) {
		t.Errorf("the old secret opens as a sign-in: %v", err)
	}
	if _, err := q.EndSignIn(DefaultTeam, parent.ID, id, byRef(parent.ID), nil); !errors.Is(err, ErrNotFound) {
		t.Errorf("the old secret's row ended again as a sign-in: %v", err)
	}
	if ss, err := q.SignIns(DefaultTeam, parent.ID, byRef(parent.ID)); err != nil || len(ss) != 1 || ss[0].ID != si.ID {
		t.Errorf("SignIns after the replace = %+v, %v", ss, err)
	}

	// Child key, agent key, cockpit sign-in, and turn all keep working.
	for what, err := range map[string]error{
		"child key": q.Live(DefaultTeam, child.ID),
		"agent key": q.Live(DefaultTeam, agentKey),
		"turn":      q.Live(DefaultTeam, turn.Turn),
	} {
		if err != nil {
			t.Errorf("%s after replace: %v", what, err)
		}
	}
	if _, _, err := q.SignInByHash("h-parent-signin"); err != nil {
		t.Errorf("cockpit sign-in stopped working: %v", err)
	}

	// Both old and new hashes remain pinned for redaction.
	hashes, err := q.KeyHashes(DefaultTeam)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(hashes, "h-parent-old") || !slices.Contains(hashes, "h-parent-new") {
		t.Errorf("KeyHashes missing old/new secret hash: %v", hashes)
	}

	// One fact is due: the end of the old secret, with who asked.
	var told []Due
	if _, err := q.SettleDue(100, func(d Due) error { told = append(told, d); return nil }, nil); err != nil {
		t.Fatal(err)
	}
	if len(told) != 1 || told[0].What != DueSignInEnded || told[0].SignIn.Why != SecretReplaced || told[0].SignIn.Key != parent.ID || told[0].SignIn.KeyName != parent.Name || string(told[0].Actor) != string(actor) {
		t.Fatalf("due = %+v, want one replaced secret of %s by %s", told, parent.ID, actor)
	}

	// Replacing does not consume a cockpit sign-in slot.
	if n, err := q.CountSignIns(DefaultTeam, []string{parent.ID}); err != nil || n != 1 {
		t.Errorf("CountSignIns after replace = %d, err=%v; want 1", n, err)
	}
	for i := 1; i < MaxSignIns; i++ {
		if _, ended, err := q.CreateSignIn(DefaultTeam, "cockpit", byRef(parent.ID), "h-slot-"+string(rune('a'+i)), nil, now.Add(time.Duration(i+2)*time.Minute)); err != nil || ended != nil {
			t.Fatalf("sign-in %d: ended=%+v err=%v", i, ended, err)
		}
	}
	if _, err := q.KeyByHash("h-parent-new"); err != nil {
		t.Errorf("filling MaxSignIns affected the API secret: %v", err)
	}
}

// Who may replace a key's secret is who may change the key: the key itself, the
// root too, and a key above it, each through a cockpit sign-in as well. A key
// beside it or below it may not. A turn asks as its agent's key. A key with no
// secret has none to replace, and a revoked key is not there.
func TestWhoMayReplaceAKeysSecret(t *testing.T) {
	q := keysQueue(t)
	now := time.Unix(1_800_000_000, 0)
	root := testRoot(t, q)
	person := madeKey(t, q, "person", root.ID, policy.Spec{})
	beside := madeKey(t, q, "beside", root.ID, policy.Spec{})
	below := madeKey(t, q, "below", person.ID, policy.Spec{})
	own, err := q.AddAgent("a_owned", json.RawMessage(`{"id":"a_owned"}`), policy.Spec{}, agentrow.Change{Asker: byRef(person.ID), Keys: []string{"a_owned"}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	turn := treeJob(t, q, Links{KeyID: person.ID, KeyName: person.Name}).Turn
	ofTurn := madeKey(t, q, "of the turn", turn, policy.Spec{})
	n := 0
	for _, c := range []struct {
		what, key string
		by        *By
		want      error
	}{
		{"the key itself", person.ID, byRef(person.ID), nil},
		{"the root key itself", root.ID, byRef(root.ID), nil},
		{"a key above", below.ID, byRef(root.ID), nil},
		{"a sign-in of the key", person.ID, through(signInOf(t, q, byRef(person.ID), "s-person", now)), nil},
		{"a sign-in of a key above", below.ID, through(signInOf(t, q, byRef(person.ID), "s-above", now)), nil},
		{"a turn, a key its agent's key made", ofTurn.ID, byRef(turn), nil},
		{"a key beside", person.ID, byRef(beside.ID), ErrNotAbove},
		{"a key below", person.ID, byRef(below.ID), ErrNotAbove},
		{"a sign-in of a key below", person.ID, through(signInOf(t, q, byRef(below.ID), "s-below", now)), ErrNotAbove},
		{"a turn, the key that asked for it", person.ID, byRef(turn), ErrNotAbove},
		{"an agent's own key", own, byRef(person.ID), ErrNoSecret},
		{"no such key", "key_00000000000000ff", byRef(root.ID), ErrNotFound},
	} {
		n++
		hash := "h-new-" + string(rune('a'+n))
		if _, err := q.ReplaceKeySecret(DefaultTeam, c.key, c.by, "", hash, nil, now); !errors.Is(err, c.want) || (c.want == nil) != (err == nil) {
			t.Errorf("%s: %v, want %v", c.what, err, c.want)
		}
		if k, err := q.KeyByHash(hash); (err == nil) != (c.want == nil) || err == nil && k.ID != c.key {
			t.Errorf("%s: the new secret opens %q, %v", c.what, k.ID, err)
		}
	}
	if _, err := q.RevokeKey(DefaultTeam, below.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := q.ReplaceKeySecret(DefaultTeam, below.ID, byRef(root.ID), "", "h-revoked", nil, now); !errors.Is(err, ErrNotFound) {
		t.Errorf("a revoked key: %v, want ErrNotFound", err)
	}
	// A root made by a sign-in after the first was revoked has no secret.
	if _, err := q.RevokeKey(DefaultTeam, root.ID); err != nil {
		t.Fatal(err)
	}
	s := signInOf(t, q, nil, "s-new-root", now)
	if _, err := q.ReplaceKeySecret(DefaultTeam, s.Key, through(s), "", "h-new-root", nil, now); !errors.Is(err, ErrNoSecret) {
		t.Errorf("a root with no secret: %v, want ErrNoSecret", err)
	}
}

// A caller whose own secret or sign-in ended after the door let it in replaces
// nothing: of two with one secret, one wins.
func TestAReplaceNeedsItsCallersCredentialInForce(t *testing.T) {
	q := keysQueue(t)
	now := time.Unix(1_800_000_000, 0)
	root := testRoot(t, q)
	k := madeKey(t, q, "k", root.ID, policy.Spec{})
	below := madeKey(t, q, "below", k.ID, policy.Spec{})
	s := signInOf(t, q, byRef(k.ID), "s-k", now)
	replace := func(id string, by *By, with, hash string) error {
		_, err := q.ReplaceKeySecret(DefaultTeam, id, by, with, hash, nil, now)
		return err
	}
	if err := replace(k.ID, byRef(k.ID), "h-k", "h-1"); err != nil {
		t.Fatal(err)
	}
	if err := replace(k.ID, byRef(k.ID), "h-k", "h-2"); !errors.Is(err, ErrCredentialEnded) {
		t.Errorf("the second with the old secret: %v, want ErrCredentialEnded", err)
	}
	if err := replace(below.ID, byRef(k.ID), "h-k", "h-3"); !errors.Is(err, ErrCredentialEnded) {
		t.Errorf("the old secret on a key below: %v, want ErrCredentialEnded", err)
	}
	if err := replace(below.ID, through(s), "s-k", "h-4"); err != nil {
		t.Errorf("a sign-in: %v", err)
	}
	if _, err := q.EndSignIn(DefaultTeam, k.ID, s.ID, nil, nil); err != nil {
		t.Fatal(err)
	}
	if err := replace(k.ID, through(s), "s-k", "h-5"); !errors.Is(err, ErrCredentialEnded) {
		t.Errorf("a sign-in that ended: %v, want ErrCredentialEnded", err)
	}
	for _, h := range []string{"h-1", "h-4"} {
		if _, err := q.KeyByHash(h); err != nil {
			t.Errorf("%s, handed to its caller, does not work: %v", h, err)
		}
	}
}

// More replaced secrets than one read of the due facts holds are each told once,
// and none stays due.
func TestEachReplacedSecretIsToldOnce(t *testing.T) {
	q := keysQueue(t)
	now := time.Unix(1_800_000_000, 0)
	root := testRoot(t, q)
	if _, err := q.SettleDue(100, func(Due) error { return nil }, nil); err != nil {
		t.Fatal(err)
	}
	for _, h := range []string{"h-1", "h-2", "h-3", "h-4", "h-5"} {
		if _, err := q.ReplaceKeySecret(DefaultTeam, root.ID, byRef(root.ID), "", h, nil, now); err != nil {
			t.Fatal(err)
		}
	}
	told := map[string]bool{}
	if n, err := q.SettleDue(2, func(d Due) error { told[d.ID] = true; return nil }, nil); err != nil || n != 5 || len(told) != 5 {
		t.Errorf("told %d, %d rows, %v; want 5 of 5", n, len(told), err)
	}
	if due, err := q.DueFacts(100); err != nil || len(due) != 0 {
		t.Errorf("still due: %+v %v", due, err)
	}
}
