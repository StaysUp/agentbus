package queue

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"
	"testing"
)

// The idempotency hash must not change across the 0.6 upgrade that added the
// "machine" key: hashForm writes the machine id under the old "connector" key
// alone, so a request 0.5 created is found again on 0.6 rather than refused as
// a key conflict.
func TestIdempotencyHashStableAcrossMachineKey(t *testing.T) {
	spec := Spec{Harness: "claude", FolderRef: "fld_0123456789abcdef", Machine: "con_a", Prompt: "hi", Isolate: true}
	b, err := spec.asked().hashBytes()
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	if !strings.Contains(s, `"connector":"con_a"`) {
		t.Fatalf("the hash form lacks the old connector key: %s", s)
	}
	if strings.Contains(s, `"machine"`) {
		t.Fatalf("the hash form has the machine key, so the hash changed across the upgrade: %s", s)
	}
	// The connector key keeps its old place, before prompt: the hash is over
	// these bytes, so the order must match 0.5's.
	if strings.Index(s, `"connector"`) > strings.Index(s, `"prompt"`) {
		t.Fatalf("connector must come before prompt, as 0.5 wrote it: %s", s)
	}

	// End to end: a request made with a key is found again by the same key and
	// request, the machine notwithstanding -- not a key conflict.
	q, _ := open(t)
	j1, c1, err := q.Create(DefaultTeam, KindTurn, "idem_1", spec, Links{})
	if err != nil || !c1 {
		t.Fatalf("first create: created=%v err=%v", c1, err)
	}
	j2, c2, err := q.Create(DefaultTeam, KindTurn, "idem_1", spec, Links{})
	if err != nil || c2 || j2.ID != j1.ID {
		t.Fatalf("retry: created=%v id=%s (want %s) err=%v", c2, j2.ID, j1.ID, err)
	}
}

// A turn's idempotency key is held to what was asked, never to which of the
// person's API keys asked: the key is who (Links.KeyID, hashLinks). 0.6.15
// hashed it with the request, so a retry with the same fields was refused as
// a key conflict in two cases: the turn was made before 0.6.15, whose token
// is "first key" after the upgrade, and another of the person's keys sent
// the retry.
func TestIdempotencyHashLeavesOutTheAPIKey(t *testing.T) {
	spec := Spec{Harness: "claude", Folder: "/x", Prompt: "hi"}
	laptop := Links{KeyID: "key_0123456789abcdef", KeyName: "laptop"}
	script := Links{KeyID: "key_fedcba9876543210", KeyName: "deploy script"}
	for _, c := range []struct {
		name         string
		first, retry Links
	}{
		{"a turn made before 0.6.15, retried after the upgrade", Links{}, laptop},
		{"a retry sent with another of the person's keys", laptop, script},
	} {
		t.Run(c.name, func(t *testing.T) {
			q, _ := open(t)
			first, created, err := q.CreateTurnLinked(DefaultTeam, "k1", spec, c.first, testLimits, nil)
			if err != nil || !created {
				t.Fatalf("first: created %v, %v", created, err)
			}
			retried(t, q, first, spec, c.retry)
		})
	}
}

// compat 0.6.15: drop the keyed hash. A turn job 0.6.15 made is stored under
// the hash of its request with the API key that asked. Its retry still finds
// it now that the key is out of the hash: sent with the same API key, which
// leaving the key out would otherwise refuse, and sent with another.
func TestIdempotencyKeyFindsATurn0615Made(t *testing.T) {
	spec := Spec{Harness: "claude", Folder: "/x", Prompt: "hi"}
	laptop := Links{KeyID: "key_0123456789abcdef", KeyName: "laptop"}
	// What 0.6.15 hashed for this request, read off that release.
	sum := sha256.Sum256([]byte(`{"kind":"turn","spec":{"agent":"claude","folder":"/x","prompt":"hi"},` +
		`"links":{"key_id":"key_0123456789abcdef","key_name":"laptop"}}`))
	for _, c := range []struct {
		name  string
		retry Links
	}{
		{"retried with the same key", laptop},
		{"retried with another of the person's keys", Links{KeyID: "key_fedcba9876543210", KeyName: "deploy script"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			q, _ := open(t)
			first, created, err := q.CreateTurnLinked(DefaultTeam, "k1", spec, laptop, testLimits, nil)
			if err != nil || !created {
				t.Fatalf("first: created %v, %v", created, err)
			}
			if _, err := q.db.Exec(`UPDATE jobs SET request_hash = ? WHERE id = ?`, hex.EncodeToString(sum[:]), first.ID); err != nil {
				t.Fatal(err)
			}
			retried(t, q, first, spec, c.retry)
		})
	}
}

// retried sends first's request again under its idempotency key, with links
// naming the key the retry came with. It wants first's job and nothing new,
// still named for the key that made it, and the same idempotency key with
// another prompt still refused.
func retried(t *testing.T, q *Queue, first Job, spec Spec, links Links) {
	t.Helper()
	again, created, err := q.CreateTurnLinked(DefaultTeam, first.IdempotencyKey, spec, links, testLimits, nil)
	if err != nil || created || again.ID != first.ID {
		t.Fatalf("the retry: job %q created %v err %v; want the first job %s and nothing new", again.ID, created, err, first.ID)
	}
	if again.Links.KeyID != first.Links.KeyID || again.Links.KeyName != first.Links.KeyName {
		t.Fatalf("after the retry the job names key %q (%s); want the key that made it, %q (%s)",
			again.Links.KeyName, again.Links.KeyID, first.Links.KeyName, first.Links.KeyID)
	}
	other := spec
	other.Prompt = "something else"
	if _, _, err := q.CreateTurnLinked(DefaultTeam, first.IdempotencyKey, other, links, testLimits, nil); !errors.Is(err, ErrKeyConflict) {
		t.Fatalf("the same idempotency key with another prompt: %v, want ErrKeyConflict", err)
	}
}
