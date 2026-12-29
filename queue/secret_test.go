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

// Replacing a key's secret ends only the old secret credential: the key keeps
// its id, name, policy, version and parent, its keys below (including an
// agent's own), its cockpit sign-ins and all its work go on. The secret row
// lives in signins (kind 'secret') but takes no sign-in slot and never shows
// up in SignIns/CountSignIns/SignInByHash.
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
	// Ending the API secret via EndSignIn is refused.
	var secretID string
	if err := q.db.QueryRow(`SELECT id FROM signins WHERE token_hash = 'h-parent-old'`).Scan(&secretID); err != nil {
		t.Fatalf("secret row not in signins: %v", err)
	}
	if _, err := q.EndSignIn(DefaultTeam, parent.ID, secretID, byRef(parent.ID), nil); !errors.Is(err, ErrNotFound) {
		t.Fatalf("EndSignIn ended an API secret: %v", err)
	}

	// Clear earlier due facts so we inspect only the replacement event.
	if _, err := q.SettleDue(100, func(Due) error { return nil }, nil); err != nil {
		t.Fatal(err)
	}

	actor := json.RawMessage(`{"kind":"person","key_id":"` + root.ID + `"}`)
	replaced, err := q.ReplaceKeySecret(DefaultTeam, parent.ID, byRef(root.ID), "h-parent-new", actor, now.Add(time.Minute))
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

	// Due event is key.secret_replaced (not signin.made) and carries no secret.
	var told []Due
	if _, err := q.SettleDue(100, func(d Due) error { told = append(told, d); return nil }, nil); err != nil {
		t.Fatal(err)
	}
	if len(told) != 1 || told[0].What != DueKeySecretReplaced || told[0].SignIn.Key != parent.ID || told[0].SignIn.KeyName != parent.Name || string(told[0].Actor) != string(actor) {
		t.Fatalf("due = %+v, want one DueKeySecretReplaced for %s by %s", told, parent.ID, actor)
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

// Who may replace a key's secret matches who may change or end the key:
// the key itself (root included) and keys above it. Siblings, children,
// agent keys below, and agent's own keys are refused.
func TestWhoMayReplaceKeySecretAndLegacyRow(t *testing.T) {
	q := keysQueue(t)
	now := time.Unix(1_800_000_000, 0)
	root := testRoot(t, q)
	person := madeKey(t, q, "person", root.ID, policy.Spec{})
	beside := madeKey(t, q, "beside", root.ID, policy.Spec{})
	below := madeKey(t, q, "below", person.ID, policy.Spec{})
	agentKey, err := q.AddAgent("a_owned", json.RawMessage(`{"id":"a_owned"}`), policy.Spec{}, agentrow.Change{Asker: byRef(person.ID), Keys: []string{"a_owned"}}, nil)
	if err != nil {
		t.Fatal(err)
	}

	// Sibling and child cannot replace person's secret.
	for who, by := range map[string]*By{"sibling": byRef(beside.ID), "child": byRef(below.ID)} {
		if _, err := q.ReplaceKeySecret(DefaultTeam, person.ID, by, "h-denied-"+who, nil, now); !errors.Is(err, ErrNotAbove) {
			t.Errorf("%s replaced person's secret: %v, want ErrNotAbove", who, err)
		}
	}
	// Agent's own key has no secret to replace.
	if _, err := q.ReplaceKeySecret(DefaultTeam, agentKey, byRef(person.ID), "h-agent", nil, now); !errors.Is(err, ErrAgentKey) {
		t.Errorf("replaced agent key secret: %v, want ErrAgentKey", err)
	}
	// Key replaces its own secret; root replaces its own secret too.
	if _, err := q.ReplaceKeySecret(DefaultTeam, person.ID, byRef(person.ID), "h-self-new", nil, now); err != nil {
		t.Errorf("key replaced own secret: %v", err)
	}
	if _, err := q.ReplaceKeySecret(DefaultTeam, root.ID, byRef(root.ID), "h-root-new", nil, now); err != nil {
		t.Errorf("root replaced own secret: %v", err)
	}
	if _, err := q.KeyByHash("h-root-new"); err != nil {
		t.Errorf("new root secret failed: %v", err)
	}

	// Pre-0.7.8 row with hash stored in api_keys.key_hash works before rotation
	// and stops working immediately once rotated.
	if _, err := q.db.Exec(`INSERT INTO api_keys (id, team, name, key_hash, created, policy, made_by) VALUES ('key_00000000000000bb', ?, 'legacy', 'h-legacy', ?, '{}', ?)`,
		DefaultTeam, nanos(now), root.ID); err != nil {
		t.Fatal(err)
	}
	if got, err := q.KeyByHash("h-legacy"); err != nil || got.ID != "key_00000000000000bb" {
		t.Fatalf("legacy secret before rotate: %+v %v", got, err)
	}
	if _, err := q.ReplaceKeySecret(DefaultTeam, "key_00000000000000bb", byRef(root.ID), "h-legacy-new", nil, now); err != nil {
		t.Fatalf("rotate legacy key: %v", err)
	}
	if _, err := q.KeyByHash("h-legacy"); !errors.Is(err, ErrNotFound) {
		t.Errorf("legacy secret still worked after rotate: %v", err)
	}
	if _, err := q.KeyByHash("h-legacy-new"); err != nil {
		t.Errorf("new legacy secret failed: %v", err)
	}
	// Revoked key cannot be rotated.
	if _, err := q.RevokeKey(DefaultTeam, below.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := q.ReplaceKeySecret(DefaultTeam, below.ID, byRef(root.ID), "h-revoked", nil, now); !errors.Is(err, ErrNotFound) {
		t.Errorf("rotated revoked key: %v, want ErrNotFound", err)
	}
}
