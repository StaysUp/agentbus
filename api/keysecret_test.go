package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/packages/packagestest"
	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/run"
	"github.com/staysup/agentbus/store"
)

// POST /api/v0/keys/{id}/secret replaces the key's secret without ending the
// key, its keys below, its agents' keys or its cockpit sign-ins. The old
// secret is refused with 401 immediately.
// The record carries key.secret_replaced with key_id, key_name and by, never
// either secret.
func TestReplaceKeySecret(t *testing.T) {
	t.Parallel()
	e := newJobsEnv(t)
	parent := makeKeyAs(t, e, token, "parent")
	child := makeKeyAs(t, e, parent.Key, "child")
	sibling := makeKeyAs(t, e, token, "sibling")
	browser := signInWith(t, e, parent.Key)

	// Sibling and child cannot replace parent's secret.
	for name, who := range map[string]string{"sibling": sibling.Key, "child": child.Key} {
		if code, raw := with(t, e, who, "POST", "/api/v0/keys/"+parent.ID+"/secret", ""); code != http.StatusForbidden {
			t.Errorf("%s replaced parent secret: %d %s, want 403", name, code, raw)
		}
	}
	// Agent's own key has no secret.
	code, raw := with(t, e, token, "POST", "/api/v0/agents", packagestest.Agent(`{"name":"Owned","harness":"claude","access":"subscription","mode":"direct"}`))
	var ag struct {
		KeyID string `json:"key_id"`
	}
	if code != http.StatusCreated || json.Unmarshal([]byte(raw), &ag) != nil || ag.KeyID == "" {
		t.Fatalf("create agent: %d %s", code, raw)
	}
	if code, raw := with(t, e, token, "POST", "/api/v0/keys/"+ag.KeyID+"/secret", ""); code != http.StatusBadRequest || !strings.Contains(raw, noSecret) {
		t.Errorf("replace agent key secret: %d %s, want 400", code, raw)
	}

	// Replace parent's secret using parent itself.
	r := e.req(t, "POST", "/api/v0/keys/"+parent.ID+"/secret", nil)
	r.Header.Set("Authorization", "Bearer "+parent.Key)
	rotResp, err := http.DefaultClient.Do(r)
	if err != nil {
		t.Fatal(err)
	}
	defer rotResp.Body.Close()
	if rotResp.StatusCode != http.StatusOK {
		t.Fatalf("replace secret: %d", rotResp.StatusCode)
	}
	if cc := rotResp.Header.Get("Cache-Control"); cc != "no-store" {
		t.Errorf("Cache-Control = %q, want no-store", cc)
	}
	var rotated MadeKey
	if err := json.NewDecoder(rotResp.Body).Decode(&rotated); err != nil {
		t.Fatal(err)
	}
	if rotated.ID != parent.ID || rotated.Name != parent.Name || rotated.Version != parent.Version || rotated.MadeBy != parent.MadeBy || !slices.Equal(rotated.Inherits, parent.Inherits) {
		t.Fatalf("rotated key changed identity: %+v vs %+v", rotated.KeyView, parent.KeyView)
	}
	if rotated.Key == "" || rotated.Key == parent.Key {
		t.Fatalf("rotated secret was empty or unchanged")
	}

	// Old secret refused immediately; new secret, child key and cockpit sign-in keep working.
	if code, _ := with(t, e, parent.Key, "GET", "/api/v0/keys/me", ""); code != http.StatusUnauthorized {
		t.Errorf("old secret still accepted: %d, want 401", code)
	}
	for name, tok := range map[string]string{"new secret": rotated.Key, "child key": child.Key, "cockpit sign-in": browser} {
		if code, raw := with(t, e, tok, "GET", "/api/v0/keys/me", ""); code != http.StatusOK {
			t.Errorf("%s after replace: %d %s, want 200", name, code, raw)
		}
	}

	// Record holds key.secret_replaced without either secret value.
	evs := recorded(t, e, event.KeySecretReplaced)
	if len(evs) != 1 || evs[0].KeyID != parent.ID || evs[0].KeyName != parent.Name || evs[0].By == nil || evs[0].By.KeyID != parent.ID {
		t.Fatalf("key.secret_replaced events: %+v", evs)
	}
	recs, err := e.store.After(0, store.Filter{}, 10000)
	if err != nil {
		t.Fatal(err)
	}
	for _, rec := range recs {
		s := string(rec.Data)
		if strings.Contains(s, parent.Key) || strings.Contains(s, rotated.Key) {
			t.Fatalf("record leaked a secret in %s", rec.Kind)
		}
	}
}

// replaceSecret replaces the secret of key id with bearer tok.
func replaceSecret(t *testing.T, e *env, tok, id string) MadeKey {
	t.Helper()
	code, raw := with(t, e, tok, "POST", "/api/v0/keys/"+id+"/secret", "")
	var m MadeKey
	if code != http.StatusOK || json.Unmarshal([]byte(raw), &m) != nil || m.Key == "" {
		t.Fatalf("replace the secret of %s: %d", id, code)
	}
	return m
}

// The root key replaces its own secret, and a cockpit sign-in of a key asks as
// that key: its own secret and those below it, never one above. A key whose
// lines forbid updateKey replaces none.
func TestWhoReplacesASecretOverTheAPI(t *testing.T) {
	t.Parallel()
	e := newJobsEnv(t)
	root := me(t, e, token)
	k := makeKeyAs(t, e, token, "k")
	browser := signInWith(t, e, k.Key)
	k = replaceSecret(t, e, browser, k.ID)
	if got := me(t, e, k.Key); got.ID != k.ID {
		t.Errorf("the secret a sign-in made opens %s, want %s", got.ID, k.ID)
	}
	if code, raw := with(t, e, browser, "POST", "/api/v0/keys/"+root.ID+"/secret", ""); code != http.StatusNotFound || raw != noKeyBody {
		t.Errorf("a sign-in on the key above: %d %s", code, raw)
	}
	code, raw := with(t, e, token, "POST", "/api/v0/keys", `{"name":"narrow","policy":{"forbid":[{"action":"updateKey"}]}}`)
	var narrow MadeKey
	if code != http.StatusCreated || json.Unmarshal([]byte(raw), &narrow) != nil {
		t.Fatalf("a narrow key: %d", code)
	}
	if code, raw := with(t, e, narrow.Key, "POST", "/api/v0/keys/"+narrow.ID+"/secret", ""); code != http.StatusForbidden || !strings.Contains(raw, "updateKey") {
		t.Errorf("a key that may not updateKey: %d %s", code, raw)
	}
	now := replaceSecret(t, e, token, root.ID)
	if code, _ := with(t, e, token, "GET", "/api/v0/keys/me", ""); code != http.StatusUnauthorized {
		t.Errorf("the root key's old secret: %d, want 401", code)
	}
	if got := me(t, e, now.Key); got.ID != root.ID || now.MadeBy != "" || len(now.Inherits) != 0 {
		t.Errorf("the root key's new secret opens %s, %+v", got.ID, now.KeyView)
	}
}

// A turn asks as its agent's key: it replaces the secret of a key it made, and
// not that of the key that asked for it. The record names the turn.
func TestATurnReplacesASecretAsItsAgentsKey(t *testing.T) {
	t.Parallel()
	e := newJobsEnv(t)
	withAgents(t, e)
	ag := saveAgent(t, e, "POST", "/api/v0/agents", packagestest.Agent(`{"name":"Worker","harness":"claude","access":"subscription","mode":"direct"}`))
	asks := makeKeyAs(t, e, token, "asks")
	sid := e.newSession(t, t.TempDir(), false)
	j := turnJob(t, e, startTurnAs(t, e, asks.Key, sid, ag.ID))
	r, err := e.q.Machine(queue.DefaultTeam, j.Spec.Machine)
	if err != nil {
		t.Fatal(err)
	}
	pinTurn(t, e, r, j.Turn)
	e.api.cfg.RunnerTokens = fakeTurns(e.store, map[string]run.Grant{"tok_turn": {Session: sid, Turn: j.Turn, Root: sid, Agent: ag.ID, InFolder: true}})
	made := makeKeyAs(t, e, "tok_turn", "made")
	now := replaceSecret(t, e, "tok_turn", made.ID)
	if got := me(t, e, now.Key); got.ID != made.ID {
		t.Errorf("the new secret opens %s, want %s", got.ID, made.ID)
	}
	if code, raw := with(t, e, "tok_turn", "POST", "/api/v0/keys/"+asks.ID+"/secret", ""); code != http.StatusForbidden {
		t.Errorf("the turn on the key that asked for it: %d %s, want 403", code, raw)
	}
	evs := recorded(t, e, event.KeySecretReplaced)
	if len(evs) != 1 || evs[0].KeyID != made.ID || evs[0].By == nil || evs[0].By.Turn != j.Turn {
		t.Errorf("key.secret_replaced: %+v", evs)
	}
}

// Two callers with one secret at once: the second is past the door when the
// first replaces it. The first gets the secret in force, the second is told its
// own works no more and is handed none. So is a sign-in that ended in between.
func TestTwoReplacesWithOneSecret(t *testing.T) {
	t.Parallel()
	e := newJobsEnv(t)
	k := makeKeyAs(t, e, token, "k")
	path := "/api/v0/keys/" + k.ID + "/secret"
	var first MadeKey
	rec := serveHooked(t, e, k.Key, "POST", path, "", nil, func() {
		e.api.beforeServe = nil // this call has the same bearer
		first = replaceSecret(t, e, k.Key, k.ID)
	})
	if rec.Code != http.StatusUnauthorized || !strings.Contains(rec.Body.String(), credentialEnded) || strings.Contains(rec.Body.String(), "abp_") {
		t.Errorf("the second: %d, want 401 and no secret", rec.Code)
	}
	if code, _ := with(t, e, first.Key, "GET", "/api/v0/keys/me", ""); code != http.StatusOK {
		t.Errorf("the first's secret: %d, want 200", code)
	}
	browser := signInWith(t, e, first.Key)
	s := me(t, e, browser).SignIn
	rec = serveHooked(t, e, browser, "POST", path, "", nil, func() {
		if code, raw := with(t, e, first.Key, "DELETE", "/api/v0/keys/"+k.ID+"/signins/"+s.ID, ""); code != http.StatusNoContent {
			t.Fatalf("end the sign-in: %d %s", code, raw)
		}
	})
	if rec.Code != http.StatusUnauthorized || strings.Contains(rec.Body.String(), "abp_") {
		t.Errorf("a sign-in that ended: %d, want 401 and no secret", rec.Code)
	}
	if n := len(recorded(t, e, event.KeySecretReplaced)); n != 1 {
		t.Errorf("%d key.secret_replaced, want 1", n)
	}
}

// noRecord is a key store whose record cannot be written while down.
type noRecord struct {
	KeyStore
	down bool
}

func (k *noRecord) SettleDue(page int, write func(queue.Due) error, aside func(queue.Due)) (int, error) {
	if k.down {
		return 0, errors.New("the record cannot be written")
	}
	return k.KeyStore.SettleDue(page, write, aside)
}

// Once the secret is replaced the reply carries it, also when the record cannot
// be written then: the event is still due, and is written once, later.
func TestTheNewSecretIsToldWithNoRecord(t *testing.T) {
	t.Parallel()
	e := newJobsEnv(t)
	root := me(t, e, token)
	keys := &noRecord{KeyStore: e.api.cfg.Keys, down: true}
	e.api.cfg.Keys = keys
	now := replaceSecret(t, e, token, root.ID)
	if got := me(t, e, now.Key); got.ID != root.ID {
		t.Errorf("the new secret opens %s, want %s", got.ID, root.ID)
	}
	if n := len(recorded(t, e, event.KeySecretReplaced)); n != 0 {
		t.Fatalf("%d events with no record", n)
	}
	keys.down = false
	for range 2 {
		if err := e.api.recordKeys(); err != nil {
			t.Fatal(err)
		}
	}
	if evs := recorded(t, e, event.KeySecretReplaced); len(evs) != 1 || evs[0].KeyID != root.ID {
		t.Errorf("events once the record can be written: %+v", evs)
	}
}

// A key above, and a sign-in of the key, still work after a replace. So a second
// one can be done before the first is answered: both answer 200, the later
// secret is in force and the earlier is refused, and the record has both.
func TestTheLaterOfTwoReplacesIsInForce(t *testing.T) {
	t.Parallel()
	for _, who := range []string{"key above", "sign-in"} {
		t.Run(who, func(t *testing.T) {
			t.Parallel()
			e := newJobsEnv(t)
			k := makeKeyAs(t, e, token, "k")
			tok := token
			if who == "sign-in" {
				tok = signInWith(t, e, k.Key)
			}
			keys := &beforeRecord{KeyStore: e.api.cfg.Keys}
			e.api.cfg.Keys = keys
			var later MadeKey
			keys.do = func() { later = replaceSecret(t, e, tok, k.ID) }
			earlier := replaceSecret(t, e, tok, k.ID)
			if got := me(t, e, later.Key); got.ID != k.ID {
				t.Errorf("the later secret opens %q, want %s", got.ID, k.ID)
			}
			if code, _ := with(t, e, earlier.Key, "GET", "/api/v0/keys/me", ""); code != http.StatusUnauthorized {
				t.Errorf("the earlier secret: %d, want 401", code)
			}
			if n := len(recorded(t, e, event.KeySecretReplaced)); n != 2 {
				t.Errorf("%d key.secret_replaced, want 2", n)
			}
		})
	}
}

// beforeRecord is a key store that runs do once, between a change and its record.
type beforeRecord struct {
	KeyStore
	do func()
}

func (k *beforeRecord) SettleDue(page int, write func(queue.Due) error, aside func(queue.Due)) (int, error) {
	if do := k.do; do != nil {
		k.do = nil
		do()
	}
	return k.KeyStore.SettleDue(page, write, aside)
}

// noKeyBody is the answer of every route on a key that is not there.
const noKeyBody = `{"error":"` + noKey + `"}` + "\n"
