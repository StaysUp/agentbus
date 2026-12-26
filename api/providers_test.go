package api

// The custom OpenAI-compatible providers' API (providers.go): a write checks
// the provider and its secret before anything is kept, the body is one JSON
// object, and removing a provider also forgets the secret model/<name>.

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/staysup/agentbus/credentials"
	"github.com/staysup/agentbus/settings"
	"github.com/staysup/agentbus/store"
	"github.com/staysup/agentbus/tokenshape"
)

// countingSecrets is control's secret store that counts Remove calls and can
// make Remove fail.
type countingSecrets struct {
	credentials.Store
	mu        sync.Mutex
	removes   int
	removeErr error
}

func (c *countingSecrets) Remove(n credentials.Name, w credentials.Write) error {
	c.mu.Lock()
	c.removes++
	err := c.removeErr
	c.mu.Unlock()
	if err != nil {
		return err
	}
	return c.Store.Remove(n, w)
}

func (c *countingSecrets) removeCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.removes
}

func (c *countingSecrets) failRemove(err error) {
	c.mu.Lock()
	c.removeErr = err
	c.mu.Unlock()
}

// providersEnv is an API with control's settings database, secret store and
// provider-change recording, in a data folder of its own.
type providersEnv struct {
	*env
	dir string
	sec *countingSecrets
	mu  sync.Mutex
	log []string
	// changed is each ProvidersChanged call's provider list.
	changed [][]settings.Provider
}

func (p *providersEnv) logf(format string, args ...any) {
	p.mu.Lock()
	p.log = append(p.log, fmt.Sprintf(format, args...))
	p.mu.Unlock()
}

func (p *providersEnv) logs() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return strings.Join(p.log, "\n")
}

func (p *providersEnv) changedCalls() [][]settings.Provider {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := make([][]settings.Provider, len(p.changed))
	for i, eps := range p.changed {
		out[i] = append([]settings.Provider(nil), eps...)
	}
	return out
}

func newProvidersEnv(t *testing.T) *providersEnv {
	t.Helper()
	p := &providersEnv{dir: t.TempDir()}
	st, err := store.Open(filepath.Join(p.dir, "events.db"))
	if err != nil {
		t.Fatal(err)
	}
	db, err := settings.OpenDB(filepath.Join(p.dir, settings.DBFile), nil)
	if err != nil {
		t.Fatal(err)
	}
	db.SetSink(RecordSettings(st), t.Logf)
	logf := p.logf
	p.sec = &countingSecrets{Store: &credentials.Files{
		Dir:    filepath.Join(p.dir, "secrets"),
		Record: RecordSecrets(st, logf),
	}}
	srv := httptest.NewUnstartedServer(nil)
	_, port, _ := net.SplitHostPort(srv.Listener.Addr().String())
	a, err := New(Config{
		Store: st, Keys: keysOf(token), Port: port, BaseURL: "http://127.0.0.1:" + port,
		Settings: db, Secrets: p.sec, Logf: logf,
		ProvidersChanged: func(eps []settings.Provider) {
			p.mu.Lock()
			p.changed = append(p.changed, append([]settings.Provider(nil), eps...))
			p.mu.Unlock()
		},
		Ping: 50 * time.Millisecond, BodyTimeout: 300 * time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	srv.Config.Handler = a
	srv.Start()
	t.Cleanup(func() {
		srv.CloseClientConnections()
		srv.Close()
		db.Close()
		st.Close()
	})
	p.env = &env{srv: srv, api: a, store: st, port: port}
	return p
}

func providerList(t *testing.T, p *providersEnv) []settings.Provider {
	t.Helper()
	resp, raw := send(t, p.env, "GET", "/api/v0/providers", "", "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/v0/providers: %d %s", resp.StatusCode, raw)
	}
	var l ProviderList
	if err := json.Unmarshal([]byte(raw), &l); err != nil {
		t.Fatal(err)
	}
	return l.Providers
}

// A provider write is refused before anything is stored when the name, label,
// URL or secret is not valid, and the valid write stores the provider and its
// secret once, replying with the stored provider.
func TestProviderWriteValidatesBeforeStoring(t *testing.T) {
	t.Parallel()
	p := newProvidersEnv(t)
	badTok := tokenshape.TokenPrefix + "r.a.1.0123456789abcdef"
	const badSecret = "short"
	cases := []struct {
		name, path, body, want string
	}{
		{"invalid secret", "/api/v0/providers/ollama",
			`{"label":"Ollama","url":"http://127.0.0.1:11434","secret":"` + badSecret + `"}`,
			credentials.ErrBadValue.Error()},
		{"AgentBus token secret", "/api/v0/providers/ollama",
			`{"label":"Ollama","url":"http://127.0.0.1:11434","secret":"` + badTok + `"}`,
			secretIsAgentBusToken},
		{"reserved name", "/api/v0/providers/openrouter",
			`{"label":"OpenRouter","url":"http://127.0.0.1:11434"}`,
			"provider name must match ^[a-z0-9][a-z0-9_-]{0,63}$ and not be a model key's name"},
		{"bad URL scheme", "/api/v0/providers/ollama",
			`{"label":"Ollama","url":"ftp://127.0.0.1:11434"}`,
			"provider url scheme must be http or https"},
		{"URL without host", "/api/v0/providers/ollama",
			`{"label":"Ollama","url":"http://"}`,
			"provider url must have a host"},
		{"empty label", "/api/v0/providers/ollama",
			`{"label":"   ","url":"http://127.0.0.1:11434"}`,
			"provider label must not be empty"},
	}
	for _, tc := range cases {
		resp, raw := send(t, p.env, "PUT", tc.path, "", tc.body)
		if resp.StatusCode != http.StatusBadRequest || !strings.Contains(raw, tc.want) {
			t.Errorf("%s: %d %s, want 400 with %q", tc.name, resp.StatusCode, raw, tc.want)
		}
		if strings.Contains(raw, badTok) {
			t.Errorf("%s: the reply echoed the AgentBus token: %s", tc.name, raw)
		}
	}
	if eps := providerList(t, p); len(eps) != 0 {
		t.Fatalf("a refused write stored a provider: %+v", eps)
	}
	if l := secretList(t, p.env); len(l.Secrets) != 0 {
		t.Fatalf("a refused write stored a secret: %+v", l.Secrets)
	}
	if evs := settingsEvents(t, p.store); len(evs) != 0 {
		t.Fatalf("a refused write recorded settings changes: %+v", evs)
	}
	if evs := secretEvents(t, p.store); len(evs) != 0 {
		t.Fatalf("a refused write recorded secret changes: %+v", evs)
	}
	if ch := p.changedCalls(); len(ch) != 0 {
		t.Fatalf("a refused write called ProvidersChanged: %+v", ch)
	}
	if strings.Contains(p.logs(), badTok) {
		t.Fatal("the service log holds the AgentBus token")
	}

	const key = "sk-local-provider-00001111222233334444"
	resp, raw := send(t, p.env, "PUT", "/api/v0/providers/local-ollama", "",
		`{"label":"  Local Ollama  ","url":"  http://127.0.0.1:11434  ","secret":"`+key+`"}`)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("PUT provider: %d %s", resp.StatusCode, raw)
	}
	if strings.Contains(raw, key) {
		t.Fatal("the provider reply holds its secret")
	}
	var got settings.Provider
	if err := json.Unmarshal([]byte(raw), &got); err != nil {
		t.Fatal(err)
	}
	want := settings.Provider{Name: "local-ollama", Label: "Local Ollama", URL: "http://127.0.0.1:11434"}
	if got.Name != want.Name || got.Label != want.Label || got.URL != want.URL || len(got.Models) != 0 {
		t.Fatalf("PUT provider replied %+v, want %+v", got, want)
	}
	eps := providerList(t, p)
	if len(eps) != 1 || eps[0].Name != want.Name || eps[0].Label != want.Label || eps[0].URL != want.URL {
		t.Fatalf("providers = %+v, want %+v", eps, want)
	}
	l := secretList(t, p.env)
	if len(l.Secrets) != 1 || l.Secrets[0].Name != "model/local-ollama" || !l.Secrets[0].Set {
		t.Fatalf("secrets = %+v, want model/local-ollama set", l.Secrets)
	}
	se := secretEvents(t, p.store)
	if len(se) != 1 || se[0].Kind != "secret.set" || se[0].Secret != "model/local-ollama" {
		t.Fatalf("secret events = %+v", se)
	}
	if evs := settingsEvents(t, p.store); len(evs) != 1 || evs[0].Setting != "providers" ||
		len(evs[0].Keys) != 1 || evs[0].Keys[0] != "local-ollama" {
		t.Fatalf("settings events = %+v", evs)
	}
	ch := p.changedCalls()
	if len(ch) != 1 || len(ch[0]) != 1 || ch[0][0].Name != "local-ollama" {
		t.Fatalf("ProvidersChanged calls = %+v", ch)
	}
	version := l.Secrets[0].Version

	// A refused update keeps the provider and its secret as they were, with
	// no second change or ProvidersChanged call.
	for _, body := range []string{
		`{"label":"Other","url":"http://127.0.0.1:9999","secret":"short"}`,
		`{"label":"Other","url":"ftp://127.0.0.1:9999","secret":"sk-new-provider-key-00001111222233334444"}`,
	} {
		resp, raw = send(t, p.env, "PUT", "/api/v0/providers/local-ollama", "", body)
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("refused update: %d %s", resp.StatusCode, raw)
		}
	}
	if eps := providerList(t, p); len(eps) != 1 || eps[0].Label != want.Label || eps[0].URL != want.URL {
		t.Fatalf("provider changed by a refused update: %+v", eps)
	}
	if l := secretList(t, p.env); len(l.Secrets) != 1 || l.Secrets[0].Name != "model/local-ollama" || l.Secrets[0].Version != version {
		t.Fatalf("secret changed by a refused update: %+v", l.Secrets)
	}
	if evs := settingsEvents(t, p.store); len(evs) != 1 {
		t.Fatalf("refused updates recorded settings changes: %+v", evs)
	}
	if evs := secretEvents(t, p.store); len(evs) != 1 {
		t.Fatalf("refused updates recorded secret changes: %+v", evs)
	}
	if ch := p.changedCalls(); len(ch) != 1 {
		t.Fatalf("refused updates called ProvidersChanged: %+v", ch)
	}
}

// PUT /api/v0/providers/{name} reads one JSON object only: not an array,
// null, malformed JSON, an unknown field, or a second value, and none stores
// anything.
func TestProviderBodyIsOneJSONObject(t *testing.T) {
	t.Parallel()
	p := newProvidersEnv(t)
	for _, body := range []string{
		``,
		`[]`,
		`null`,
		`"x"`,
		`{"label":`,
		`{"label":"Ollama","url":"http://127.0.0.1:11434","extra":1}`,
		`{"label":"Ollama","url":"http://127.0.0.1:11434"} {"label":"x"}`,
	} {
		resp, raw := send(t, p.env, "PUT", "/api/v0/providers/ollama", "", body)
		if resp.StatusCode != http.StatusBadRequest {
			t.Errorf("body %q: %d %s, want 400", body, resp.StatusCode, raw)
			continue
		}
		var e Error
		if err := json.Unmarshal([]byte(raw), &e); err != nil || e.Error != badProvider {
			t.Errorf("body %q: reply %s, want error %q", body, raw, badProvider)
		}
	}
	if eps := providerList(t, p); len(eps) != 0 {
		t.Fatalf("a refused body stored a provider: %+v", eps)
	}
	if l := secretList(t, p.env); len(l.Secrets) != 0 {
		t.Fatalf("a refused body stored a secret: %+v", l.Secrets)
	}
	if evs := settingsEvents(t, p.store); len(evs) != 0 {
		t.Fatalf("a refused body recorded settings changes: %+v", evs)
	}
	if ch := p.changedCalls(); len(ch) != 0 {
		t.Fatalf("a refused body called ProvidersChanged: %+v", ch)
	}
}

// Removing a keyless provider calls no secret removal; removing a keyed one
// removes its secret; a failed secret removal is logged in fixed words and
// never blocks or quotes the error.
func TestProviderRemoveDropsItsSecretAndLogsFixedFailure(t *testing.T) {
	t.Parallel()
	p := newProvidersEnv(t)

	// Keyless: deleted without touching the secret store.
	resp, raw := send(t, p.env, "PUT", "/api/v0/providers/localkey", "",
		`{"label":"Local","url":"http://127.0.0.1:11434"}`)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("PUT keyless provider: %d %s", resp.StatusCode, raw)
	}
	resp, raw = send(t, p.env, "DELETE", "/api/v0/providers/localkey", "", "")
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("DELETE keyless provider: %d %s", resp.StatusCode, raw)
	}
	if n := p.sec.removeCount(); n != 0 {
		t.Fatalf("a keyless provider's delete called Remove %d times, want 0", n)
	}
	if eps := providerList(t, p); len(eps) != 0 {
		t.Fatalf("providers after keyless delete = %+v", eps)
	}
	if l := secretList(t, p.env); len(l.Secrets) != 0 {
		t.Fatalf("secrets after keyless delete = %+v", l.Secrets)
	}
	if evs := secretEvents(t, p.store); len(evs) != 0 {
		t.Fatalf("keyless delete recorded secret events: %+v", evs)
	}
	if resp, raw := send(t, p.env, "DELETE", "/api/v0/providers/localkey", "", ""); resp.StatusCode != http.StatusNotFound ||
		!strings.Contains(raw, "no such provider: localkey") {
		t.Fatalf("delete absent provider: %d %s", resp.StatusCode, raw)
	}

	// Keyed: deleted with its secret model/<name>.
	const key = "sk-remove-provider-key-0000111122223333"
	resp, raw = send(t, p.env, "PUT", "/api/v0/providers/keyed", "",
		`{"label":"Keyed","url":"http://127.0.0.1:11434","secret":"`+key+`"}`)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("PUT keyed provider: %d %s", resp.StatusCode, raw)
	}
	resp, raw = send(t, p.env, "DELETE", "/api/v0/providers/keyed", "", "")
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("DELETE keyed provider: %d %s", resp.StatusCode, raw)
	}
	if n := p.sec.removeCount(); n != 1 {
		t.Fatalf("a keyed provider's delete called Remove %d times, want 1", n)
	}
	if eps := providerList(t, p); len(eps) != 0 {
		t.Fatalf("providers after keyed delete = %+v", eps)
	}
	if l := secretList(t, p.env); len(l.Secrets) != 0 {
		t.Fatalf("secrets after keyed delete = %+v", l.Secrets)
	}
	evs := secretEvents(t, p.store)
	if len(evs) != 2 || evs[0].Kind != "secret.set" || evs[1].Kind != "secret.removed" || evs[1].Secret != "model/keyed" {
		t.Fatalf("secret events after keyed delete = %+v", evs)
	}

	// A failing secret removal logs fixed wording, never the error's text,
	// and the provider is still removed.
	const key2 = "sk-fail-remove-provider-key-0000111122"
	resp, raw = send(t, p.env, "PUT", "/api/v0/providers/failing", "",
		`{"label":"Failing","url":"http://127.0.0.1:11434","secret":"`+key2+`"}`)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("PUT failing provider: %d %s", resp.StatusCode, raw)
	}
	const rawErr = "RAW-SECRET-REMOVE-FAILURE-DETAIL"
	p.sec.failRemove(errors.New(rawErr))
	resp, raw = send(t, p.env, "DELETE", "/api/v0/providers/failing", "", "")
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("DELETE with failing secret removal: %d %s", resp.StatusCode, raw)
	}
	if !strings.Contains(p.logs(), "provider.secret_remove_failed name=failing") {
		t.Fatalf("log has no fixed remove failure line: %s", p.logs())
	}
	if strings.Contains(p.logs(), rawErr) || strings.Contains(raw, rawErr) {
		t.Fatalf("the remove failure's text leaked: reply %s log %s", raw, p.logs())
	}
	for _, e := range providerList(t, p) {
		if e.Name == "failing" {
			t.Fatalf("a provider whose secret remove failed is still listed: %+v", e)
		}
	}
}
