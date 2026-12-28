//go:build integration

package main

// An OpenCode agent on a provider (harness.Providers) under agentbus up: its
// Chat Completions call goes through the service's /p/<name> path and
// control's relay, which puts the provider's key set in Settings on it. The
// call is recorded with the provider's own
// charge as its cost. The child holds only a placeholder, and the key is in
// no reply, no record and no file but its own. A provider with a key that is
// not set refuses the turn before it starts. Every key here is fake.

import (
	"encoding/json"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/staysup/agentbus/jobs"
	"github.com/staysup/agentbus/store"
)

// chatCall is one call chatVendor received: its method, path and the three
// headers a credential may travel in by AgentBus's own names.
type chatCall struct {
	Method, Path                   string
	Authorization, APIKey, GoogKey string
}

func (c chatCall) line() string { return c.Method + " " + c.Path + " " + c.Authorization }

// chatVendor is a fake Chat Completions API: it keeps each call's path and
// credential headers, and answers with usage carrying xAI's cost_in_usd_ticks.
type chatVendor struct {
	*httptest.Server
	mu    sync.Mutex
	calls []chatCall
}

func newChatVendor(t *testing.T) *chatVendor {
	return newChatVendorAt(t, false)
}

// newChatVendorTLS is newChatVendor over https, for a provider with a key:
// its calls are sent by a credentials.Sender, which trusts only the test root
// a test passes to control.
func newChatVendorTLS(t *testing.T) *chatVendor {
	return newChatVendorAt(t, true)
}

func newChatVendorAt(t *testing.T, useTLS bool) *chatVendor {
	v := &chatVendor{}
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		v.mu.Lock()
		v.calls = append(v.calls, chatCall{
			Method: r.Method, Path: r.URL.Path,
			Authorization: r.Header.Get("Authorization"),
			APIKey:        r.Header.Get("X-Api-Key"),
			GoogKey:       r.Header.Get("X-Goog-Api-Key"),
		})
		v.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"id":"c1","object":"chat.completion","model":"grok-4.7","choices":[{"index":0,`+
			`"message":{"role":"assistant","content":"hello from the fake"},"finish_reason":"stop"}],`+
			`"usage":{"prompt_tokens":100,"completion_tokens":200,"total_tokens":300,"cost_in_usd_ticks":37756000}}`)
	})
	if useTLS {
		v.Server = httptest.NewTLSServer(handler)
	} else {
		v.Server = httptest.NewServer(handler)
	}
	t.Cleanup(v.Close)
	return v
}

func (v *chatVendor) seen() []chatCall {
	v.mu.Lock()
	defer v.mu.Unlock()
	return append([]chatCall(nil), v.calls...)
}

func TestUpProviderKeyOnRecordedCalls(t *testing.T) {
	t.Parallel()
	const xaiKey = "xai-fake-up-key-0000111122223333444455556666"
	cases := []struct {
		provider, model string
		key             string // set in Settings; "" sets none
		token           string // what the provider gets in Authorization
		refused         string // the turn is refused with this, before it starts
	}{
		{provider: "xai", model: "grok-4.7", key: xaiKey, token: "Bearer " + xaiKey},
		{provider: "xai", model: "grok-4.7", refused: "no xAI API key is set on control: set it as the secret model/xai (PUT /api/v0/secrets/model/xai"},
	}
	for _, tc := range cases {
		name := tc.provider
		if tc.refused != "" {
			name += "/no-key"
		}
		t.Run(name, func(t *testing.T) {
			vendor := newChatVendorTLS(t)
			home := t.TempDir()
			self, err := os.Executable()
			if err != nil {
				t.Fatal(err)
			}
			ownEnv(t).Setenv("ABTEST_FAKE_AGENT", "1")
			ownEnv(t).Setenv("OPENCODE_CONFIG_CONTENT", "")
			svc, err := startT(t, config{listen: "127.0.0.1:0", home: home, upstream: mustURL("http://127.0.0.1:1"),
				chatgpt: mustURL("http://127.0.0.1:1"), providers: map[string]*url.URL{tc.provider: mustURL(vendor.URL)}, logf: t.Logf,
				testRoots: certFile(t, vendor.Server),
				lookPath:  func(string) (string, error) { return self, nil }, noReplay: true,
				heartbeat: 100 * time.Millisecond, turnWait: time.Hour})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(svc.stop)
			tok := readToken(t, home)
			if tc.key != "" {
				if code, _ := putSecret(t, svc, tok, "model/"+tc.provider, tc.key); code != http.StatusOK {
					t.Fatalf("set the key: %d", code)
				}
			}
			code, ag := sendAPI(t, svc, tok, "POST", "/api/v0/agents", map[string]any{"mode": "direct", "box": "none", "name": "OpenCode on " + tc.provider,
				"harness": "opencode", "access": tc.provider, "model": tc.model})
			if code != http.StatusCreated {
				t.Fatalf("agent: %d %v", code, ag)
			}
			report, release := filepath.Join(t.TempDir(), "report"), filepath.Join(t.TempDir(), "release")
			ownEnv(t).Setenv("ABTEST_FAKE_OUT", report)
			ownEnv(t).Setenv("ABTEST_FAKE_WAIT", release)
			ownEnv(t).Setenv("ABTEST_FAKE_EXIT", "0")
			code, out, raw := postRun(t, svc, tok, map[string]any{"agent": ag["id"], "folder": t.TempDir(), "prompt": "hi"})
			if tc.refused != "" {
				if code != http.StatusBadRequest || !strings.Contains(raw, tc.refused) {
					t.Fatalf("a turn with no key: %d %s", code, raw)
				}
				if got := vendor.seen(); len(got) != 0 {
					t.Fatalf("the provider was called: %v", got)
				}
				return
			}
			if code != http.StatusAccepted {
				t.Fatalf("turn: %d %s", code, raw)
			}
			session, turn := out["session"].(string), out["turn"].(string)
			waitFor(t, "the running turn's report", func() bool { _, err := os.Stat(report); return err == nil })
			env := envOf(t, report)
			placeholder := env[providerKeyEnv]
			if !strings.HasPrefix(placeholder, jobs.StandInPrefix) {
				t.Fatalf("the agent's placeholder: %q", placeholder)
			}
			// The run's OpenCode config: a provider of its own at the
			// service's path for the provider, reading the placeholder's
			// variable, on the agent's model.
			var cfg struct {
				Provider map[string]struct {
					Options struct{ BaseURL, APIKey string }
				}
				Model string
			}
			if err := json.Unmarshal([]byte(env["OPENCODE_CONFIG_CONTENT"]), &cfg); err != nil {
				t.Fatalf("the run's config: %v", err)
			}
			p := cfg.Provider["agentbus_"+tc.provider]
			if cfg.Model != "agentbus_"+tc.provider+"/"+tc.model || p.Options.APIKey != "{env:"+providerKeyEnv+"}" ||
				!strings.HasSuffix(p.Options.BaseURL, "/s/"+session+"/t/"+turn+"/p/"+tc.provider+"/v1") {
				t.Fatalf("the run's config: %s", env["OPENCODE_CONFIG_CONTENT"])
			}
			req, _ := http.NewRequest("POST", p.Options.BaseURL+"/chat/completions",
				strings.NewReader(`{"model":"`+tc.model+`","messages":[{"role":"user","content":"hi"}]}`))
			req.Header.Set("Authorization", "Bearer "+placeholder)
			req.Header.Set("Content-Type", "application/json")
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			reply, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("the model call: %d %s", resp.StatusCode, reply)
			}
			os.WriteFile(release, nil, 0o600)
			waitClosed(t, svc.store, session)

			if got := vendor.seen(); len(got) != 1 || got[0].line() != "POST /v1/chat/completions "+tc.token {
				t.Fatalf("the provider saw %v", got)
			}
			// Recorded, with the provider's own charge: 37756000 ticks.
			recs, _ := svc.store.After(0, store.Filter{}, 100000)
			var priced int
			for _, r := range recs {
				var e struct {
					Kind, Session string
					CostUSD       *float64 `json:"cost_usd"`
					CostComplete  *bool    `json:"cost_complete"`
				}
				json.Unmarshal(r.Data, &e)
				if e.Kind == "model.responded" && e.Session == session {
					if e.CostUSD == nil || *e.CostUSD != 0.0037756 || e.CostComplete == nil || !*e.CostComplete {
						t.Errorf("model.responded: %s", r.Data)
					}
					priced++
				}
			}
			if priced != 1 {
				t.Fatalf("%d model.responded, want 1", priced)
			}
			// No key in the reply, the agent's environment, the record or a
			// file under the home but its own.
			if strings.Contains(string(reply), tc.key) {
				t.Fatalf("the reply holds the key: %s", reply)
			}
			for name, v := range env {
				if strings.Contains(v, tc.key) {
					t.Fatalf("the agent's %s holds the key", name)
				}
			}
			for _, r := range recs {
				if strings.Contains(string(r.Data), tc.key) {
					t.Fatalf("the record holds the key: %s", r.Data)
				}
			}
			svc.stop() // the log's last lines are written once it has stopped
			filepath.WalkDir(home, func(p string, d fs.DirEntry, err error) error {
				if err != nil || d.IsDir() || strings.HasSuffix(p, filepath.Join(secretsDir, "model."+tc.provider+".json")) {
					return nil
				}
				if b, _ := os.ReadFile(p); strings.Contains(string(b), tc.key) {
					t.Fatalf("%s holds the key", p)
				}
				return nil
			})
		})
	}
}

// A provider added while running, through the API, with control's built-in
// runner: a PUT to /api/v0/providers/{name} makes the provider available, a
// turn on it reaches the fake vendor through /p/<name> with the stand-in as the
// child's credential and the provider's key on the wire, and deleting the
// provider mid-use refuses a later turn on it.
func TestProviderAddedAndRemovedWhileRunning(t *testing.T) {
	// Not parallel: control injects its providers into the process-wide
	// harness and credentials registries, as a running service does.
	const provKey = "sk-fake-provider-key-0000111122223333444455556666"
	vendor := newChatVendorTLS(t)
	home := t.TempDir()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ownEnv(t).Setenv("ABTEST_FAKE_AGENT", "1")
	ownEnv(t).Setenv("OPENCODE_CONFIG_CONTENT", "")
	svc, err := startT(t, config{listen: "127.0.0.1:0", home: home, upstream: mustURL("http://127.0.0.1:1"),
		chatgpt: mustURL("http://127.0.0.1:1"), providers: map[string]*url.URL{}, logf: t.Logf,
		testRoots: certFile(t, vendor.Server),
		lookPath:  func(string) (string, error) { return self, nil }, noReplay: true,
		heartbeat: 100 * time.Millisecond, turnWait: time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(svc.stop)
	tok := readToken(t, home)

	// Add a provider while running, with a secret key.
	code, _ := sendAPI(t, svc, tok, "PUT", "/api/v0/providers/myprovider", map[string]any{
		"label":  "My Provider",
		"url":    vendor.URL,
		"secret": provKey,
	})
	if code != http.StatusOK {
		t.Fatalf("add provider: %d", code)
	}

	// Create an agent using the provider.
	code, ag := sendAPI(t, svc, tok, "POST", "/api/v0/agents", map[string]any{
		"mode":    "direct",
		"name":    "OpenCode on myprovider",
		"harness": "opencode",
		"access":  "myprovider",
		"model":   "grok-4.7",
	})
	if code != http.StatusCreated {
		t.Fatalf("agent: %d %v", code, ag)
	}
	agentID := ag["id"].(string)

	report := filepath.Join(t.TempDir(), "report")
	release := filepath.Join(t.TempDir(), "release")
	ownEnv(t).Setenv("ABTEST_FAKE_OUT", report)
	ownEnv(t).Setenv("ABTEST_FAKE_WAIT", release)
	ownEnv(t).Setenv("ABTEST_FAKE_EXIT", "0")

	// Start a turn.
	code, out, raw := postRun(t, svc, tok, map[string]any{
		"agent": agentID, "folder": t.TempDir(), "prompt": "hi",
	})
	if code != http.StatusAccepted {
		t.Fatalf("turn: %d %s", code, raw)
	}
	session, turn := out["session"].(string), out["turn"].(string)
	waitFor(t, "the running turn's report", func() bool { _, err := os.Stat(report); return err == nil })

	env := envOf(t, report)
	placeholder := env[providerKeyEnv]
	if !strings.HasPrefix(placeholder, jobs.StandInPrefix) {
		t.Fatalf("the agent's placeholder: %q", placeholder)
	}
	if strings.Contains(placeholder, provKey) {
		t.Fatalf("the placeholder holds the real key")
	}

	// The run's OpenCode config names the provider at the service's path.
	var cfg struct {
		Provider map[string]struct {
			Options struct{ BaseURL, APIKey string }
		}
		Model string
	}
	if err := json.Unmarshal([]byte(env["OPENCODE_CONFIG_CONTENT"]), &cfg); err != nil {
		t.Fatalf("the run's config: %v", err)
	}
	p := cfg.Provider["agentbus_myprovider"]
	if !strings.HasSuffix(p.Options.BaseURL, "/s/"+session+"/t/"+turn+"/p/myprovider/v1") {
		t.Fatalf("the run's config: %s", env["OPENCODE_CONFIG_CONTENT"])
	}

	// The child's call reaches the vendor through /p/myprovider.
	req, _ := http.NewRequest("POST", p.Options.BaseURL+"/chat/completions",
		strings.NewReader(`{"model":"grok-4.7","messages":[{"role":"user","content":"hi"}]}`))
	req.Header.Set("Authorization", "Bearer "+placeholder)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	reply, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("the model call: %d %s", resp.StatusCode, reply)
	}

	// The vendor saw the call with the provider's key (relay replaced the
	// stand-in; the child never held the key).
	var sawKey bool
	for _, c := range vendor.seen() {
		if strings.Contains(c.Authorization, provKey) {
			sawKey = true
		}
	}
	if !sawKey {
		t.Fatalf("the vendor saw no call with the provider's key: %v", vendor.seen())
	}

	os.WriteFile(release, nil, 0o600)
	waitClosed(t, svc.store, session)

	// Delete the provider mid-use.
	code, _ = sendAPI(t, svc, tok, "DELETE", "/api/v0/providers/myprovider", nil)
	if code != http.StatusNoContent {
		t.Fatalf("delete provider: %d", code)
	}

	// A subsequent turn on the deleted provider is refused.
	code, _, raw = postRun(t, svc, tok, map[string]any{
		"agent": agentID, "folder": t.TempDir(), "prompt": "hi again",
	})
	if code != http.StatusBadRequest || !strings.Contains(raw, "no such provider: myprovider") {
		t.Fatalf("turn on deleted provider: %d %s", code, raw)
	}
}

// A custom provider with no key sends its calls to the vendor with no
// credential at all: the relay takes the child's stand-in off Authorization,
// X-Api-Key and X-Goog-Api-Key, and still records the call and its cost.
func TestUpKeylessCustomProviderSendsNoCredential(t *testing.T) {
	// Not parallel: control injects its providers into the process-wide
	// harness and credentials registries, as a running service does.
	vendor := newChatVendor(t)
	home := t.TempDir()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ownEnv(t).Setenv("ABTEST_FAKE_AGENT", "1")
	ownEnv(t).Setenv("OPENCODE_CONFIG_CONTENT", "")
	svc, err := startT(t, config{listen: "127.0.0.1:0", home: home, upstream: mustURL("http://127.0.0.1:1"),
		chatgpt: mustURL("http://127.0.0.1:1"), providers: map[string]*url.URL{}, logf: t.Logf,
		lookPath: func(string) (string, error) { return self, nil }, noReplay: true,
		heartbeat: 100 * time.Millisecond, turnWait: time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(svc.stop)
	tok := readToken(t, home)

	code, ag := sendAPI(t, svc, tok, "PUT", "/api/v0/providers/localkey", map[string]any{
		"label": "Local", "url": vendor.URL,
	})
	if code != http.StatusOK {
		t.Fatalf("add keyless provider: %d %v", code, ag)
	}
	code, ag = sendAPI(t, svc, tok, "POST", "/api/v0/agents", map[string]any{
		"mode": "direct", "name": "OpenCode on localkey",
		"harness": "opencode", "access": "localkey", "model": "grok-4.7",
	})
	if code != http.StatusCreated {
		t.Fatalf("agent: %d %v", code, ag)
	}
	report, release := filepath.Join(t.TempDir(), "report"), filepath.Join(t.TempDir(), "release")
	ownEnv(t).Setenv("ABTEST_FAKE_OUT", report)
	ownEnv(t).Setenv("ABTEST_FAKE_WAIT", release)
	ownEnv(t).Setenv("ABTEST_FAKE_EXIT", "0")
	code, out, raw := postRun(t, svc, tok, map[string]any{"agent": ag["id"], "folder": t.TempDir(), "prompt": "hi"})
	if code != http.StatusAccepted {
		t.Fatalf("turn: %d %s", code, raw)
	}
	session, turn := out["session"].(string), out["turn"].(string)
	waitFor(t, "the running turn's report", func() bool { _, err := os.Stat(report); return err == nil })
	env := envOf(t, report)
	placeholder := env[providerKeyEnv]
	if !strings.HasPrefix(placeholder, jobs.StandInPrefix) {
		t.Fatalf("the agent's placeholder: %q", placeholder)
	}
	var cfg struct {
		Provider map[string]struct {
			Options struct{ BaseURL, APIKey string }
		}
		Model string
	}
	if err := json.Unmarshal([]byte(env["OPENCODE_CONFIG_CONTENT"]), &cfg); err != nil {
		t.Fatalf("the run's config: %v", err)
	}
	p := cfg.Provider["agentbus_localkey"]
	if p.Options.APIKey != "{env:"+providerKeyEnv+"}" ||
		!strings.HasSuffix(p.Options.BaseURL, "/s/"+session+"/t/"+turn+"/p/localkey/v1") {
		t.Fatalf("the run's config: %s", env["OPENCODE_CONFIG_CONTENT"])
	}
	// The child's call carries its stand-in and, if an agent sent them, the
	// other credential headers too: none may reach the vendor.
	req, _ := http.NewRequest("POST", p.Options.BaseURL+"/chat/completions",
		strings.NewReader(`{"model":"grok-4.7","messages":[{"role":"user","content":"hi"}]}`))
	req.Header.Set("Authorization", "Bearer "+placeholder)
	req.Header.Set("X-Api-Key", "caller-api-key-not-for-the-vendor")
	req.Header.Set("X-Goog-Api-Key", "caller-goog-key-not-for-the-vendor")
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	reply, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("the model call: %d %s", resp.StatusCode, reply)
	}
	os.WriteFile(release, nil, 0o600)
	waitClosed(t, svc.store, session)

	calls := vendor.seen()
	if len(calls) != 1 {
		t.Fatalf("the vendor saw %d calls, want 1: %+v", len(calls), calls)
	}
	c := calls[0]
	if c.Method != "POST" || c.Path != "/v1/chat/completions" ||
		c.Authorization != "" || c.APIKey != "" || c.GoogKey != "" {
		t.Fatalf("the keyless provider's call carried a credential: %+v", c)
	}
	// The call is recorded with the provider's own charge, as a keyed one is.
	recs, _ := svc.store.After(0, store.Filter{}, 100000)
	var priced int
	for _, r := range recs {
		var e struct {
			Kind, Session string
			CostUSD       *float64 `json:"cost_usd"`
			CostComplete  *bool    `json:"cost_complete"`
		}
		json.Unmarshal(r.Data, &e)
		if e.Kind == "model.responded" && e.Session == session {
			if e.CostUSD == nil || *e.CostUSD != 0.0037756 || e.CostComplete == nil || !*e.CostComplete {
				t.Errorf("model.responded: %s", r.Data)
			}
			priced++
		}
	}
	if priced != 1 {
		t.Fatalf("%d model.responded, want 1", priced)
	}
}

// Control and a runner on another process: providers added while the runner
// runs are learned with the runner's settings on each turn. A keyless provider
// sends its calls with no credential, and a keyed one with its key, both
// recorded on control.
func TestXProcProviderAddedWhileRunning(t *testing.T) {
	t.Parallel()
	const provKey = "sk-xproc-provider-key-00001111222233334444"
	keyless := newChatVendor(t)
	keyed := newChatVendorTLS(t)
	folder := t.TempDir()
	x := startServerEnv(t, []string{"AGENTBUS_TEST_INTEGRATION_ROOTS=" + certFile(t, keyed.Server)})
	x.setAgentEnv("ABTEST_FAKE_OPENCODE_BODY=" + freshOpencodeBody("@PROMPT@"))
	x.addRunner("far", folder)
	x.waitFolders(1)
	f := x.folders()[0]

	// Keyless provider added after the runner is running.
	code, raw := x.do("PUT", "/api/v0/providers/localkey", map[string]any{"label": "Local", "url": keyless.URL})
	if code != http.StatusOK {
		t.Fatalf("add keyless provider: %d %s", code, raw)
	}
	code, raw = x.post("/api/v0/agents", map[string]any{"mode": "direct", "name": "OpenCode on localkey",
		"harness": "opencode", "access": "localkey", "model": "grok-4.7"})
	var ag1 struct {
		ID string `json:"id"`
	}
	if code != http.StatusCreated || json.Unmarshal(raw, &ag1) != nil || ag1.ID == "" {
		t.Fatalf("create keyless agent: %d %s", code, raw)
	}
	s1, _ := sessionIn(t, x, f, "direct")
	one := startAs(t, x, x.tok, s1, ag1.ID, "one")
	x.waitTurnEnd(one.Turn, "completed")
	calls := keyless.seen()
	if len(calls) != 1 {
		t.Fatalf("the keyless vendor saw %d calls after the keyless turn, want 1: %+v", len(calls), calls)
	}
	c := calls[0]
	if c.Method != "POST" || c.Path != "/v1/chat/completions" ||
		c.Authorization != "" || c.APIKey != "" || c.GoogKey != "" {
		t.Fatalf("the keyless provider's call carried a credential: %+v", c)
	}
	var responded bool
	for _, e := range x.sessionEvents(s1) {
		responded = responded || (e.Kind == "model.responded" && e.Session == s1)
	}
	if !responded {
		t.Fatal("no model.responded for the keyless provider's call")
	}

	// Keyed provider added after the runner is running: the same runner
	// learns it on the next turn and control's relay sends its key.
	code, raw = x.do("PUT", "/api/v0/providers/remotekey", map[string]any{
		"label": "Remote", "url": keyed.URL, "secret": provKey,
	})
	if code != http.StatusOK {
		t.Fatalf("add keyed provider: %d %s", code, raw)
	}
	code, raw = x.post("/api/v0/agents", map[string]any{"mode": "direct", "name": "OpenCode on remotekey",
		"harness": "opencode", "access": "remotekey", "model": "grok-4.7"})
	var ag2 struct {
		ID string `json:"id"`
	}
	if code != http.StatusCreated || json.Unmarshal(raw, &ag2) != nil || ag2.ID == "" {
		t.Fatalf("create keyed agent: %d %s", code, raw)
	}
	s2, _ := sessionIn(t, x, f, "direct")
	two := startAs(t, x, x.tok, s2, ag2.ID, "two")
	x.waitTurnEnd(two.Turn, "completed")
	calls = keyed.seen()
	if len(calls) != 1 {
		t.Fatalf("the keyed vendor saw %d calls after the keyed turn, want 1: %+v", len(calls), calls)
	}
	c = calls[0]
	if c.Method != "POST" || c.Path != "/v1/chat/completions" || c.Authorization != "Bearer "+provKey ||
		c.APIKey != "" || c.GoogKey != "" {
		t.Fatalf("the keyed provider's call = %+v, want Bearer with its key", c)
	}
}
