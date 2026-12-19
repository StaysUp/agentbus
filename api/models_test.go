package api

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/staysup/agentbus/credentials"
	"github.com/staysup/agentbus/models"
	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/store"
)

// A fake OpenRouter key: no one's credential.
const fakeORModelsKey = "sk-or-v1-fake-models-key-0000111122223333"

// modelsEnv is an API whose lists come from a fake OpenRouter, a fake agy
// listing and a runner's report, on a control with a subscriptions folder.
func modelsEnv(t *testing.T) (*env, *credentials.Subscriptions, *atomic.Int32) {
	t.Helper()
	return modelsEnvWith(t, nil)
}

// modelsEnvWith is modelsEnv with a change to its model sources, for the
// local provider's list (TestLocalModelLists).
func modelsEnvWith(t *testing.T, change func(*ModelSources)) (*env, *credentials.Subscriptions, *atomic.Int32) {
	t.Helper()
	dir := t.TempDir()
	st, err := store.Open(filepath.Join(dir, "events.db"))
	if err != nil {
		t.Fatal(err)
	}
	q, err := queue.Open(filepath.Join(dir, "jobs.db"), nil, "own_0123456789abcdef")
	if err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	or := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Path != "/api/v1/models" || r.Header.Get("Authorization") != "Bearer "+fakeORModelsKey {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Write([]byte(`{"data":[{"id":"deepseek/deepseek-v4.1-flash","name":"DeepSeek: V4.1 Flash"},{"id":"openai/gpt-oss-120b","name":"OpenAI: gpt-oss-120b"}]}`))
	}))
	t.Cleanup(or.Close)
	subs := &credentials.Subscriptions{Dir: filepath.Join(dir, "subscriptions")}
	src := &ModelSources{Cache: &models.Cache{}, Client: or.Client(), OpenRouterBase: or.URL + "/api",
		OpenRouterKey: func() string { k, _ := subs.Key(credentials.AccessOpenRouter); return k }}
	if change != nil {
		change(src)
	}
	srv := httptest.NewUnstartedServer(nil)
	_, port, _ := net.SplitHostPort(srv.Listener.Addr().String())
	a, err := New(Config{Store: st, Keys: keysIn(q, token), Port: port, BaseURL: "http://127.0.0.1:" + port, Queue: q,
		Subscriptions: subs, Models: src})
	if err != nil {
		t.Fatal(err)
	}
	srv.Config.Handler = a
	srv.Start()
	t.Cleanup(func() { srv.Close(); q.Close(); st.Close() })
	return &env{srv: srv, api: a, store: st, port: port, q: q}, subs, &calls
}

func listOf(t *testing.T, e *env, path string) (int, ModelList, string) {
	t.Helper()
	resp, raw := do(t, e.req(t, "GET", path, nil))
	var l ModelList
	json.Unmarshal([]byte(raw), &l)
	return resp.StatusCode, l, raw
}

func idsOf(l ModelList) string {
	var s []string
	for _, m := range l.Models {
		if m.Label != "" {
			s = append(s, m.ID+"="+m.Label)
		} else {
			s = append(s, m.ID)
		}
	}
	return strings.Join(s, ",")
}

func TestModelLists(t *testing.T) {
	t.Parallel()
	e, subs, orCalls := modelsEnv(t)

	// claude on its subscription: the aliases, fixed.
	code, l, raw := listOf(t, e, "/api/v0/harnesses/claude/models?access=subscription")
	if code != 200 || l.Source != models.FromFixed || idsOf(l) != "sonnet,opus,haiku" || l.FetchedAt != nil {
		t.Fatalf("claude: %d %s", code, raw)
	}
	// No such harness, or an access it does not offer.
	for _, p := range []string{"/api/v0/harnesses/opencode/models?access=subscription", "/api/v0/harnesses/agy/models?access=openrouter"} {
		if code, _, raw := listOf(t, e, p); code != http.StatusNotFound {
			t.Errorf("%s: %d %s", p, code, raw)
		}
	}

	if code, _, raw := listOf(t, e, "/api/v0/harnesses/claude/models"); code != http.StatusBadRequest {
		t.Errorf("no access: %d %s", code, raw)
	}

	// OpenRouter: with no key set, OpenRouter refuses, in fixed words.
	code, l, raw = listOf(t, e, "/api/v0/harnesses/claude/models?access=openrouter")
	if code != 200 || len(l.Models) != 0 || l.Error != models.ErrRefused.Error() {
		t.Fatalf("openrouter, no key: %d %s", code, raw)
	}
	if err := subs.SetKey(credentials.AccessOpenRouter, fakeORModelsKey); err != nil {
		t.Fatal(err)
	}
	code, l, raw = listOf(t, e, "/api/v0/harnesses/codex/models?access=openrouter")
	if code != 200 || l.Source != models.FromAPI || l.FetchedAt == nil || idsOf(l) != "deepseek/deepseek-v4.1-flash=DeepSeek: V4.1 Flash,openai/gpt-oss-120b=OpenAI: gpt-oss-120b" {
		t.Fatalf("openrouter: %d %s", code, raw)
	}
	// Kept: one list for every harness, fetched again only on demand.
	n := orCalls.Load()
	listOf(t, e, "/api/v0/harnesses/claude/models?access=openrouter")
	if orCalls.Load() != n {
		t.Fatal("fetched again within the hour")
	}
	listOf(t, e, "/api/v0/harnesses/claude/models?access=openrouter&refresh=true")
	if orCalls.Load() != n+1 {
		t.Fatal("refresh=true did not fetch again")
	}
	if strings.Contains(raw, fakeORModelsKey) {
		t.Fatal("a reply holds the key")
	}

	// agy on its own login: its entry's fixed list. Control runs no CLI
	// for a plan's models since 0.6.11, and a token file left from a
	// Connect changes nothing.
	os.MkdirAll(subs.Dir, 0o700)
	os.WriteFile(filepath.Join(subs.Dir, "agy.json"), []byte(`{"connected_at":"2026-11-20T08:00:00Z"}`), 0o600)
	code, l, raw = listOf(t, e, "/api/v0/harnesses/agy/models?access=subscription")
	if code != 200 || l.Source != models.FromFixed || idsOf(l) != "gemini-4-hydrogen-low,gemini-4-hydrogen-medium,gemini-4-hydrogen-high,gemini-4-hydrogen-xhigh" {
		t.Fatalf("agy: %d %s", code, raw)
	}
	// codex on its own login: what a runner found in codex's own models
	// cache; none reported yet says so, and that an empty model uses
	// codex's own default.
	code, l, raw = listOf(t, e, "/api/v0/harnesses/codex/models?access=subscription")
	if code != 200 || len(l.Models) != 0 || l.Error != "no runner has reported Codex's models yet: leave the model empty to use Codex's own default" {
		t.Fatalf("codex, none reported: %d %s", code, raw)
	}
}

// Fake API keys: no one's credentials.
const (
	fakeAnthModelsKey   = "sk-ant-api03-fake-models-key-0000111122223333"
	fakeOAIModelsKey    = "sk-proj-fake-models-key-4444555566667777"
	fakeGeminiModelsKey = "AIzaFakeModelsKey0000111122223333444"
)

// On access api, each harness's list is its vendor's own list-models call,
// made by control with the key set in Settings, in the header that vendor
// reads; with no key set no call is made. A key replaced drops the list
// fetched with the old one. No reply holds a key.
func TestAPIKeyModelLists(t *testing.T) {
	t.Parallel()
	var calls atomic.Int32
	vendor := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		switch {
		case r.URL.Path == "/anthropic/v1/models" && r.Header.Get("X-Api-Key") == fakeAnthModelsKey && r.Header.Get("Anthropic-Version") != "":
			w.Write([]byte(`{"data":[{"id":"claude-opus-5-5","display_name":"Claude Opus 5.5"}],"has_more":false}`))
		case r.URL.Path == "/openai/v1/models" && r.Header.Get("Authorization") == "Bearer "+fakeOAIModelsKey:
			w.Write([]byte(`{"object":"list","data":[{"id":"gpt-6.1"},{"id":"gpt-5.5"}]}`))
		case r.URL.Path == "/gemini/v1beta/models" && r.Header.Get("X-Goog-Api-Key") == fakeGeminiModelsKey && r.URL.Query().Get("key") == "":
			w.Write([]byte(`{"models":[{"name":"models/gemini-4-argon","displayName":"Gemini 4 Argon","supportedGenerationMethods":["generateContent","countTokens"]},` +
				`{"name":"models/text-embedding-9","supportedGenerationMethods":["embedContent"]}]}`))
		default:
			w.WriteHeader(http.StatusUnauthorized)
		}
	}))
	t.Cleanup(vendor.Close)
	e, subs, _ := modelsEnv(t)
	e.api.cfg.Models.Client = vendor.Client()
	e.api.cfg.Models.APIBase = map[string]string{"anthropic": vendor.URL + "/anthropic", "openai": vendor.URL + "/openai", "gemini": vendor.URL + "/gemini"}
	e.api.cfg.Models.APIKey = func(name string) string { k, _ := subs.Key(name); return k }
	// agy takes only the models it knows on a key (harness.KeyModelLister):
	// its own listing, never the Gemini API's catalogue.
	var agyRuns atomic.Int32
	e.api.cfg.Models.KeyListed = func(_ context.Context, h string) ([]byte, error) {
		agyRuns.Add(1)
		if h != "agy" {
			return nil, errors.New("no")
		}
		return []byte("gemini-4-argon-medium\tGemini 4 Argon (Medium)\n"), nil
	}

	for _, h := range []string{"claude", "codex", "agy"} {
		code, l, raw := listOf(t, e, "/api/v0/harnesses/"+h+"/models?access=api")
		if code != 200 || len(l.Models) != 0 || l.Source != models.FromAPI || !strings.HasPrefix(l.Error, "set your ") {
			t.Fatalf("%s, no key: %d %s", h, code, raw)
		}
	}
	if calls.Load() != 0 {
		t.Fatal("a list was fetched with no key set")
	}
	for name, k := range map[string]string{"anthropic": fakeAnthModelsKey, "openai": fakeOAIModelsKey, "gemini": fakeGeminiModelsKey} {
		if err := subs.SetKey(name, k); err != nil {
			t.Fatal(err)
		}
	}
	before := calls.Load()
	for h, want := range map[string]string{"claude": "claude-opus-5-5=Claude Opus 5.5", "codex": "gpt-5.5,gpt-6.1", "agy": "gemini-4-argon-medium=Gemini 4 Argon (Medium)"} {
		code, l, raw := listOf(t, e, "/api/v0/harnesses/"+h+"/models?access=api")
		source := models.FromAPI
		if h == "agy" {
			source = models.FromCommand
		}
		if code != 200 || l.Source != source || l.FetchedAt == nil || idsOf(l) != want {
			t.Fatalf("%s: %d %s", h, code, raw)
		}
		for _, k := range []string{fakeAnthModelsKey, fakeOAIModelsKey, fakeGeminiModelsKey} {
			if strings.Contains(raw, k) {
				t.Fatalf("%s: a reply holds a key", h)
			}
		}
	}
	if n := calls.Load() - before; n != 2 || agyRuns.Load() != 1 {
		t.Fatalf("%d vendor calls and %d agy listings, want 2 and 1: agy's list is never the Gemini API's", n, agyRuns.Load())
	}
	// Replaced through Settings: the list fetched with the old key goes.
	if resp, raw := do(t, e.req(t, "PUT", "/api/v0/subscriptions/anthropic/key", strings.NewReader(`{"key":"sk-ant-api03-fake-other-key-99998888777766665555"}`))); resp.StatusCode != 204 {
		t.Fatalf("replace: %d %s", resp.StatusCode, raw)
	}
	code, l, raw := listOf(t, e, "/api/v0/harnesses/claude/models?access=api")
	if code != 200 || len(l.Models) != 0 || l.Error != models.ErrRefused.Error() {
		t.Fatalf("after replace: %d %s", code, raw)
	}
	// Removed: no list and no call.
	if resp, raw := do(t, e.req(t, "DELETE", "/api/v0/subscriptions/openai/key", nil)); resp.StatusCode != 204 {
		t.Fatalf("remove: %d %s", resp.StatusCode, raw)
	}
	n := calls.Load()
	if code, l, raw := listOf(t, e, "/api/v0/harnesses/codex/models?access=api"); code != 200 || len(l.Models) != 0 || l.Error != "set your OpenAI API key in Settings (Keys)" || calls.Load() != n {
		t.Fatalf("after remove: %d %s", code, raw)
	}
}

// The local provider's list (access local): with no endpoint set the list
// says so in fixed words; with one, the endpoint's own models, kept and
// fetched again only on demand; and while the endpoint is down the error
// stands and nothing is kept — a cold fetch that fails leaves nothing, so
// the next call tries again (models.Cache).
func TestLocalModelLists(t *testing.T) {
	t.Parallel()
	var calls atomic.Int32
	var down atomic.Bool
	endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if down.Load() {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		if r.URL.Path != "/v1/models" || r.Header.Get("Authorization") != "" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Write([]byte(`{"object":"list","data":[{"id":"llama3.1"},{"id":"qwen3:30b"}]}`))
	}))
	t.Cleanup(endpoint.Close)
	// No endpoint set: the list says so, and no call is made.
	e0, _, _ := modelsEnvWith(t, nil)
	code, l, raw := listOf(t, e0, "/api/v0/harnesses/opencode/models?access=local")
	if code != 200 || len(l.Models) != 0 || l.Error != credentials.LocalNotSet {
		t.Fatalf("no endpoint: %d %s", code, raw)
	}
	// The endpoint set: its own models, with no key on the call.
	e, _, _ := modelsEnvWith(t, func(src *ModelSources) { src.LocalBase = endpoint.URL })
	code, l, raw = listOf(t, e, "/api/v0/harnesses/opencode/models?access=local")
	if code != 200 || l.Source != models.FromAPI || l.FetchedAt == nil || idsOf(l) != "llama3.1,qwen3:30b" {
		t.Fatalf("local: %d %s", code, raw)
	}
	if n := calls.Load(); n != 1 {
		t.Fatalf("%d endpoint calls, want 1", n)
	}
	listOf(t, e, "/api/v0/harnesses/opencode/models?access=local")
	if calls.Load() != 1 {
		t.Fatal("fetched again within the hour")
	}
	listOf(t, e, "/api/v0/harnesses/opencode/models?access=local&refresh=true")
	if calls.Load() != 2 {
		t.Fatal("refresh=true did not fetch again")
	}
	// Down: the error stands in fixed words, and the kept list goes with
	// it only when nothing was ever kept. A cold fetch that fails leaves
	// nothing kept, so this second env tries again on the next call — and
	// serves the list once the endpoint answers again (models.Cache).
	e2, _, _ := modelsEnvWith(t, func(src *ModelSources) { src.LocalBase = endpoint.URL })
	down.Store(true)
	code, l, raw = listOf(t, e2, "/api/v0/harnesses/opencode/models?access=local")
	if code != 200 || len(l.Models) != 0 || l.Error != models.ErrUnreachable.Error() {
		t.Fatalf("down: %d %s", code, raw)
	}
	down.Store(false)
	code, l, raw = listOf(t, e2, "/api/v0/harnesses/opencode/models?access=local")
	if code != 200 || idsOf(l) != "llama3.1,qwen3:30b" || l.Error != "" {
		t.Fatalf("after the endpoint answered: %d %s", code, raw)
	}
}
