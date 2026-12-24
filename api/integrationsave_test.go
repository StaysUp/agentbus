package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"github.com/staysup/agentbus/credentials"
	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/integration"
	"github.com/staysup/agentbus/packages"
	"github.com/staysup/agentbus/settings"
	"github.com/staysup/agentbus/store"
	"github.com/staysup/agentbus/testwait"
)

// ghPackage is a made-up package named gh, its service at base; mcp is more
// of its mcp form's fields.
func ghPackage(base, mcp string) string {
	return `package: gh
kind: integration
version: 1
title: GH
description: A made-up service.
spec:
  name: gh
  title: GH
  mcp:
    endpoint: ` + base + `/mcp
    tools: {get_me: tool:read}
    repository: "{owner}/{repo}"
` + mcp
}

// saveEnv is integrationEnv with no secret kept and the package gh, whose
// service is front, or the fake itself when front is nil.
func saveEnv(t *testing.T, front http.Handler, mcp string) (*env, *fakeService) {
	t.Helper()
	e, f := integrationEnv(t)
	if err := e.api.cfg.Secrets.Remove(mustSecretName(t, "integration/gh"), credentials.Write{Expect: credentials.Expect{Any: true}}); err != nil {
		t.Fatal(err)
	}
	base := f.srv.URL
	if front != nil {
		srv := httptest.NewServer(front)
		t.Cleanup(srv.Close)
		base = srv.URL
	}
	set, err := packages.Load(fstest.MapFS{"integrations/gh.yaml": {Data: []byte(ghPackage(base, mcp))}}, packages.SourceBuiltin)
	if err != nil {
		t.Fatal(err)
	}
	e.api.cfg.Packages = set
	return e, f
}

// saveSecret sets integration/gh to value with tok, whatever is kept.
func saveSecret(t *testing.T, e *env, tok, value string) SecretSaved {
	t.Helper()
	r := e.req(t, "PUT", "/api/v0/secrets/integration/gh", strings.NewReader(`{"value":"`+value+`"}`))
	r.Header.Set("Authorization", "Bearer "+tok)
	r.Header.Set("If-Match", "*")
	resp, raw := do(t, r)
	var out SecretSaved
	if resp.StatusCode != http.StatusOK || strings.Contains(raw, value) || json.Unmarshal([]byte(raw), &out) != nil {
		t.Fatalf("save: %d %s", resp.StatusCode, strings.ReplaceAll(raw, value, "[value]"))
	}
	if !out.Set || out.Version == "" || resp.Header.Get("ETag") != `"`+out.Version+`"` {
		t.Fatalf("the secret's status: %+v", out.SecretStatus)
	}
	return out
}

func listInts(t *testing.T, e *env, tok string) IntegrationList {
	t.Helper()
	code, raw := with(t, e, tok, "GET", "/api/v0/integrations", "")
	var l IntegrationList
	if code != 200 || json.Unmarshal([]byte(raw), &l) != nil || strings.Contains(raw, intMarked) {
		t.Fatalf("list: %d %s", code, raw)
	}
	return l
}

// Saving a package's secret makes its integration, ready, and the list moves
// it from packages to integrations. Saving again replaces the secret and
// keeps the integration. Another name is only a secret.
func TestSavingTheSecretMakesTheIntegration(t *testing.T) {
	e, f := saveEnv(t, nil, "")
	l := listInts(t, e, token)
	if len(l.Integrations) != 0 || len(l.Packages) != 1 {
		t.Fatalf("before: %+v", l)
	}
	if p := l.Packages[0]; p.Package != "gh" || p.Title != "GH" || p.Secret != "integration/gh" || p.Ready ||
		p.SecretSet == nil || *p.SecretSet || !strings.Contains(p.Why, "no secret integration/gh is set") {
		t.Fatalf("the package before: %+v", p)
	}
	s := saveSecret(t, e, token, intMarked)
	if i := s.Integration; i == nil || i.Name != "gh" || i.Title != "GH" || !i.Added || !i.Ready || i.Why != "" {
		t.Fatalf("the save: %+v", i)
	}
	l = listInts(t, e, token)
	if len(l.Integrations) != 1 || len(l.Packages) != 0 {
		t.Fatalf("after: %+v", l)
	}
	was := l.Integrations[0]
	if !was.Ready || was.SecretSet == nil || !*was.SecretSet || was.From == nil || was.From.Package != "gh" || was.SecretVersion != s.Version {
		t.Fatalf("the integration: %+v", was)
	}
	evs := intEvents(t, e, event.IntegrationAdded)
	if len(evs) != 1 || evs[0].Integration != "gh" || evs[0].Package == nil || evs[0].By == nil || evs[0].By.Kind != event.ByPerson {
		t.Fatalf("recorded %+v", evs)
	}
	s = saveSecret(t, e, token, intRotated)
	if i := s.Integration; i == nil || i.Added || !i.Ready {
		t.Fatalf("saved again: %+v", i)
	}
	now := listInts(t, e, token).Integrations[0]
	if !now.Added.Equal(was.Added) || now.SecretVersion != s.Version || len(intEvents(t, e, event.IntegrationAdded)) != 1 {
		t.Fatalf("saved again, the integration: %+v", now)
	}
	_, v := rpc(t, e, mcpWriteTok, `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"gh_get_me","arguments":{"owner":"o","repo":"r"}}}`)
	if dig(v, "result", "isError") == true || f.toolCalls != 1 {
		t.Fatalf("a turn's call: %v", v)
	}
	// The call is in the record: who, the repository, the status, the size
	// and the secret's version, never its value.
	done := intEvents(t, e, event.IntegrationCompleted)
	if c := done[len(done)-1]; c.ToolName != "gh_get_me" || c.Repository != "o/r" || c.Status != 200 || c.IntegrationBytes == 0 ||
		c.SecretVersion != s.Version || c.By == nil || c.By.Turn != "t_1" {
		t.Fatalf("the call recorded: %+v by %+v", c, c.By)
	}
	r := e.req(t, "PUT", "/api/v0/secrets/integration/other", strings.NewReader(`{"value":"`+intMarked+`"}`))
	r.Header.Set("If-None-Match", "*")
	if resp, raw := do(t, r); resp.StatusCode != 200 || strings.Contains(raw, `"integration":`) {
		t.Fatalf("a secret of no package: %d %s", resp.StatusCode, raw)
	}
}

// A service that refuses the token, or that no answer comes from, keeps the
// secret, and the save and the list say why. Saving again, or an add with
// the secret kept, works later.
func TestSavedSecretStaysWhenTheServiceDoesNotTakeIt(t *testing.T) {
	for _, c := range []struct {
		name   string
		status int // 0 drops the connection
		want   string
		later  func(*testing.T, *env)
	}{
		{"refused, then saved again", 401, "refused the token (401)", func(t *testing.T, e *env) {
			if i := saveSecret(t, e, token, intRotated).Integration; i == nil || !i.Added || !i.Ready {
				t.Fatalf("saved again: %+v", i)
			}
		}},
		{"not reached, then added", 0, "could not be reached", func(t *testing.T, e *env) {
			if code, raw := with(t, e, token, "POST", "/api/v0/integrations", `{"from":{"package":"gh"}}`); code != http.StatusCreated || !strings.Contains(raw, `"ready":true`) {
				t.Fatalf("added later: %d %s", code, raw)
			}
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			var f *fakeService
			var refuse atomic.Bool
			refuse.Store(true)
			e, f := saveEnv(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case !refuse.Load():
					f.srv.Config.Handler.ServeHTTP(w, r)
				case c.status == 0:
					panic(http.ErrAbortHandler)
				default:
					w.WriteHeader(c.status)
				}
			}), "")
			s := saveSecret(t, e, token, intMarked)
			if i := s.Integration; i == nil || i.Added || i.Ready || !strings.Contains(i.Why, c.want) {
				t.Fatalf("the save: %+v", i)
			}
			if st, err := e.api.cfg.Secrets.Status(mustSecretName(t, "integration/gh")); err != nil || !st.Set || st.Version != s.Version {
				t.Fatalf("the secret: %+v %v", st, err)
			}
			l := listInts(t, e, token)
			if len(l.Integrations) != 0 || len(l.Packages) != 1 || l.Packages[0].Ready || !*l.Packages[0].SecretSet || !strings.Contains(l.Packages[0].Why, c.want) {
				t.Fatalf("the list: %+v", l)
			}
			// A Copy turn is not told whether a secret is set.
			if p := listInts(t, e, mcpWriteTok).Packages[0]; p.SecretSet != nil || p.Why != "it is not added" {
				t.Fatalf("a Copy turn reads: %+v", p)
			}
			refuse.Store(false)
			c.later(t, e)
			if l := listInts(t, e, token); len(l.Integrations) != 1 || !l.Integrations[0].Ready || len(l.Packages) != 0 {
				t.Fatalf("later: %+v", l)
			}
		})
	}
}

// An integration kept says when its service stops taking its token, from the
// record, and that it is ready again once a call is taken.
func TestIntegrationReadyFollowsTheRecord(t *testing.T) {
	var f *fakeService
	var refuse atomic.Bool
	e, f := saveEnv(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if refuse.Load() {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		f.srv.Config.Handler.ServeHTTP(w, r)
	}), "")
	saveSecret(t, e, token, intMarked)
	call := func() {
		t.Helper()
		rpc(t, e, mcpWriteTok, `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"gh_get_me","arguments":{}}}`)
	}
	refuse.Store(true)
	call()
	if i := listInts(t, e, token).Integrations[0]; i.Ready || !strings.Contains(i.Why, "refused the token (401)") {
		t.Fatalf("after a refused call: %+v", i.IntegrationState)
	}
	// Another secret the service refuses: kept, bound, and not ready.
	if i := saveSecret(t, e, token, intRotated).Integration; i == nil || i.Added || i.Ready || !strings.Contains(i.Why, "refused the token (401)") {
		t.Fatalf("another secret refused: %+v", i)
	}
	refuse.Store(false)
	call()
	if i := listInts(t, e, token).Integrations[0]; !i.Ready || i.Why != "" {
		t.Fatalf("after a call the service took: %+v", i.IntegrationState)
	}
	// Its secret removed: not ready, in the store's words.
	if err := e.api.cfg.Secrets.Remove(mustSecretName(t, "integration/gh"), credentials.Write{Expect: credentials.Expect{Any: true}}); err != nil {
		t.Fatal(err)
	}
	if i := listInts(t, e, token).Integrations[0]; i.Ready || *i.SecretSet || !strings.Contains(i.Why, "no secret integration/gh is set") {
		t.Fatalf("with no secret: %+v", i.IntegrationState)
	}
}

// Two saves at once make one integration, bound to the secret kept. Each
// one's read of the service is held until both secrets are set.
func TestTwoSavesMakeOneIntegration(t *testing.T) {
	var f *fakeService
	arrived, release := make(chan struct{}, 2), make(chan struct{})
	e, f := saveEnv(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		default:
			arrived <- struct{}{}
			<-release
		}
		f.srv.Config.Handler.ServeHTTP(w, r)
	}), "")
	saved := make([]SecretSaved, 2)
	var wg sync.WaitGroup
	for i, value := range []string{intMarked, intRotated} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r := e.req(t, "PUT", "/api/v0/secrets/integration/gh", strings.NewReader(`{"value":"`+value+`"}`))
			r.Header.Set("If-Match", "*")
			resp, err := http.DefaultClient.Do(r)
			if err != nil {
				t.Error(err)
				return
			}
			defer resp.Body.Close()
			if resp.StatusCode != 200 || json.NewDecoder(resp.Body).Decode(&saved[i]) != nil {
				t.Errorf("save %d: %d", i, resp.StatusCode)
			}
		}()
		testwait.Recv(t, "the save's read of the service", arrived)
	}
	close(release)
	wg.Wait()
	l := listInts(t, e, token)
	if len(l.Integrations) != 1 || !l.Integrations[0].Ready || len(intEvents(t, e, event.IntegrationAdded)) != 1 {
		t.Fatalf("kept: %+v", l)
	}
	added := 0
	for _, s := range saved {
		if s.Integration == nil {
			t.Fatalf("a save says nothing of the integration: %+v", s)
		}
		if s.Integration.Added {
			added++
			if s.Version != l.Integrations[0].SecretVersion {
				t.Error("the integration is bound to the secret that was replaced")
			}
		}
	}
	if added != 1 {
		t.Errorf("%d saves say they added it", added)
	}
}

// noIntegrationKey makes a key that neither adds nor removes the integration on
// names: its save of a secret adds none.
func noIntegrationKey(t *testing.T, e *env, name, on string) string {
	t.Helper()
	code, raw := with(t, e, token, "POST", "/api/v0/keys", `{"name":"`+name+`","policy":{"forbid":[{"action":"createIntegration","on":"`+on+`"},{"action":"removeIntegration","on":"`+on+`"}]}}`)
	var m MadeKey
	if code != http.StatusCreated || json.Unmarshal([]byte(raw), &m) != nil {
		t.Fatalf("make key: %d %s", code, raw)
	}
	return m.Key
}

// A save takes its own secret only: one that finds another in its place sends
// it nowhere and adds nothing.
func TestASaveTakesItsOwnSecretOnly(t *testing.T) {
	e, f := saveEnv(t, nil, "")
	held := noIntegrationKey(t, e, "held", "Integration::gh")
	first := saveSecret(t, e, held, intMarked).Version
	saveSecret(t, e, held, intRotated)
	r := e.req(t, "PUT", "/api/v0/secrets/integration/gh", nil)
	p, _ := e.api.cfg.Packages.Get(packages.KindIntegration, "gh")
	rec, err := e.api.recordFrom(p, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.api.makeIntegration(r, rec, first, nil); !errors.Is(err, errSecretMoved) || f.requests != 0 {
		t.Fatalf("a save whose secret was replaced: %v, %d requests", err, f.requests)
	}
}

// A secret replaced once the service has answered with its tools, so the edge
// has no more calls to refuse, is still found as the integration is kept:
// none is kept bound to a secret that is gone.
func TestASecretReplacedAtTheLastMomentAddsNothing(t *testing.T) {
	var e *env
	var f *fakeService
	e, f = saveEnv(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		if strings.Contains(string(b), `"tools/list"`) {
			setIntSecret(t, e)
		}
		r.Body = io.NopCloser(bytes.NewReader(b))
		f.srv.Config.Handler.ServeHTTP(w, r)
	}), "")
	i := saveSecret(t, e, token, intRotated).Integration
	if i == nil || i.Added || i.Ready || !strings.Contains(i.Why, "was set again or removed while it was being added") {
		t.Fatalf("the save: %+v", i)
	}
	if l := listInts(t, e, token); len(l.Integrations) != 0 {
		t.Fatalf("kept: %+v", l)
	}
}

// Who adds an integration is a line of the key, never who holds it: a Direct
// turn's save adds it, and so does a key a turn made.
func TestATurnsSaveAddsItsIntegration(t *testing.T) {
	for _, made := range []bool{false, true} {
		e, _ := saveEnv(t, nil, "")
		tok := intDirectTok
		if made {
			tok = makeKeyAs(t, e, intDirectTok, "made by a turn").Key
		}
		if i := saveSecret(t, e, tok, intMarked).Integration; i == nil || !i.Added || !i.Ready {
			t.Fatalf("made by a turn %v: the save: %+v", made, i)
		}
		if code, raw := with(t, e, tok, "DELETE", "/api/v0/integrations/gh", ""); code != http.StatusNoContent {
			t.Fatalf("made by a turn %v: the remove: %d %s", made, code, raw)
		}
	}
}

// A key whose lines do not hold createIntegration on the integration keeps the
// secret and sends it nowhere. Its POST and its remove are refused by the line.
func TestAForbidStopsAnIntegration(t *testing.T) {
	e, f := saveEnv(t, nil, "")
	held := noIntegrationKey(t, e, "held", "Integration::gh")
	if i := saveSecret(t, e, held, intMarked).Integration; i == nil || i.Added || i.Ready || !strings.Contains(i.Why, "may not createIntegration") {
		t.Fatalf("the save: %+v", i)
	}
	refused := func(method, path, body string) {
		t.Helper()
		code, raw := with(t, e, held, method, path, body)
		if code != http.StatusForbidden || !strings.Contains(raw, `"on":"Integration::gh"`) || !strings.Contains(raw, "forbid") {
			t.Fatalf("%s %s: %d %s", method, path, code, raw)
		}
	}
	refused("POST", "/api/v0/integrations", `{"from":{"package":"gh"}}`)
	if f.requests != 0 || len(listInts(t, e, token).Integrations) != 0 {
		t.Fatalf("a refused add reached the service %d times, or added it", f.requests)
	}
	other := noIntegrationKey(t, e, "other", "Integration::linear")
	if code, raw := with(t, e, other, "POST", "/api/v0/integrations", `{"from":{"package":"gh"}}`); code != http.StatusCreated {
		t.Fatalf("a forbid on another integration: %d %s", code, raw)
	}
	refused("DELETE", "/api/v0/integrations/gh", "")
}

// pastLimit is a context whose time is up once passed is closed: a test's
// hand in place of the machine's clock.
type pastLimit struct {
	context.Context
	passed chan struct{}
}

func (p pastLimit) Done() <-chan struct{} { return p.passed }
func (p pastLimit) Err() error {
	select {
	case <-p.passed:
		return context.DeadlineExceeded
	default:
		return nil
	}
}

// A service that takes the connection and never answers holds neither a
// save nor an add once the limit has passed: the secret stays, and why says
// so. It may stop at the first request or a later one.
func TestAServiceThatNeverAnswersHoldsNoSave(t *testing.T) {
	for _, stopsAt := range []string{"initialize", "tools/list"} {
		t.Run(stopsAt, func(t *testing.T) {
			var f *fakeService
			arrived, quit := make(chan struct{}, 8), make(chan struct{})
			e, f := saveEnv(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				b, _ := io.ReadAll(r.Body)
				if strings.Contains(string(b), `"method":"`+stopsAt+`"`) {
					arrived <- struct{}{}
					<-quit
					return
				}
				if r.Method == http.MethodDelete {
					t.Error("the session's end was sent once the limit had passed")
				}
				w.Header().Set("Mcp-Session-Id", "s1")
				r.Body = io.NopCloser(bytes.NewReader(b))
				f.srv.Config.Handler.ServeHTTP(w, r)
			}), "")
			t.Cleanup(func() { close(quit) }) // before the service closes
			limits := make(chan chan struct{}, 2)
			e.api.limit = func(ctx context.Context, d time.Duration) (context.Context, context.CancelFunc) {
				if d != outsideLimit {
					t.Errorf("the limit is %s", d)
				}
				p := pastLimit{ctx, make(chan struct{})}
				limits <- p.passed
				return p, func() {}
			}
			ask := func(method, path, body string) string {
				t.Helper()
				done := make(chan string, 1)
				go func() {
					r := e.req(t, method, path, strings.NewReader(body))
					if method == "PUT" {
						r.Header.Set("If-Match", "*")
					}
					resp, err := http.DefaultClient.Do(r)
					if err != nil {
						done <- err.Error()
						return
					}
					defer resp.Body.Close()
					b, _ := io.ReadAll(resp.Body)
					done <- strconv.Itoa(resp.StatusCode) + " " + string(b)
				}()
				passed := testwait.Recv(t, "the read's limit", limits)
				testwait.Recv(t, "the request the service holds", arrived)
				close(passed)
				return testwait.Recv(t, "the reply once the limit has passed", done)
			}
			const words = "the integration's service did not answer in time"
			raw := ask("PUT", "/api/v0/secrets/integration/gh", `{"value":"`+intMarked+`"}`)
			if !strings.HasPrefix(raw, "200 ") || !strings.Contains(raw, words) || !strings.Contains(raw, `"added":false,"ready":false`) {
				t.Fatalf("the save: %s", raw)
			}
			if st, err := e.api.cfg.Secrets.Status(mustSecretName(t, "integration/gh")); err != nil || !st.Set {
				t.Fatalf("the secret: %+v %v", st, err)
			}
			if raw := ask("POST", "/api/v0/integrations", `{"from":{"package":"gh"}}`); !strings.HasPrefix(raw, "502 ") || !strings.Contains(raw, "nothing was added: "+words) {
				t.Fatalf("the add: %s", raw)
			}
			if l := listInts(t, e, token); len(l.Integrations) != 0 || l.Packages[0].Why != words {
				t.Fatalf("the list: %+v", l)
			}
		})
	}
}

// A turn's own calls get no limit: outside is asked for none.
func TestATurnsCallHasNoLimit(t *testing.T) {
	e, f := saveEnv(t, nil, "")
	saveSecret(t, e, token, intMarked)
	e.api.limit = func(ctx context.Context, _ time.Duration) (context.Context, context.CancelFunc) {
		t.Error("a turn's call was given a limit")
		return ctx, func() {}
	}
	rpc(t, e, mcpWriteTok, `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"gh_get_me","arguments":{}}}`)
	if f.toolCalls != 1 {
		t.Fatalf("%d calls", f.toolCalls)
	}
}

// A package whose server takes no credential is added with no secret, and
// nothing goes with its calls.
func TestAPackageThatNeedsNoSecret(t *testing.T) {
	var f *fakeService
	var auths atomic.Int64
	e, f := saveEnv(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			auths.Add(1)
		}
		f.srv.Config.Handler.ServeHTTP(w, r)
	}), "    auth: none\n")
	if p := listInts(t, e, token).Packages[0]; p.Secret != "" || p.SecretSet != nil {
		t.Fatalf("the package: %+v", p)
	}
	code, raw := with(t, e, token, "POST", "/api/v0/integrations", `{"from":{"package":"gh"}}`)
	if code != http.StatusCreated || !strings.Contains(raw, `"ready":true`) {
		t.Fatalf("add: %d %s", code, raw)
	}
	_, v := rpc(t, e, mcpWriteTok, `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"gh_get_me","arguments":{}}}`)
	if dig(v, "result", "isError") == true || f.toolCalls != 1 || auths.Load() != 0 {
		t.Fatalf("a call: %v, %d credentials", v, auths.Load())
	}
}

// setUnchecked sets the secret and binds the integration to it, and stops
// there: what a save whose check runs, or was cut off, leaves.
func setUnchecked(t *testing.T, e *env) {
	t.Helper()
	setIntSecret(t, e)
	st, err := e.api.cfg.Secrets.Status(mustSecretName(t, "integration/gh"))
	if err != nil || e.api.cfg.Integrations.Bind("gh", st.Version) != nil {
		t.Fatal("not bound")
	}
}

// A Copy turn, which may not know which secrets are set, reads the same
// bytes whatever keeps an integration from being ready, and nothing that
// changes as the secret is set again. The person reads the reason.
func TestACopyTurnReadsOneReasonOnly(t *testing.T) {
	var f *fakeService
	var refuse atomic.Bool
	e, f := saveEnv(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if refuse.Load() {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		f.srv.Config.Handler.ServeHTTP(w, r)
	}), "")
	reads := func() string {
		t.Helper()
		_, list := with(t, e, mcpWriteTok, "GET", "/api/v0/integrations", "")
		_, one := with(t, e, mcpWriteTok, "GET", "/api/v0/integrations/gh", "")
		if strings.Contains(list+one, "secret_version") || strings.Contains(list+one, "secret_set") {
			t.Fatalf("a Copy turn reads of the secret: %s %s", list, one)
		}
		return list + one
	}
	saveSecret(t, e, token, intMarked)
	ready := reads()
	saveSecret(t, e, token, intRotated)
	if got := reads(); got != ready || !strings.Contains(got, `"ready":true`) {
		t.Fatalf("ready, and after another set:\n%s\n%s", ready, got)
	}
	want := ""
	for _, c := range []struct {
		name, person string
		make         func()
	}{
		{"unchecked", "has not been checked yet", func() { setUnchecked(t, e) }},
		{"refused", "refused the token (401)", func() { refuse.Store(true); saveSecret(t, e, token, intRotated) }},
		{"not bound", "was set again or removed", func() { setIntSecret(t, e) }},
		{"not set", "no secret integration/gh is set", func() {
			if err := e.api.cfg.Secrets.Remove(mustSecretName(t, "integration/gh"), credentials.Write{Expect: credentials.Expect{Any: true}}); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		c.make()
		if i := listInts(t, e, token).Integrations[0]; i.Ready || !strings.Contains(i.Why, c.person) {
			t.Fatalf("%s, the person reads: %+v", c.name, i.IntegrationState)
		}
		got := reads()
		if want == "" {
			want = got
		}
		if got != want || strings.Count(got, notReady) != 2 {
			t.Errorf("%s, a Copy turn reads\n%s\nwant\n%s", c.name, got, want)
		}
	}
}

// With an MCP server, an integration is ready only by an answer in the
// record to a call with the secret it takes now: not while a new secret is
// being checked, nor when the check was cut off. One with no MCP server has
// nothing to check it with.
func TestUncheckedIsNotReady(t *testing.T) {
	var f *fakeService
	var hold atomic.Bool
	arrived, release := make(chan struct{}, 1), make(chan struct{})
	e, f := saveEnv(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if hold.CompareAndSwap(true, false) {
			arrived <- struct{}{}
			<-release
		}
		f.srv.Config.Handler.ServeHTTP(w, r)
	}), "")
	state := func() IntegrationState { return listInts(t, e, token).Integrations[0].IntegrationState }
	saveSecret(t, e, token, intMarked)
	setUnchecked(t, e)
	if s := state(); s.Ready || s.Why != unchecked {
		t.Fatalf("its check cut off: %+v", s)
	}
	hold.Store(true)
	done := make(chan int, 1)
	go func() {
		r := e.req(t, "PUT", "/api/v0/secrets/integration/gh", strings.NewReader(`{"value":"`+intRotated+`"}`))
		r.Header.Set("If-Match", "*")
		resp, err := http.DefaultClient.Do(r)
		if err != nil {
			done <- 0
			return
		}
		resp.Body.Close()
		done <- resp.StatusCode
	}()
	testwait.Recv(t, "the check", arrived)
	s := state()
	close(release)
	if code := testwait.Recv(t, "the save", done); code != 200 || s.Ready || s.Why != unchecked {
		t.Fatalf("while it is checked: %+v, the save %d", s, code)
	}
	if s := state(); !s.Ready || s.Why != "" {
		t.Fatalf("once checked: %+v", s)
	}
	if err := e.api.cfg.Integrations.Remove("gh", nil); err != nil {
		t.Fatal(err)
	}
	if code, raw := with(t, e, token, "POST", "/api/v0/integrations", `{"name":"own","value":"`+intMarked+`","git":{"endpoint":"`+f.srv.URL+`/git","user":"x"}}`); code != http.StatusCreated || !strings.Contains(raw, `"ready":true`) {
		t.Fatalf("with no MCP server: %d %s", code, raw)
	}
}

// Saving the secret again serves the tools the service lists with it: a new
// description, and no tool it lists no more. A read that fails keeps those
// there were, and tools read with a secret replaced since are not kept.
func TestSavingAgainServesTheToolsReadWithIt(t *testing.T) {
	var f *fakeService
	var says atomic.Value // the tool's description; "": not listed; "401": refused
	says.Store("The first.")
	lists := listing(&f, &says, nil)
	e, f := saveEnv(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if says.Load() == "401" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		lists.ServeHTTP(w, r)
	}), "")
	served := func() string {
		t.Helper()
		_, v := rpc(t, e, mcpWriteTok, `{"jsonrpc":"2.0","id":3,"method":"tools/list"}`)
		b, _ := json.Marshal(v)
		return string(b)
	}
	saveSecret(t, e, token, intMarked)
	old, _ := e.api.cfg.Integrations.Get("gh")
	if s := served(); !strings.Contains(s, "The first.") {
		t.Fatalf("served: %s", s)
	}
	says.Store("The second.")
	saveSecret(t, e, token, intRotated)
	if s := served(); !strings.Contains(s, "The second.") || strings.Contains(s, "The first.") {
		t.Fatalf("saved again, served: %s", s)
	}
	r := e.req(t, "PUT", "/api/v0/secrets/integration/gh", nil)
	if err := e.api.keepTools(r, old); err != nil || !strings.Contains(served(), "The second.") {
		t.Fatalf("tools read with a secret replaced since: %v, %s", err, served())
	}
	says.Store("401")
	saveSecret(t, e, token, intMarked)
	if s := served(); !strings.Contains(s, "The second.") {
		t.Fatalf("a read that failed, served: %s", s)
	}
	says.Store("")
	saveSecret(t, e, token, intRotated)
	if s := served(); strings.Contains(s, "gh_get_me") {
		t.Fatalf("listed no more, served: %s", s)
	}
}

// listing is a front of the fake service whose tools/list answers what says
// holds: get_me with that description, or no tool for "".
func listing(f **fakeService, says *atomic.Value, onList func()) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		if !strings.Contains(string(b), `"method":"tools/list"`) {
			r.Body = io.NopCloser(bytes.NewReader(b))
			(*f).srv.Config.Handler.ServeHTTP(w, r)
			return
		}
		if onList != nil {
			onList()
		}
		var req struct {
			ID json.RawMessage `json:"id"`
		}
		_ = json.Unmarshal(b, &req)
		tools := []any{}
		if s := says.Load().(string); s != "" {
			tools = append(tools, map[string]any{"name": "get_me", "description": s, "inputSchema": map[string]any{"type": "object"}})
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{"tools": tools}})
	})
}

// addCustom adds a custom tool named name, which lists turns.
func addCustom(t *testing.T, e *env, name string) (int, string) {
	t.Helper()
	return with(t, e, token, "POST", "/api/v0/tools", `{"name":"`+name+`","description":"The person's own.","inputs":{"type":"object","properties":{}},"where":"control","run":{"kind":"api","method":"GET","path":"/api/v0/turns"}}`)
}

// An integration has every name of its tools from its add to its removal,
// served or not, so no custom tool takes one, and none it later serves
// stands before a person's.
func TestAnIntegrationKeepsItsNames(t *testing.T) {
	var f *fakeService
	var says atomic.Value
	says.Store("") // its server lists no tool
	e, f := saveEnv(t, listing(&f, &says, nil), "")
	saveSecret(t, e, token, intMarked)
	if code, raw := addCustom(t, e, "gh_get_me"); code != http.StatusConflict || !strings.Contains(raw, "the integration gh has this name") {
		t.Fatalf("a custom tool of a name not served: %d %s", code, raw)
	}
	if code, raw := addCustom(t, e, " gh_get_me "); code != http.StatusConflict {
		t.Fatalf("the same name with spaces around it: %d %s", code, raw)
	}
	says.Store("The service's.")
	saveSecret(t, e, token, intRotated)
	if code, raw := addCustom(t, e, "gh_get_me"); code != http.StatusConflict || !strings.Contains(raw, "the integration gh has this name") {
		t.Fatalf("a custom tool of a name served: %d %s", code, raw)
	}
	if st, ok := e.api.servedByName("gh_get_me"); !ok || !strings.Contains(st.def.Description, "The service's.") {
		t.Fatalf("served: %+v", st.def)
	}
	if code, raw := with(t, e, token, "DELETE", "/api/v0/integrations/gh", ""); code != http.StatusNoContent {
		t.Fatalf("remove: %d %s", code, raw)
	}
	if code, raw := addCustom(t, e, "gh_get_me"); code != http.StatusCreated {
		t.Fatalf("a custom tool once it is removed: %d %s", code, raw)
	}
	// The other order: the custom tool has the name, so nothing is asked of
	// the service and nothing is added.
	n := f.requests
	i := saveSecret(t, e, token, intMarked).Integration
	if i == nil || i.Added || !strings.Contains(i.Why, "a tool named gh_get_me is served already") || f.requests != n {
		t.Fatalf("an integration whose name a custom tool has: %+v, %d requests", i, f.requests-n)
	}
}

// A custom tool added while the integration's server is read has the name:
// the integration is not kept, and the person's tool stays the one served.
func TestAToolAddedWhileTheServerIsReadKeepsItsName(t *testing.T) {
	var e *env
	var f *fakeService
	var says atomic.Value
	says.Store("The service's.")
	added := 0
	e, f = saveEnv(t, listing(&f, &says, func() { added, _ = addCustom(t, e, "gh_get_me") }), "")
	i := saveSecret(t, e, token, intMarked).Integration
	if added != http.StatusCreated || i == nil || i.Added || !strings.Contains(i.Why, "a tool named gh_get_me is served already") {
		t.Fatalf("the tool %d, the save: %+v", added, i)
	}
	if st, ok := e.api.servedByName("gh_get_me"); !ok || !strings.Contains(st.def.Description, "The person's own.") {
		t.Fatalf("served: %+v", st.def)
	}
	if l := listInts(t, e, token); len(l.Integrations) != 0 {
		t.Fatalf("kept: %+v", l)
	}
}

// holdCall calls gh_get_me as a turn whose rules ask a person, and comes back
// once it is held: what it answers in the end, and the approval it waits for.
func holdCall(t *testing.T, e *env) (<-chan string, string) {
	t.Helper()
	held := make(chan string, 1)
	go func() {
		q := e.req(t, "POST", "/api/v0/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"gh_get_me","arguments":{}}}`))
		q.Header.Set("Authorization", "Bearer "+mcpWriteTok)
		resp, err := http.DefaultClient.Do(q)
		if err != nil {
			held <- err.Error()
			return
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		held <- string(b)
	}()
	var asks []event.Event
	testwait.Until(t, "the call is held", func() bool {
		asks = intEvents(t, e, event.ApprovalRequested)
		return len(asks) == 1
	})
	return held, asks[0].Approval
}

// A call that started while its tool was served, and one a person is asked
// about, send nothing once the integration serves the tool no more.
func TestALateCallOfAToolNotServedSendsNothing(t *testing.T) {
	var f *fakeService
	var says atomic.Value
	says.Store("The service's.")
	e, f := integrationEnvWith(t, time.Hour, func(p *settings.Policy) { p.Ask = []string{"tool:gh_get_me"} })
	front := httptest.NewServer(listing(&f, &says, nil))
	t.Cleanup(front.Close)
	if code, raw := with(t, e, token, "POST", "/api/v0/integrations", intBody(f, front.URL)); code != http.StatusCreated {
		t.Fatalf("add: %d %s", code, raw)
	}
	was, _ := e.api.servedByName("gh_get_me")
	r := e.req(t, "POST", "/api/v0/tools", nil)
	r = r.WithContext(context.WithValue(r.Context(), callerKey{}, &caller{}))
	held, ask := holdCall(t, e)
	// Its record as it is but for the tool: only the rule of what is served
	// stops the call, not the version of the secret.
	rec, _ := e.api.cfg.Integrations.Get("gh")
	mcp := *rec.MCP
	mcp.Tools = []integration.ServerTool{{Name: "get_me", Kind: integration.KindRead}}
	rec.MCP = &mcp
	if err := e.api.keepTools(r, rec); err != nil {
		t.Fatal(err)
	}
	e.api.changed(event.Event{Kind: event.ApprovalDecided, Session: "s1", Turn: "t_1", Approval: ask, Text: "allowed once by a person"}, "")
	const words = "no longer offers this tool"
	if got := testwait.Recv(t, "the held call's end", held); !strings.Contains(got, words) {
		t.Errorf("the held call: %s", got)
	}
	if res := e.api.runIntegration(r, was, nil); !res.IsError || !strings.Contains(res.Content[0].Text, words) {
		t.Errorf("a late call: %+v", res)
	}
	if f.toolCalls != 0 {
		t.Errorf("%d calls reached the service", f.toolCalls)
	}
}

// A call held for a person while its integration is removed and another added
// by its name sends nothing once allowed, to either: the person allowed the
// first one's call. The version of the secret is the same here, as with two
// that take none, so only the integration's identity stops it.
func TestAHeldCallNeverOutlivesItsIntegration(t *testing.T) {
	e, f := integrationEnvWith(t, time.Hour, func(p *settings.Policy) { p.Ask = []string{"tool:gh_get_me"} })
	if code, raw := with(t, e, token, "POST", "/api/v0/integrations", intBody(f, f.srv.URL)); code != http.StatusCreated {
		t.Fatalf("add: %d %s", code, raw)
	}
	held, ask := holdCall(t, e)
	rec, _ := e.api.cfg.Integrations.Get("gh")
	if err := e.api.cfg.Integrations.Remove("gh", nil); err != nil {
		t.Fatal(err)
	}
	rec.Added = rec.Added.Add(time.Second)
	if err := e.api.cfg.Integrations.Add(rec, nil); err != nil {
		t.Fatal(err)
	}
	e.api.changed(event.Event{Kind: event.ApprovalDecided, Session: "s1", Turn: "t_1", Approval: ask, Text: "allowed once by a person"}, "")
	if got := testwait.Recv(t, "the held call's end", held); !strings.Contains(got, "no longer offers this tool") || f.toolCalls != 0 {
		t.Errorf("the held call: %s; %d calls reached the service", got, f.toolCalls)
	}
}

// Removing an integration removes the secret its record names, and no other:
// one that takes none leaves a secret of its name, as a removal of none does.
func TestRemovingOneThatTakesNoSecretKeepsTheSecret(t *testing.T) {
	e, _ := saveEnv(t, nil, "    auth: none\n")
	if code, raw := with(t, e, token, "POST", "/api/v0/integrations", `{"from":{"package":"gh"}}`); code != http.StatusCreated {
		t.Fatalf("add: %d %s", code, raw)
	}
	saveSecret(t, e, token, intMarked)
	for _, want := range []int{http.StatusNoContent, http.StatusNotFound} {
		if code, raw := with(t, e, token, "DELETE", "/api/v0/integrations/gh", ""); code != want {
			t.Fatalf("remove: %d %s, want %d", code, raw, want)
		}
		if st, err := e.api.cfg.Secrets.Status(mustSecretName(t, "integration/gh")); err != nil || !st.Set {
			t.Fatalf("the secret after a %d: %+v %v", want, st, err)
		}
	}
}

// The token a save sends is in no event of the record.
func TestSavedTokenIsInNoEvent(t *testing.T) {
	e, _ := saveEnv(t, nil, "")
	saveSecret(t, e, token, intMarked)
	recs, _, err := e.store.Page(0, store.Filter{}, 1000, store.PageBytes)
	if err != nil || len(recs) == 0 {
		t.Fatal("no record", err)
	}
	for _, r := range recs {
		if strings.Contains(string(r.Data), intMarked) {
			t.Fatalf("a %s holds the token", r.Kind)
		}
	}
}
