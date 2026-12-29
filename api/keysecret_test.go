package api

import (
	"bufio"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/store"
)

// POST /api/v0/keys/{id}/secret replaces the key's secret without ending the
// key, its keys below, its agents' keys or its cockpit sign-ins. The old
// secret is refused with 401 immediately and closes its open event stream.
// The record carries key.secret_replaced with key_id, key_name and by, never
// either secret.
func TestReplaceKeySecretAPIAndStream(t *testing.T) {
	t.Parallel()
	e := newJobsEnv(t)
	parent := makeKeyAs(t, e, token, "parent")
	child := makeKeyAs(t, e, parent.Key, "child")
	sibling := makeKeyAs(t, e, token, "sibling")
	browser := signInWith(t, e, parent.Key)

	// Open an event stream using parent's old secret.
	req := e.req(t, "GET", "/api/v0/events", nil)
	req.Header.Set("Authorization", "Bearer "+parent.Key)
	resp, err := http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("open stream: %v %v", resp, err)
	}
	t.Cleanup(func() { resp.Body.Close() })
	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(nil, 1<<20)
	if _, _, err := e.store.Append(event.Event{ID: "evt_before_rot", Kind: "x.before", Time: time.Now().UTC()}); err != nil {
		t.Fatal(err)
	}
	for !strings.Contains(sc.Text(), "x.before") {
		if !sc.Scan() {
			t.Fatalf("stream ended before rotation: %v", sc.Err())
		}
	}

	// Sibling and child cannot replace parent's secret.
	for name, who := range map[string]string{"sibling": sibling.Key, "child": child.Key} {
		if code, raw := with(t, e, who, "POST", "/api/v0/keys/"+parent.ID+"/secret", ""); code != http.StatusForbidden {
			t.Errorf("%s replaced parent secret: %d %s, want 403", name, code, raw)
		}
	}
	// Agent's own key has no secret.
	code, raw := with(t, e, token, "POST", "/api/v0/agents", `{"name":"Owned","harness":"claude","access":"subscription","mode":"direct"}`)
	var ag struct{ KeyID string }
	if code != http.StatusCreated || json.Unmarshal([]byte(raw), &ag) != nil || ag.KeyID == "" {
		t.Fatalf("create agent: %d %s", code, raw)
	}
	if code, raw := with(t, e, token, "POST", "/api/v0/keys/"+ag.KeyID+"/secret", ""); code != http.StatusBadRequest {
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
	if rotated.ID != parent.ID || rotated.Name != parent.Name || rotated.Version != parent.Version || rotated.MadeBy != parent.MadeBy {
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

	// Open event stream on old secret closes before the next event.
	if _, _, err := e.store.Append(event.Event{ID: "evt_after_rot", Kind: "x.after", Time: time.Now().UTC()}); err != nil {
		t.Fatal(err)
	}
	for sc.Scan() {
		if strings.Contains(sc.Text(), "x.after") {
			t.Fatal("old secret's stream received an event after replacement")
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
