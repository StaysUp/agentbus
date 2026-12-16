//go:build integration

package main

// The OpenRouter key set in Settings: pasted once over the API, kept on
// control beside the subscriptions, added by the relay to an OpenRouter
// agent's calls in place of the key in its variable, and never in a reply,
// the service log, the record or the agent's environment. Every key here
// is fake.

import (
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/store"
)

func TestRunnerUsesKeySetInSettings(t *testing.T) {
	t.Parallel()
	const settingsKey = "sk-or-v1-fake-settings-key-0000111122223333"
	ns := startNoSecrets(t)
	ownEnv(t).Setenv("ABTEST_FAKE_STDOUT", `{"type":"result","subtype":"success","result":"done","session_id":"fake-resume-k"}`+"\n")
	var replies []string
	keep := func(s string) { replies = append(replies, s) }

	// Nothing set yet: the list says so, and env_keys already reports the
	// default variable a new openrouter agent reads (OPENROUTER_API_KEY)
	// though no saved agent names it yet, so the new-agent form can say
	// whether it is set.
	code, raw := getAPI(t, ns.server, ns.tok, "/api/v0/subscriptions")
	keep(raw)
	if code != 200 || !strings.Contains(raw, `"openrouter":{"set":false}`) ||
		!strings.Contains(raw, `"OPENROUTER_API_KEY":`) {
		t.Fatalf("before: %d %s", code, raw)
	}
	// A key that cannot be one is refused, and its words quote nothing.
	code, out := sendAPI(t, ns.server, ns.tok, "PUT", "/api/v0/subscriptions/openrouter/key", map[string]any{"key": "has space " + settingsKey})
	if code != http.StatusBadRequest || strings.Contains(out["error"].(string), settingsKey) {
		t.Fatalf("a bad key: %d %v", code, out)
	}
	// A turn token cannot set it.
	code, _ = sendAPI(t, ns.server, "abt_not-a-token", "PUT", "/api/v0/subscriptions/openrouter/key", map[string]any{"key": settingsKey})
	if code != http.StatusUnauthorized {
		t.Fatalf("a wrong token set the key: %d", code)
	}
	code, out = sendAPI(t, ns.server, ns.tok, "PUT", "/api/v0/subscriptions/openrouter/key", map[string]any{"key": " " + settingsKey + "\n"})
	if code != http.StatusNoContent || out != nil {
		t.Fatalf("set: %d %v", code, out)
	}
	code, raw = getAPI(t, ns.server, ns.tok, "/api/v0/subscriptions")
	keep(raw)
	if code != 200 || !strings.Contains(raw, `"openrouter":{"set":true,"set_at":`) {
		t.Fatalf("after: %d %s", code, raw)
	}
	// An agent whose variable is not set anywhere has a key now.
	code, ag := sendAPI(t, ns.server, ns.tok, "POST", "/api/v0/agents", map[string]any{"mode": "direct", "name": "DeepSeek", "harness": "claude",
		"access": "openrouter", "model": "deepseek/deepseek-v4.1-flash", "key_env": "AB_TEST_UNSET_KEY"})
	if code != http.StatusCreated {
		t.Fatalf("create: %d %v", code, ag)
	}
	// Whether a key is available is answered on subscriptions, the one place:
	// the Settings key (api_keys.openrouter) covers this agent, whose key_env
	// is not set in control's environment (env_keys). The harnesses view names
	// the variable (key_env) but no longer carries its state.
	code, raw = getAPI(t, ns.server, ns.tok, "/api/v0/subscriptions")
	keep(raw)
	if code != 200 || !strings.Contains(raw, `"openrouter":{"set":true,"set_at":`) || !strings.Contains(raw, `"AB_TEST_UNSET_KEY":false`) {
		t.Fatalf("subscriptions: %d %s", code, raw)
	}
	code, raw = getAPI(t, ns.server, ns.tok, "/api/v0/harnesses")
	keep(raw)
	if code != 200 || strings.Contains(raw, `"key_set"`) || !strings.Contains(raw, `"key_env"`) {
		t.Fatalf("harnesses: %d %s", code, raw)
	}
	j := queueTurn(t, ns.server, ns.tok, map[string]any{"agent": ag["id"], "folder_ref": ns.ref, "connector": ns.connector, "prompt": "hello"})
	if jj := waitJob(t, ns.server, ns.tok, j.ID); jj.State != queue.Finished {
		t.Fatalf("job %s %s %s", jj.State, jj.Reason, jj.Result)
	}
	if got := ns.or.seen(); len(got) != 1 || got[0] != "/v1/messages Bearer "+settingsKey {
		t.Fatalf("OpenRouter saw %v", got)
	}

	// A key set in Settings wins over the variable the agent names.
	code, envAg := sendAPI(t, ns.server, ns.tok, "POST", "/api/v0/agents", map[string]any{"mode": "direct", "name": "DeepSeek env", "harness": "claude",
		"access": "openrouter", "model": "deepseek/deepseek-v4.1-flash", "key_env": "AB_TEST_OR_KEY"})
	if code != http.StatusCreated {
		t.Fatalf("create: %d %v", code, envAg)
	}
	j2 := queueTurn(t, ns.server, ns.tok, map[string]any{"agent": envAg["id"], "folder_ref": ns.ref, "connector": ns.connector, "prompt": "hello"})
	if jj := waitJob(t, ns.server, ns.tok, j2.ID); jj.State != queue.Finished {
		t.Fatalf("job %s %s %s", jj.State, jj.Reason, jj.Result)
	}
	if got := ns.or.seen(); len(got) != 2 || got[1] != "/v1/messages Bearer "+settingsKey {
		t.Fatalf("OpenRouter saw %v", got)
	}

	// Removed: the variable is read again, as before; the agent whose
	// variable is not set is refused, in words that say where to set it.
	if code, _ := sendAPI(t, ns.server, ns.tok, "DELETE", "/api/v0/subscriptions/openrouter/key", nil); code != http.StatusNoContent {
		t.Fatalf("remove: %d", code)
	}
	code, raw = getAPI(t, ns.server, ns.tok, "/api/v0/subscriptions")
	keep(raw)
	// With the Settings key gone, subscriptions still answers "is a key
	// available" correctly from the environment: the agent keyed only by
	// key_env (AB_TEST_OR_KEY, set where control runs) reads set, and the one
	// whose variable is unset (AB_TEST_UNSET_KEY) reads unset.
	if !strings.Contains(raw, `"openrouter":{"set":false}`) ||
		!strings.Contains(raw, `"AB_TEST_OR_KEY":true`) || !strings.Contains(raw, `"AB_TEST_UNSET_KEY":false`) {
		t.Fatalf("after remove: %s", raw)
	}
	j3 := queueTurn(t, ns.server, ns.tok, map[string]any{"agent": envAg["id"], "folder_ref": ns.ref, "connector": ns.connector, "prompt": "hello"})
	if jj := waitJob(t, ns.server, ns.tok, j3.ID); jj.State != queue.Finished {
		t.Fatalf("job %s %s %s", jj.State, jj.Reason, jj.Result)
	}
	if got := ns.or.seen(); len(got) != 3 || got[2] != "/v1/messages Bearer fake-openrouter-key-for-tests" {
		t.Fatalf("OpenRouter saw %v", got)
	}
	j4 := queueTurn(t, ns.server, ns.tok, map[string]any{"agent": ag["id"], "folder_ref": ns.ref, "connector": ns.connector, "prompt": "hello"})
	if jj := waitJob(t, ns.server, ns.tok, j4.ID); jj.State != queue.Failed || !strings.Contains(string(jj.Result),
		`"refused":"set your OpenRouter key in Settings (Keys), or set AB_TEST_UNSET_KEY where control runs and restart agentbus"`) {
		t.Fatalf("with no key: job %s %s", jj.State, jj.Result)
	}
	if len(ns.or.seen()) != 3 {
		t.Fatalf("a call went out with no key: %v", ns.or.seen())
	}

	// The key is in no reply, no log, no record and no agent's environment.
	for _, r := range replies {
		if strings.Contains(r, settingsKey) {
			t.Fatalf("a reply holds the key: %s", r)
		}
	}
	for _, svc := range []*service{ns.server, ns.runner} {
		recs, _ := svc.store.After(0, store.Filter{}, 100000)
		for _, r := range recs {
			if strings.Contains(string(r.Data), settingsKey) {
				t.Fatalf("the record holds the key: %s", r.Data)
			}
		}
	}
	// The logs' last lines are written once the services have stopped.
	ns.runner.stop()
	ns.server.stop()
	for _, home := range []string{ns.runnerHome, filepath.Dir(ns.report)} {
		filepath.WalkDir(home, func(p string, d fs.DirEntry, err error) error {
			if err == nil && !d.IsDir() {
				if b, _ := os.ReadFile(p); strings.Contains(string(b), settingsKey) {
					t.Fatalf("%s holds the key", p)
				}
			}
			return nil
		})
	}
	// Removed, no file on control holds it: not the service log, not a
	// database, not the subscriptions' folder.
	filepath.WalkDir(ns.serverHome, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		b, _ := os.ReadFile(p)
		if strings.Contains(string(b), settingsKey) {
			t.Fatalf("%s holds the key", p)
		}
		return nil
	})
}
