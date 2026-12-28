package queue

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/staysup/agentbus/policy"
)

// keysQueue is a queue with its root key, as control has one once it started.
func keysQueue(t *testing.T) *Queue {
	t.Helper()
	q, err := openRooted(filepath.Join(t.TempDir(), "jobs.db"), nil, "own_0123456789abcdef")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { q.Close() })
	return q
}

// Any key may be revoked, the last one too: a leaked key can always be shut
// off. A queue that had keys still says so with all of them revoked, so no
// start makes a new first key behind the person's back.
func TestKeysKeepOnlyHashesAndAnyIsRevoked(t *testing.T) {
	q, err := Open(filepath.Join(t.TempDir(), "jobs.db"), nil, "own_0123456789abcdef")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { q.Close() })
	now := time.Unix(1_800_000_000, 0)
	if has, err := q.HasKeys(DefaultTeam); err != nil || has {
		t.Fatalf("a new queue has keys: %v %v", has, err)
	}
	root, _, err := q.CreateKey(DefaultTeam, "first key", false, policy.Spec{}, "", "hash-root", now)
	if err != nil {
		t.Fatal(err)
	}
	one, _, err := q.CreateKey(DefaultTeam, "one", false, policy.Spec{}, "", "hash-one", now.Add(time.Second))
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := q.CreateKey(DefaultTeam, "bad\nname", false, policy.Spec{}, "", "hash-x", now); !errors.Is(err, ErrKeyName) {
		t.Errorf("a name with a line break: %v", err)
	}
	if k, err := q.KeyByHash("hash-one"); err != nil || k.ID != one.ID {
		t.Fatalf("the key by its hash: %v", err)
	}
	two, _, err := q.CreateKey(DefaultTeam, "two", false, policy.Spec{}, "", "hash-two", now.Add(2*time.Second))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := q.RevokeKey(DefaultTeam, one.ID, now); err != nil {
		t.Fatal(err)
	}
	if _, err := q.KeyByHash("hash-one"); !errors.Is(err, ErrNotFound) {
		t.Errorf("a revoked key is found: %v", err)
	}
	if err := q.KeyUsed(two.ID, now.Add(90*time.Second)); err != nil {
		t.Fatal(err)
	}
	ks := personKeys(t, q)
	if len(ks) != 2 || ks[0].ID != root.ID || ks[0].MadeBy != "" || ks[1].ID != two.ID || ks[1].MadeBy != root.ID || ks[1].LastUsed == nil || !ks[1].LastUsed.Equal(now.Add(time.Minute).UTC()) {
		t.Fatalf("list %+v", ks)
	}
	// The root goes too, and with it every key, the agents' among them.
	if _, err := q.RevokeKey(DefaultTeam, root.ID, now); err != nil {
		t.Fatalf("revoke the root: %v", err)
	}
	if _, err := q.KeyByHash("hash-two"); !errors.Is(err, ErrNotFound) {
		t.Errorf("a key below the revoked root is found: %v", err)
	}
	if ks, err := q.Keys(DefaultTeam); err != nil || len(ks) != 0 {
		t.Errorf("keys with every one revoked: %+v %v", ks, err)
	}
	if has, _ := q.HasKeys(DefaultTeam); !has {
		t.Error("a queue that had keys says it has none")
	}
}

// Sign-ins never pile up: past MaxSignInKeys the one used longest ago goes,
// and a key the person made is never revoked by a sign-in.
func TestSignInKeysArePruned(t *testing.T) {
	q := keysQueue(t)
	now := time.Unix(1_800_000_000, 0)
	mine, _, err := q.CreateKey(DefaultTeam, "mine", false, policy.Spec{}, "", "hash-mine", now)
	if err != nil {
		t.Fatal(err)
	}
	var first Key
	for i := 0; i < MaxSignInKeys; i++ {
		k, revoked, err := q.CreateKey(DefaultTeam, "cockpit", true, policy.Spec{}, "", fmt.Sprintf("hash-%d", i), now.Add(time.Duration(i)*time.Second))
		if err != nil || revoked != nil {
			t.Fatalf("sign-in %d: revoked %v err %v", i, revoked, err)
		}
		if i == 0 {
			first = k
		}
	}
	_, revoked, err := q.CreateKey(DefaultTeam, "cockpit", true, policy.Spec{}, "", "hash-more", now.Add(time.Hour))
	if err != nil || revoked == nil || revoked.ID != first.ID {
		t.Fatalf("one sign-in past the bound revoked %+v, want the oldest; err %v", revoked, err)
	}
	if _, err := q.KeyByHash("hash-mine"); err != nil {
		t.Errorf("the person's own key was revoked: %v (%s)", err, mine.ID)
	}
}

// A key used in the minute the other sign-ins were made is not the one used
// longest ago: its use is kept to the minute, and so is their making. An
// eleventh sign-in revokes one never used, not the key in use.
func TestSignInKeepsAKeyUsedInTheMinuteOthersWereMade(t *testing.T) {
	q := keysQueue(t)
	minute := time.Unix(1_800_000_000, 0) // on a minute
	var keys []Key
	for i := 0; i < MaxSignInKeys; i++ {
		k, _, err := q.CreateKey(DefaultTeam, "cockpit", true, policy.Spec{}, "", fmt.Sprintf("hash-%d", i), minute.Add(time.Duration(10+i)*time.Second))
		if err != nil {
			t.Fatal(err)
		}
		keys = append(keys, k)
	}
	if err := q.KeyUsed(keys[0].ID, minute.Add(40*time.Second)); err != nil {
		t.Fatal(err)
	}
	_, revoked, err := q.CreateKey(DefaultTeam, "cockpit", true, policy.Spec{}, "", "hash-more", minute.Add(50*time.Second))
	if err != nil || revoked == nil {
		t.Fatalf("one sign-in past the bound revoked %+v, err %v", revoked, err)
	}
	if revoked.ID != keys[1].ID {
		t.Fatalf("the eleventh sign-in revoked %s; want %s, the first of the nine never used, not %s, the key in use", revoked.ID, keys[1].ID, keys[0].ID)
	}
	if _, err := q.KeyByHash("hash-0"); err != nil {
		t.Errorf("the key in use was revoked: %v", err)
	}
}

// A key's making counts as its first use: a key made just now and not used
// yet stays, and the key used longest ago, in an earlier minute, goes.
func TestSignInKeepsAKeyJustMade(t *testing.T) {
	q := keysQueue(t)
	now := time.Unix(1_800_000_000, 0)
	var keys []Key
	for i := 0; i < MaxSignInKeys-1; i++ {
		k, _, err := q.CreateKey(DefaultTeam, "cockpit", true, policy.Spec{}, "", fmt.Sprintf("hash-%d", i), now.Add(-time.Hour+time.Duration(i)*time.Second))
		if err != nil {
			t.Fatal(err)
		}
		if err := q.KeyUsed(k.ID, now.Add(-30*time.Minute+time.Duration(i)*time.Minute)); err != nil {
			t.Fatal(err)
		}
		keys = append(keys, k)
	}
	fresh, _, err := q.CreateKey(DefaultTeam, "cockpit", true, policy.Spec{}, "", "hash-fresh", now.Add(5*time.Second))
	if err != nil {
		t.Fatal(err)
	}
	_, revoked, err := q.CreateKey(DefaultTeam, "cockpit", true, policy.Spec{}, "", "hash-more", now.Add(20*time.Second))
	if err != nil || revoked == nil {
		t.Fatalf("one sign-in past the bound revoked %+v, err %v", revoked, err)
	}
	if revoked.ID != keys[0].ID {
		t.Fatalf("the eleventh sign-in revoked %s; want %s, used longest ago, and never %s, made just now", revoked.ID, keys[0].ID, fresh.ID)
	}
}

// With MaxKeys keys of the person's own, one more is refused, but a sign-in
// still gets its key: agentbus open is the way back in whatever else there
// is (found in review, 2026-12-09).
func TestSignInPassesTheKeyLimit(t *testing.T) {
	q := keysQueue(t)
	now := time.Unix(1_800_000_000, 0)
	for i := 1; i < MaxKeys; i++ { // the root is one
		if _, _, err := q.CreateKey(DefaultTeam, "tool", false, policy.Spec{}, "", fmt.Sprintf("hash-tool-%d", i), now); err != nil {
			t.Fatalf("key %d: %v", i, err)
		}
	}
	if _, _, err := q.CreateKey(DefaultTeam, "tool", false, policy.Spec{}, "", "hash-tool-more", now); !errors.Is(err, ErrTooManyKeys) {
		t.Fatalf("one key past MaxKeys: %v, want ErrTooManyKeys", err)
	}
	if _, _, err := q.CreateKey(DefaultTeam, "cockpit", true, policy.Spec{}, "", "hash-signin", now); err != nil {
		t.Fatalf("a sign-in with MaxKeys keys: %v", err)
	}
}

// A key is made through a maker key only while that key is not revoked: the
// check is in the insert's transaction, so a revoke in flight wins. No
// maker (up, agentbus open's socket, a Direct turn) is never refused for
// it, and an unknown maker is (found in review, 2026-12-09).
func TestCreateKeyNeedsALiveMaker(t *testing.T) {
	q := keysQueue(t)
	now := time.Unix(1_800_000_000, 0)
	maker, _, err := q.CreateKey(DefaultTeam, "maker", false, policy.Spec{}, "", "h-maker", now)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := q.CreateKey(DefaultTeam, "child", false, policy.Spec{}, maker.ID, "h-child", now); err != nil {
		t.Fatalf("through a live maker: %v", err)
	}
	if _, err := q.RevokeKey(DefaultTeam, maker.ID, now); err != nil {
		t.Fatal(err)
	}
	for _, signIn := range []bool{false, true} {
		name := "late"
		if signIn {
			name = "cockpit, Dec 9"
		}
		if _, _, err := q.CreateKey(DefaultTeam, name, signIn, policy.Spec{}, maker.ID, fmt.Sprintf("h-late-%v", signIn), now); !errors.Is(err, ErrMakerRevoked) {
			t.Errorf("sign-in %v through a revoked maker: %v, want ErrMakerRevoked", signIn, err)
		}
	}
	if _, _, err := q.CreateKey(DefaultTeam, "ghost", false, policy.Spec{}, "key_0000000000000000", "h-ghost", now); !errors.Is(err, ErrMakerRevoked) {
		t.Errorf("through no such key: %v, want ErrMakerRevoked", err)
	}
	if _, _, err := q.CreateKey(DefaultTeam, "nobody", false, policy.Spec{}, "", "h-nobody", now); err != nil {
		t.Errorf("with no maker: %v", err)
	}
	ks, err := q.Keys(DefaultTeam)
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range ks {
		if k.Name == "late" || k.Name == "ghost" || strings.HasPrefix(k.Name, "cockpit") {
			t.Errorf("a key made through a revoked or unknown maker: %+v", k)
		}
	}
}

// A name that starts with the word cockpit is for the cockpit's sign-in keys
// only: a key made another way cannot pass for a browser's sign-in, in any
// case. Other words that start the same are fine (found in review,
// 2026-12-09).
func TestSignInNamesAreReserved(t *testing.T) {
	q := keysQueue(t)
	now := time.Unix(1_800_000_000, 0)
	for i, name := range []string{"cockpit", "cockpit, Chrome, Dec 9", "Cockpit, Dec 9", "COCKPIT x"} {
		if _, _, err := q.CreateKey(DefaultTeam, name, false, policy.Spec{}, "", fmt.Sprintf("h-r%d", i), now); !errors.Is(err, ErrKeyNameReserved) {
			t.Errorf("%q made another way: %v, want ErrKeyNameReserved", name, err)
		}
	}
	for i, name := range []string{"cockpits", "cockpit-ops", "my cockpit", "deploy"} {
		if _, _, err := q.CreateKey(DefaultTeam, name, false, policy.Spec{}, "", fmt.Sprintf("h-o%d", i), now); err != nil {
			t.Errorf("%q: %v", name, err)
		}
	}
	if _, _, err := q.CreateKey(DefaultTeam, "cockpit, Safari, Dec 9", true, policy.Spec{}, "", "h-s", now); err != nil {
		t.Errorf("a sign-in's own name: %v", err)
	}
	if _, _, err := q.CreateKey(DefaultTeam, "deploy", true, policy.Spec{}, "", "h-s2", now); !errors.Is(err, ErrKeyName) {
		t.Errorf("a sign-in key not named for the cockpit: %v", err)
	}
}

// KeyHashes lists every key's hash, a revoked key's too.
func TestKeyHashesIncludeRevoked(t *testing.T) {
	q := keysQueue(t)
	now := time.Unix(1_800_000_000, 0)
	k, _, err := q.CreateKey(DefaultTeam, "one", false, policy.Spec{}, "", "hash-one", now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := q.RevokeKey(DefaultTeam, k.ID, now); err != nil {
		t.Fatal(err)
	}
	got, err := q.KeyHashes(DefaultTeam)
	if err != nil || len(got) != 2 || got[1] != "hash-one" { // the root's first; an agent's key has none
		t.Fatalf("hashes: %v %v", got, err)
	}
}
