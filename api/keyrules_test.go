package api

import (
	"encoding/json"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/queue"
)

// PATCH /api/v0/keys/{id} sets a key's rules, and a key reads those above it at
// keys/me and changes none of them. An edit of an older version is refused.
func TestKeyRulesOverTheAPI(t *testing.T) {
	t.Parallel()
	e := newJobsEnv(t)
	withAgents(t, e)
	mid := keyWith(t, e, token, "mid", "")
	low := keyWith(t, e, mid.Key, "low", "")
	read := func(who, id string) (v KeyView) {
		t.Helper()
		code, raw := with(t, e, who, "GET", "/api/v0/keys/"+id, "")
		if code != http.StatusOK || json.Unmarshal([]byte(raw), &v) != nil {
			t.Fatalf("GET %s: %d %s", id, code, raw)
		}
		return v
	}
	patch := func(who, id, body string, want int, says string) {
		t.Helper()
		if code, raw := with(t, e, who, "PATCH", "/api/v0/keys/"+id, body); code != want || !strings.Contains(raw, says) {
			t.Errorf("PATCH %s %.80s: %d %s, want %d saying %q", id, body, code, raw, want, says)
		}
	}
	root := read(token, "me").ID
	patch(token, root, `{"version":1,"rules":"the root's"}`, 200, `"rules":"the root's"`)
	patch(token, mid.ID, `{"version":1,"rules":"mid's"}`, 200, `"version":2`)
	above := []queue.KeyRules{{Key: root, Rules: "the root's"}, {Key: mid.ID, Rules: "mid's"}}
	if v := read(low.Key, "me"); !reflect.DeepEqual(v.RulesAbove, above) || v.Rules != "" {
		t.Errorf("low reads %+v, rules %q", v.RulesAbove, v.Rules)
	}
	if v := read(mid.Key, "me"); !reflect.DeepEqual(v.RulesAbove, above[:1]) || v.Rules != "mid's" {
		t.Errorf("mid reads %+v, rules %q", v.RulesAbove, v.Rules)
	}

	patch(low.Key, mid.ID, `{"version":2,"rules":""}`, 403, "or a key above it")
	patch(low.Key, root, `{"version":2,"rules":""}`, 404, "")
	patch(token, mid.ID, `{"version":1,"rules":"older"}`, 409, `"version":2`)
	patch(token, mid.ID, `{"version":2,"rules":"`+strings.Repeat("x", queue.MaxRules+1)+`"}`, 400, "16384 bytes")
	patch(token, mid.ID, `{"version":2}`, 400, "its whole new rules")
	patch(mid.Key, mid.ID, `{"version":2,"rules":"mid's own"}`, 200, `"rules":"mid's own"`)
	patch(mid.Key, mid.ID, `{"version":3,"policy":{"forbid":[{"action":"delete"}]}}`, 200, `"rules":"mid's own"`)
	above[1].Rules = "mid's own"
	if v := read(low.Key, "me"); !reflect.DeepEqual(v.RulesAbove, above) {
		t.Errorf("after the changes low reads %+v", v.RulesAbove)
	}
	var recorded []string
	for _, ev := range kindEvents(t, e, event.KeyUpdated) {
		if ev.KeyID == mid.ID {
			recorded = append(recorded, ev.KeyRules)
		}
	}
	if !reflect.DeepEqual(recorded, []string{"mid's", "mid's own", "mid's own"}) {
		t.Errorf("key.updated says the rules %q", recorded)
	}
}
