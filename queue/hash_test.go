package queue

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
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
	for _, c := range []struct {
		name     string
		firstKey string // "" for a turn made before 0.6.15, with no key
	}{
		{"a turn made before 0.6.15, retried after the upgrade", ""},
		{"a retry sent with another of the person's keys", "laptop"},
	} {
		t.Run(c.name, func(t *testing.T) {
			q, _ := open(t)
			var firstLinks Links
			if c.firstKey != "" {
				firstLinks = keyLinks(t, q, c.firstKey)
			}
			first, created, err := q.CreateTurnLinked(DefaultTeam, "k1", spec, firstLinks, testLimits, nil)
			if err != nil || !created {
				t.Fatalf("first: created %v, %v", created, err)
			}
			retried(t, q, first, spec, keyLinks(t, q, "deploy script"))
		})
	}
}

// Requests that differ only in which of the person's API keys sent them are
// one request: their jobs store the same hash. This reads the stored hash
// itself, since the 0.6.15 comparison in createAt would also find a job whose
// hash still held the key, and hide a key left in the hash.
func TestIdempotencyHashIsTheSameForEveryKey(t *testing.T) {
	spec := Spec{Harness: "claude", Folder: "/x", Prompt: "hi"}
	q, _ := open(t)
	hashes := map[string]string{}
	for _, c := range []struct {
		idem  string
		links Links
	}{
		{"k-none", Links{}},
		{"k-laptop", keyLinks(t, q, "laptop")},
		{"k-script", keyLinks(t, q, "deploy script")},
	} {
		j, created, err := q.CreateTurnLinked(DefaultTeam, c.idem, spec, c.links, testLimits, nil)
		if err != nil || !created {
			t.Fatalf("%s: created %v, %v", c.idem, created, err)
		}
		var h string
		if err := q.db.QueryRow(`SELECT request_hash FROM jobs WHERE id = ?`, j.ID).Scan(&h); err != nil {
			t.Fatal(err)
		}
		hashes[c.idem] = h
	}
	if hashes["k-none"] != hashes["k-laptop"] || hashes["k-laptop"] != hashes["k-script"] {
		t.Fatalf("the same request sent with no key, laptop and deploy script hashes to %v; want one hash", hashes)
	}
}

// compat 0.6.15: drop the keyed hash. A turn job 0.6.15 made is stored under
// the hash of its request with the API key that asked. Its retry still finds
// it now that the key is out of the hash: sent with the same API key, which
// leaving the key out would otherwise refuse, and sent with another.
func TestIdempotencyKeyFindsATurn0615Made(t *testing.T) {
	spec := Spec{Harness: "claude", Folder: "/x", Prompt: "hi"}
	for _, sameKey := range []bool{true, false} {
		name := map[bool]string{true: "retried with the same key", false: "retried with another of the person's keys"}[sameKey]
		t.Run(name, func(t *testing.T) {
			q, _ := open(t)
			laptop := keyLinks(t, q, "laptop")
			first, created, err := q.CreateTurnLinked(DefaultTeam, "k1", spec, laptop, testLimits, nil)
			if err != nil || !created {
				t.Fatalf("first: created %v, %v", created, err)
			}
			// What 0.6.15 hashed for this request, in the layout read off
			// that release, with the key's id and name.
			sum := sha256.Sum256([]byte(`{"kind":"turn","spec":{"agent":"claude","folder":"/x","prompt":"hi"},` +
				`"links":{"key_id":"` + laptop.KeyID + `","key_name":"laptop"}}`))
			if _, err := q.db.Exec(`UPDATE jobs SET request_hash = ? WHERE id = ?`, hex.EncodeToString(sum[:]), first.ID); err != nil {
				t.Fatal(err)
			}
			retry := laptop
			if !sameKey {
				retry = keyLinks(t, q, "deploy script")
			}
			retried(t, q, first, spec, retry)
		})
	}
}

// A turn that waited for its workspace was asked with no folders, and a build
// before this change hashed its API key in too. Its retry comes once the
// workspace is made, names the folders, and may come through another key:
// the request is matched as that build hashed it, with both, and still finds
// the turn. (Before, the key's comparison hashed the folders the retry named,
// so neither comparison matched and the retry got 409.)
func TestIdempotencyKeyFindsAKeyedTurnThatAwaitedItsWorkspace(t *testing.T) {
	spec := Spec{Harness: "claude", FolderRef: "fld_0123456789abcdef", Prompt: "hi"}
	for _, sameKey := range []bool{true, false} {
		name := map[bool]string{true: "retried with the same key", false: "retried with another of the person's keys"}[sameKey]
		t.Run(name, func(t *testing.T) {
			q, _ := open(t)
			laptop := keyLinks(t, q, "laptop")
			first, created, err := q.CreateTurnLinked(DefaultTeam, "k1", spec, laptop, testLimits, nil)
			if err != nil || !created {
				t.Fatalf("first: created %v, %v", created, err)
			}
			// The job as that build left it: asked while the workspace was
			// made (no folders, the key in the hash), then settled
			// (awaits.go): its folders filled in and the check it awaited
			// kept.
			asked := spec
			asked.Awaits = "job_check"
			sb, err := asked.asked().hashBytes()
			if err != nil {
				t.Fatal(err)
			}
			keyed := hashLinks(laptop)
			keyed.KeyID, keyed.KeyName = laptop.KeyID, laptop.KeyName
			h := hashOf(struct {
				Kind     string          `json:"kind"`
				Spec     json.RawMessage `json:"spec"`
				Links    Links           `json:"links"`
				Delivery string          `json:"delivery,omitempty"`
			}{KindTurn, sb, keyed, ""})
			if _, err := q.db.Exec(`UPDATE jobs SET request_hash = ?, spec = json_set(spec, '$.awaited', 'job_check') WHERE id = ?`, h, first.ID); err != nil {
				t.Fatal(err)
			}
			retry := laptop
			if !sameKey {
				retry = keyLinks(t, q, "deploy script")
			}
			retried(t, q, first, spec, retry)
		})
	}
}

// keyLinks saves an API key named name in q and answers links that name it,
// as a turn the person asked for with that key carries them. A key the queue
// does not hold is no live key (live.go), so the tests use saved ones.
func keyLinks(t *testing.T, q *Queue, name string) Links {
	t.Helper()
	k, _, err := q.CreateKey(DefaultTeam, name, false, "direct", "", "hash-"+name, q.now())
	if err != nil {
		t.Fatal(err)
	}
	return Links{KeyID: k.ID, KeyName: k.Name}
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
