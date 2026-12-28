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
	db  *settings.DB
	sec *countingSecrets
	mu  sync.Mutex
	log []string
	// changed is each ProvidersChanged call's provider list.
	changed [][]settings.Provider
}

// failingProviderStore is a settings store whose Providers read can fail, so a
// test can see what the provider routes answer and leave behind on a read
// failure.
type failingProviderStore struct {
	*settings.DB
	mu   sync.Mutex
	fail bool
}

func (f *failingProviderStore) Providers() ([]settings.Provider, error) {
	f.mu.Lock()
	fail := f.fail
	f.mu.Unlock()
	if fail {
		return nil, errors.New("RAW-PROVIDERS-READ-FAILURE-DETAIL")
	}
	return f.DB.Providers()
}

func (f *failingProviderStore) setFail(v bool) {
	f.mu.Lock()
	f.fail = v
	f.mu.Unlock()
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
	p.db = db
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
			`{"label":"Ollama","url":"https://127.0.0.1:11434","secret":"` + badSecret + `"}`,
			credentials.ErrBadValue.Error()},
		{"AgentBus token secret", "/api/v0/providers/ollama",
			`{"label":"Ollama","url":"https://127.0.0.1:11434","secret":"` + badTok + `"}`,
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
		`{"label":"  Local Ollama  ","url":"  https://127.0.0.1:11434  ","secret":"`+key+`"}`)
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
	want := settings.Provider{Name: "local-ollama", Label: "Local Ollama", URL: "https://127.0.0.1:11434"}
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
		`{"label":"Other","url":"https://127.0.0.1:9999","secret":"short"}`,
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
		`{"label":"Keyed","url":"https://127.0.0.1:11434","secret":"`+key+`"}`)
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
		`{"label":"Failing","url":"https://127.0.0.1:11434","secret":"`+key2+`"}`)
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

// A provider with a key must use https: http is refused when a key comes with
// the provider, when a key is kept on a provider moved to http, and when a
// key is set later for a provider already on http. A keyless provider may use
// http.
func TestProviderKeyRequiresHTTPS(t *testing.T) {
	t.Parallel()
	p := newProvidersEnv(t)

	// Keyless http is allowed.
	if resp, raw := send(t, p.env, "PUT", "/api/v0/providers/localkey", "",
		`{"label":"Local","url":"http://127.0.0.1:11434"}`); resp.StatusCode != http.StatusOK {
		t.Fatalf("keyless http: %d %s", resp.StatusCode, raw)
	}
	// Setting a key later for it is refused.
	resp, raw := secretCall(t, p.env, "PUT", "/api/v0/secrets/model/localkey",
		`{"value":"sk-http-provider-key-00001111222233334444"}`, "If-Match", "*")
	if resp.StatusCode != http.StatusBadRequest || !strings.Contains(raw, providerKeyNeedsHTTPS) {
		t.Fatalf("set key for http provider: %d %s", resp.StatusCode, raw)
	}
	if l := secretList(t, p.env); len(l.Secrets) != 0 {
		t.Fatalf("a refused key was stored: %+v", l.Secrets)
	}
	// Sending a key for a new http provider is refused.
	resp, raw = send(t, p.env, "PUT", "/api/v0/providers/httpkey", "",
		`{"label":"HTTP Keyed","url":"http://127.0.0.1:11434","secret":"sk-http-new-key-00001111222233334444"}`)
	if resp.StatusCode != http.StatusBadRequest || !strings.Contains(raw, providerKeyNeedsHTTPS) {
		t.Fatalf("new keyed http provider: %d %s", resp.StatusCode, raw)
	}
	if eps := providerList(t, p); len(eps) != 1 || eps[0].Name != "localkey" {
		t.Fatalf("providers after refused keyed http write: %+v", eps)
	}
	if l := secretList(t, p.env); len(l.Secrets) != 0 {
		t.Fatalf("secrets after refused keyed http write: %+v", l.Secrets)
	}

	// A keyed https provider cannot move to http while keeping its key, even
	// when the body sends no secret.
	const key = "sk-https-provider-key-00001111222233334444"
	if resp, raw := send(t, p.env, "PUT", "/api/v0/providers/keyed", "",
		`{"label":"Keyed","url":"https://127.0.0.1:11434","secret":"`+key+`"}`); resp.StatusCode != http.StatusOK {
		t.Fatalf("keyed https provider: %d %s", resp.StatusCode, raw)
	}
	changed := len(p.changedCalls())
	settings := len(settingsEvents(t, p.store))
	secrets := secretEvents(t, p.store)
	if len(secrets) != 1 {
		t.Fatalf("secret events after keyed https provider: %+v", secrets)
	}
	for _, body := range []string{
		`{"label":"Moved","url":"http://127.0.0.1:9999"}`,
		`{"label":"Moved","url":"http://127.0.0.1:9999","secret":"sk-http-moved-key-00001111222233334444"}`,
	} {
		resp, raw = send(t, p.env, "PUT", "/api/v0/providers/keyed", "", body)
		if resp.StatusCode != http.StatusBadRequest || !strings.Contains(raw, providerKeyNeedsHTTPS) {
			t.Fatalf("move keyed provider to http %s: %d %s", body, resp.StatusCode, raw)
		}
	}
	eps := providerList(t, p)
	for _, e := range eps {
		if e.Name == "keyed" && e.URL != "https://127.0.0.1:11434" {
			t.Fatalf("keyed provider changed by a refused http write: %+v", e)
		}
	}
	if got := secretEvents(t, p.store); len(got) != len(secrets) {
		t.Fatalf("refused http writes changed secrets: %+v", got)
	}
	if got := len(settingsEvents(t, p.store)); got != settings {
		t.Fatalf("refused http writes recorded %d settings changes, want %d", got, settings)
	}
	if got := len(p.changedCalls()); got != changed {
		t.Fatalf("refused http writes called ProvidersChanged %d times, want %d", got, changed)
	}
}

// Supplying a key, moving a provider that has a key to another URL, or
// attaching an existing key to a new provider each needs setSecret as well as
// setProvider. Relabelling or reletting a provider on the same URL with its
// retained key needs setProvider alone.
func TestProviderKeyChangesNeedSetSecret(t *testing.T) {
	t.Parallel()
	p := newProvidersEnv(t)
	limited := keyWith(t, p.env, token, "providers", `"policy":{"allow":[{"action":"setProvider"}]}`).Key

	if code, raw := with(t, p.env, token, "PUT", "/api/v0/providers/keyed", `{"label":"Keyed","url":"https://127.0.0.1:11434","secret":"sk-authority-provider-key-00001111222233"}`); code != http.StatusOK {
		t.Fatalf("root adds keyed provider: %d %s", code, raw)
	}
	secretVersion := secretList(t, p.env).Secrets[0].Version
	changed := len(p.changedCalls())
	settings := len(settingsEvents(t, p.store))

	// A restricted key cannot send a key for a new provider.
	code, raw := with(t, p.env, limited, "PUT", "/api/v0/providers/newkeyed",
		`{"label":"New Keyed","url":"https://127.0.0.1:11434","secret":"sk-authority-new-key-0000111122223333"}`)
	if code != http.StatusForbidden || !strings.Contains(raw, `"action":"setSecret"`) {
		t.Fatalf("setProvider-only key on new provider: %d %s", code, raw)
	}
	// Nor send a replacement key for an existing provider.
	code, raw = with(t, p.env, limited, "PUT", "/api/v0/providers/keyed",
		`{"label":"Keyed","url":"https://127.0.0.1:11434","secret":"sk-authority-replace-key-00001111222233"}`)
	if code != http.StatusForbidden || !strings.Contains(raw, `"action":"setSecret"`) {
		t.Fatalf("setProvider-only replacement key: %d %s", code, raw)
	}
	// Nor redirect the retained key to another URL.
	code, raw = with(t, p.env, limited, "PUT", "/api/v0/providers/keyed",
		`{"label":"Keyed","url":"https://127.0.0.1:9999"}`)
	if code != http.StatusForbidden || !strings.Contains(raw, `"action":"setSecret"`) {
		t.Fatalf("setProvider-only URL move with retained key: %d %s", code, raw)
	}
	for _, e := range providerList(t, p) {
		if e.Name == "newkeyed" || e.Name == "keyed" && e.URL != "https://127.0.0.1:11434" {
			t.Fatalf("a refused provider write changed providers: %+v", e)
		}
	}
	if l := secretList(t, p.env); len(l.Secrets) != 1 || l.Secrets[0].Version != secretVersion {
		t.Fatalf("refused provider writes changed secrets: %+v", l.Secrets)
	}
	if got := len(settingsEvents(t, p.store)); got != settings {
		t.Fatalf("refused provider writes recorded %d settings changes, want %d", got, settings)
	}
	if got := len(p.changedCalls()); got != changed {
		t.Fatalf("refused provider writes called ProvidersChanged %d times, want %d", got, changed)
	}

	// Relabelling and listing models on the same URL with the retained key is
	// a setProvider-only change.
	code, raw = with(t, p.env, limited, "PUT", "/api/v0/providers/keyed",
		`{"label":"Renamed","url":"https://127.0.0.1:11434","models":["m1"]}`)
	if code != http.StatusOK {
		t.Fatalf("setProvider-only relabel: %d %s", code, raw)
	}
	eps := providerList(t, p)
	if len(eps) != 1 || eps[0].Label != "Renamed" || len(eps[0].Models) != 1 || eps[0].Models[0] != "m1" {
		t.Fatalf("after relabel providers = %+v", eps)
	}
	if l := secretList(t, p.env); len(l.Secrets) != 1 || l.Secrets[0].Version != secretVersion {
		t.Fatalf("relabel changed secrets: %+v", l.Secrets)
	}

	// A keyless provider can be added and moved with setProvider alone.
	if code, raw := with(t, p.env, limited, "PUT", "/api/v0/providers/keyless",
		`{"label":"Keyless","url":"http://127.0.0.1:11434"}`); code != http.StatusOK {
		t.Fatalf("setProvider-only keyless add: %d %s", code, raw)
	}
	if code, raw := with(t, p.env, limited, "PUT", "/api/v0/providers/keyless",
		`{"label":"Keyless","url":"https://127.0.0.1:9999"}`); code != http.StatusOK {
		t.Fatalf("setProvider-only keyless move: %d %s", code, raw)
	}

	// An existing secret attached to a new provider needs setSecret, so a
	// provider-only key cannot make a fresh destination use someone's key.
	const orphanKey = "sk-orphan-provider-key-00001111222233334444"
	if resp, raw := secretCall(t, p.env, "PUT", "/api/v0/secrets/model/orphan",
		`{"value":"`+orphanKey+`"}`, "If-Match", "*"); resp.StatusCode != http.StatusOK {
		t.Fatalf("set orphan secret: %d %s", resp.StatusCode, raw)
	}
	code, raw = with(t, p.env, limited, "PUT", "/api/v0/providers/orphan",
		`{"label":"Orphan","url":"https://127.0.0.1:11434"}`)
	if code != http.StatusForbidden || !strings.Contains(raw, `"action":"setSecret"`) {
		t.Fatalf("setProvider-only provider with existing secret: %d %s", code, raw)
	}
	for _, e := range providerList(t, p) {
		if e.Name == "orphan" {
			t.Fatalf("a provider with an existing key was stored without setSecret: %+v", e)
		}
	}
}

// A provider read failure answers 500 with fixed wording, stores nothing, does
// not publish a changed provider list, and does not let a write claim success.
func TestProviderReadFailureChangesNothing(t *testing.T) {
	t.Parallel()
	p := newProvidersEnv(t)
	if resp, raw := send(t, p.env, "PUT", "/api/v0/providers/base", "",
		`{"label":"Base","url":"http://127.0.0.1:11434"}`); resp.StatusCode != http.StatusOK {
		t.Fatalf("base provider: %d %s", resp.StatusCode, raw)
	}
	fs := &failingProviderStore{DB: p.db}
	p.env.api.cfg.Settings = fs
	fs.setFail(true)
	changed := len(p.changedCalls())
	settings := len(settingsEvents(t, p.store))

	resp, raw := send(t, p.env, "PUT", "/api/v0/providers/new", "",
		`{"label":"New","url":"http://127.0.0.1:11434"}`)
	if resp.StatusCode != http.StatusInternalServerError || !strings.Contains(raw, "the providers could not be read") || strings.Contains(raw, "RAW-") {
		t.Fatalf("PUT on provider read failure: %d %s", resp.StatusCode, raw)
	}
	resp, raw = send(t, p.env, "DELETE", "/api/v0/providers/base", "", "")
	if resp.StatusCode != http.StatusInternalServerError || !strings.Contains(raw, "the providers could not be read") || strings.Contains(raw, "RAW-") {
		t.Fatalf("DELETE on provider read failure: %d %s", resp.StatusCode, raw)
	}
	if got := len(p.changedCalls()); got != changed {
		t.Fatalf("provider read failure called ProvidersChanged %d times, want %d", got, changed)
	}
	if got := len(settingsEvents(t, p.store)); got != settings {
		t.Fatalf("provider read failure recorded %d settings changes, want %d", got, settings)
	}
	fs.setFail(false)
	eps := providerList(t, p)
	if len(eps) != 1 || eps[0].Name != "base" {
		t.Fatalf("providers after failed writes = %+v", eps)
	}
}
