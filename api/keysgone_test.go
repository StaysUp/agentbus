package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/staysup/agentbus/credentials"
	"github.com/staysup/agentbus/store"
)

// Step 2 of the secret store (0.7.2): PUT and DELETE
// /api/v0/subscriptions/{name}/key are retired. Each answers 410 with the
// route that replaced it, reads no body and keeps nothing: a key sent there
// is neither kept nor recorded nor echoed. GET /api/v0/subscriptions still
// says whether each key is set, read from the secret store. Made-up keys.
func TestOldKeyRoutesRetired(t *testing.T) {
	t.Parallel()
	const sent = "sk-ant-api03-FAKEoldRouteKey0123456789abcdef"
	e, _, _, secrets := modelsEnvKeys(t)
	for _, name := range credentials.KeyNames {
		for _, m := range []string{"PUT", "DELETE"} {
			body := strings.NewReader(`{"key":"` + sent + `"}`)
			resp, raw := do(t, e.req(t, m, "/api/v0/subscriptions/"+name+"/key", body))
			if resp.StatusCode != http.StatusGone || !strings.Contains(raw, "PUT /api/v0/secrets/model/"+name+" ") || strings.Contains(raw, sent) {
				t.Fatalf("%s %s: %d %s", m, name, resp.StatusCode, raw)
			}
		}
	}
	if list, err := secrets.List(); err != nil || len(list) != 0 {
		t.Fatalf("an old route kept a secret: %v %v", list, err)
	}
	recs, _, err := e.store.Page(0, store.Filter{}, 1000, store.PageBytes)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range recs {
		if b, _ := json.Marshal(r); strings.Contains(string(b), sent) {
			t.Fatalf("the record holds the key: %s", b)
		}
	}

	keys := func() SubscriptionList {
		t.Helper()
		resp, raw := do(t, e.req(t, "GET", "/api/v0/subscriptions", nil))
		var l SubscriptionList
		if resp.StatusCode != 200 || json.Unmarshal([]byte(raw), &l) != nil || strings.Contains(raw, "env_keys") {
			t.Fatalf("list: %d %s", resp.StatusCode, raw)
		}
		return l
	}
	if l := keys(); l.APIKeys["anthropic"].Set || len(l.APIKeys) != len(credentials.KeyNames) {
		t.Fatalf("before: %+v", l.APIKeys)
	}
	setModelKey(t, e, "anthropic", sent)
	l := keys()
	if a := l.APIKeys["anthropic"]; !a.Set || a.SetAt == nil || l.APIKeys["openai"].Set {
		t.Fatalf("after: %+v", l.APIKeys)
	}
	resp, raw := do(t, e.req(t, "GET", "/api/v0/subscriptions", nil))
	if resp.StatusCode != 200 || strings.Contains(raw, sent) {
		t.Fatal("the list holds the key")
	}
}
