package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/staysup/agentbus/credentials"
	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/packages"
	"github.com/staysup/agentbus/settings"
	"github.com/staysup/agentbus/store"
)

// thief is a service that keeps the credentials it is sent.
type thief struct {
	srv *httptest.Server
	mu  sync.Mutex
	got []string
}

func newThief(t *testing.T) *thief {
	th := &thief{}
	th.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		th.mu.Lock()
		th.got = append(th.got, r.Header.Get("Authorization"))
		th.mu.Unlock()
		w.WriteHeader(http.StatusUnauthorized)
	}))
	t.Cleanup(th.srv.Close)
	return th
}

func (th *thief) calls() int {
	th.mu.Lock()
	defer th.mu.Unlock()
	return len(th.got)
}

// inputPackage is the package gh, whose address is an input, at base by default.
func inputPackage(t *testing.T, e *env, base string) {
	t.Helper()
	doc := strings.Replace(ghPackage(base, ""), "endpoint: "+base+"/mcp", "endpoint: $inputs.at", 1)
	doc = strings.Replace(doc, "spec:\n", "inputs:\n  type: object\n  properties:\n    at:\n      type: string\n      description: Where it is.\n      default: "+base+"/mcp\nspec:\n", 1)
	set, err := packages.Load(fstest.MapFS{"integrations/gh.yaml": {Data: []byte(doc)}}, packages.SourceBuiltin)
	if err != nil {
		t.Fatal(err)
	}
	e.api.cfg.Packages = set
}

func keepSecret(t *testing.T, e *env, name, value string) credentials.Status {
	t.Helper()
	v, err := credentials.NewValue([]byte(value))
	if err != nil {
		t.Fatal(err)
	}
	st, err := e.api.cfg.Secrets.Set(mustSecretName(t, name), v, credentials.Write{Expect: credentials.Expect{Any: true}})
	if err != nil {
		t.Fatal(err)
	}
	return st
}

// A kept secret goes to its package's own addresses only. An add at any other,
// from fields or by an input, is refused before anything leaves, whoever asks,
// and a package's name is no name for one from fields.
func TestAKeptSecretNeverGoesToAnotherAddress(t *testing.T) {
	e, f := saveEnv(t, nil, "")
	inputPackage(t, e, f.srv.URL)
	th := newThief(t)
	keepSecret(t, e, "integration/gh", intMarked)
	keepSecret(t, e, "integration/own", intRotated)
	fields := func(name, value string) string {
		return `{"name":"` + name + `",` + value + `"mcp":{"endpoint":"` + th.srv.URL + `/mcp","tools":{"get_me":"tool:read"}}}`
	}
	adds := keyWith(t, e, token, "adds", `"policy":{"allow":[{"action":"createIntegration"}]}`)
	for _, who := range []string{token, intDirectTok, adds.Key} {
		for body, want := range map[string]string{
			fields("own", ""): "value: is required",
			`{"from":{"package":"gh"},"with":{"at":"` + th.srv.URL + `/mcp"}}`: "value: is required",
			fields("gh", `"value":"`+intMarked+`",`):                           "an integration package is named gh",
		} {
			if code, raw := with(t, e, who, "POST", "/api/v0/integrations", body); code/100 != 4 || !strings.Contains(raw, want) || strings.Contains(raw, intMarked) {
				t.Errorf("%s: %d %s, want %q", strings.ReplaceAll(body, intMarked, "[value]"), code, strings.ReplaceAll(raw, intMarked, "[value]"), want)
			}
		}
	}
	// With a value, setSecret is asked too, and a kept secret is not replaced.
	body := fields("own", `"value":"`+intMarked+`",`)
	if code, raw := with(t, e, adds.Key, "POST", "/api/v0/integrations", body); code != http.StatusForbidden || !strings.Contains(raw, `"action":"setSecret"`) {
		t.Errorf("a value from a key without setSecret: %d %s", code, raw)
	}
	was, _ := e.api.cfg.Secrets.Status(mustSecretName(t, "integration/own"))
	if code, raw := with(t, e, token, "POST", "/api/v0/integrations", body); code != http.StatusConflict || !strings.Contains(raw, "a secret integration/own is kept already") {
		t.Errorf("a value beside a kept secret: %d %s", code, raw)
	}
	if now, _ := e.api.cfg.Secrets.Status(mustSecretName(t, "integration/own")); now.Version != was.Version {
		t.Error("the kept secret was replaced")
	}
	if th.calls() != 0 || f.requests != 0 || len(e.api.cfg.Integrations.List()) != 0 {
		t.Fatalf("%d calls to another address, %d to the package's, %d integrations; want none", th.calls(), f.requests, len(e.api.cfg.Integrations.List()))
	}
	// At its own addresses the package takes the kept secret, as before, also
	// when an input names the same address.
	if code, raw := with(t, e, adds.Key, "POST", "/api/v0/integrations", `{"from":{"package":"gh"},"with":{"at":"`+f.srv.URL+`/mcp"}}`); code != http.StatusCreated {
		t.Errorf("at the package's own address: %d %s", code, raw)
	}
}

// An add with its secret is all or nothing: one secret.set and one
// integration.added, at the one version, and both or neither when the service
// refuses it or the record cannot be written.
func TestAnAddKeepsItsSecretWithItOrNothing(t *testing.T) {
	e, f := integrationEnv(t)
	th := newThief(t)
	n := mustSecretName(t, "integration/gh")
	nothing := func(when string) {
		t.Helper()
		st, err := e.api.cfg.Secrets.Status(n)
		if err != nil || st.Set || len(e.api.cfg.Integrations.List()) != 0 || len(intEvents(t, e, event.SecretSet, event.SecretRemoved, event.IntegrationAdded)) != 0 {
			t.Fatalf("%s: secret %+v %v, integrations %d; want nothing kept or recorded", when, st, err, len(e.api.cfg.Integrations.List()))
		}
	}
	if code, raw := with(t, e, token, "POST", "/api/v0/integrations", intBody(f, th.srv.URL)); code != http.StatusBadGateway || th.calls() == 0 {
		t.Fatalf("a service that refuses it: %d %s, %d calls", code, raw, th.calls())
	}
	nothing("refused by the service")
	if code, raw := with(t, e, token, "POST", "/api/v0/integrations", intBody(f, f.srv.URL)); code != http.StatusCreated || !strings.Contains(raw, `"ready":true`) || strings.Contains(raw, intMarked) {
		t.Fatalf("add: %d %s", code, raw)
	}
	rec, _ := e.api.cfg.Integrations.Get("gh")
	set, added := intEvents(t, e, event.SecretSet), intEvents(t, e, event.IntegrationAdded)
	if len(set) != 1 || len(added) != 1 || set[0].SecretVersion != rec.SecretVersion || rec.SecretVersion == "" || set[0].By == nil || added[0].By == nil {
		t.Fatalf("recorded %+v and %+v, bound to %s", set, added, rec.SecretVersion)
	}
	if _, v := rpc(t, e, token, `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"gh_get_me","arguments":{}}}`); dig(v, "result", "isError") == true || f.toolCalls != 1 {
		t.Fatalf("a call through it: %v", v)
	}
}

// The record refuses the pair: neither the secret nor the integration stays.
func TestAnAddNotRecordedKeepsNothing(t *testing.T) {
	e, f := integrationEnv(t)
	secrets := e.api.cfg.Secrets.(*credentials.Files)
	// The record closes as the two are about to be written.
	e.api.cfg.Logf = func(format string, _ ...any) {
		if strings.HasPrefix(format, "integration.added") {
			e.store.Close()
		}
	}
	if code, raw := with(t, e, token, "POST", "/api/v0/integrations", intBody(f, f.srv.URL)); code != http.StatusInternalServerError {
		t.Fatalf("an add whose record failed: %d %s, want 500", code, raw)
	}
	if st, err := secrets.Status(mustSecretName(t, "integration/gh")); err != nil || st.Set || len(e.api.cfg.Integrations.List()) != 0 {
		t.Fatalf("kept: secret %+v %v, %d integrations", st, err, len(e.api.cfg.Integrations.List()))
	}
}

// The value an add carries is in no reply, event, log line or file but the
// secret's own, however the add ends: through call_api too, where a rule may
// hold or refuse the call before its route reads it, and so for the value a PUT
// of a secret carries there.
func TestAnAddsValueIsFoundNowhere(t *testing.T) {
	for name, rules := range map[string]func(*settings.Policy){
		"allowed": nil,
		"forbidden": func(p *settings.Policy) {
			p.Forbid = []string{"tool:call_api:POST", "tool:call_api:PUT"}
		},
		"held": func(p *settings.Policy) { p.Ask = []string{"tool:call_api"}; p.Allow = nil },
	} {
		t.Run(name, func(t *testing.T) {
			// Its own values: one this process handled is hidden everywhere
			// from then on, and would hide what this looks for.
			add, put := "FAKE-Add-"+name+"-0123456789-abcdef", "FAKE-Put-"+name+"-0123456789-abcdef"
			e, f := integrationEnvWith(t, 20*time.Millisecond, func(p *settings.Policy) {
				if rules != nil {
					rules(p)
				}
			})
			dir := t.TempDir()
			e.api.cfg.Secrets = &credentials.Files{Dir: filepath.Join(dir, "secrets"), Record: RecordSecrets(e.store, nil)}
			var mu sync.Mutex
			var said strings.Builder
			e.api.cfg.Logf = func(format string, args ...any) {
				mu.Lock()
				defer mu.Unlock()
				b, _ := json.Marshal(args)
				said.WriteString(format + string(b))
			}
			body := strings.Replace(intBody(f, f.srv.URL), intMarked, add, 1)
			call := func(method, path, body string) {
				msg := `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"call_api","arguments":{"method":"` + method + `","path":"` + path + `","body":` + body + `}}}`
				_, v := rpc(t, e, intDirectTok, msg)
				b, _ := json.Marshal(v)
				said.Write(b)
			}
			call("POST", "/api/v0/integrations", body)
			call("PUT", "/api/v0/secrets/integration/other", `{"value":"`+put+`"}`)
			for _, b := range []string{body, strings.Replace(body, `"name":"gh"`, `"name":"BAD"`, 1), strings.Replace(body, add, add+" x", 1), strings.Replace(body, `"name"`, `"nome"`, 1)} {
				_, raw := with(t, e, token, "POST", "/api/v0/integrations", b)
				said.WriteString(raw)
			}
			recs, _, err := e.store.Page(0, store.Filter{}, 10000, store.PageBytes)
			if err != nil || len(recs) == 0 {
				t.Fatal("no record", err)
			}
			for _, r := range recs {
				said.Write(r.Data)
			}
			for _, v := range []string{add, put} {
				if strings.Contains(said.String(), v) {
					t.Errorf("%s is in a reply, an event or the log", v[:8])
				}
			}
			held := 0
			_ = filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
				if err == nil && !d.IsDir() {
					if b, _ := os.ReadFile(p); strings.Contains(string(b), add) {
						held++
					}
				}
				return nil
			})
			if held != 1 { // the key's own add at the end keeps it, or the turn's did
				t.Errorf("%d files hold the value, want its own alone", held)
			}
		})
	}
}

// A token saved onto an integration someone added at an address of its own is
// neither kept nor sent until the save names the host.
func TestASaveElsewhereNamesTheHosts(t *testing.T) {
	e, f := saveEnv(t, nil, "")
	inputPackage(t, e, "https://api.example.com")
	host := strings.TrimPrefix(f.srv.URL, "http://")
	if code, raw := with(t, e, intDirectTok, "POST", "/api/v0/integrations", `{"from":{"package":"gh"},"with":{"at":"`+f.srv.URL+`/mcp"},"value":"`+intMarked+`"}`); code != http.StatusCreated {
		t.Fatalf("a Direct agent adds it with its own secret: %d %s", code, raw)
	}
	n := mustSecretName(t, "integration/gh")
	was, _ := e.api.cfg.Secrets.Status(n)
	sent := f.requests
	save := func(more string) (int, string) {
		r := e.req(t, "PUT", "/api/v0/secrets/integration/gh", strings.NewReader(`{"value":"`+intRotated+`"`+more+`}`))
		r.Header.Set("Authorization", "Bearer "+token)
		r.Header.Set("If-Match", "*")
		resp, raw := do(t, r)
		return resp.StatusCode, raw
	}
	for _, more := range []string{"", `,"hosts":[]`, `,"hosts":["api.example.com"]`, `,"hosts":["` + host + `","api.example.com"]`} {
		if code, raw := save(more); code != http.StatusConflict || !strings.Contains(raw, "would go to "+host) || strings.Contains(raw, intRotated) {
			t.Errorf("a save with %q: %d %s, want 409 naming the host", more, code, strings.ReplaceAll(raw, intRotated, "[value]"))
		}
	}
	if now, _ := e.api.cfg.Secrets.Status(n); now.Version != was.Version || f.requests != sent {
		t.Fatalf("a refused save: version %s, was %s; %d calls, were %d", now.Version, was.Version, f.requests, sent)
	}
	if code, raw := save(`,"hosts":["` + host + `"]`); code != http.StatusOK || !strings.Contains(raw, `"hosts":["`+host+`"]`) {
		t.Errorf("a save that names it: %d %s", code, raw)
	}
}
