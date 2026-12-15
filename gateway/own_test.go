package gateway

import (
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/staysup/agentbus/adapter"
	"github.com/staysup/agentbus/adapter/anthropic"
	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/redact"
)

// A turn on its tool's own login (own.go): the tool's own credential, made up
// here, a key turn's stand-in, and the account key the runner's probe made.
const (
	ownCred    = "sk-ant-oat01-OWNLOGIN-FAKE-0123456789abcdefOWN"
	ownStandIn = "abs_keyturn0123456789abcdef"
	ownAccount = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
)

// hop is a server that counts the calls it got and keeps their headers.
type hop struct {
	*httptest.Server
	mu    sync.Mutex
	calls []http.Header
}

func newHop(t *testing.T, contentType, reply string, h http.Header) *hop {
	t.Helper()
	p := &hop{}
	p.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		p.mu.Lock()
		p.calls = append(p.calls, r.Header.Clone())
		p.mu.Unlock()
		for k, vs := range h {
			w.Header()[k] = vs
		}
		w.Header().Set("Content-Type", contentType)
		io.WriteString(w, reply)
	}))
	t.Cleanup(p.Close)
	return p
}

func (p *hop) got() []http.Header {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]http.Header(nil), p.calls...)
}

// rememberedSink fails the test when an event is written before cred, when
// set, is known to redaction (redact.Known), and keeps every event.
type rememberedSink struct {
	t    *testing.T
	cred string
	mem  event.Memory
}

func (s *rememberedSink) Emit(e event.Event) {
	if s.cred != "" && redact.Known.Hide(s.cred) == s.cred {
		s.t.Errorf("event %s was written before the call's credential was remembered", e.Kind)
	}
	s.mem.Emit(e)
}

// ownGateway is a runner's gateway as cmd/agentbus wires it: calls go to
// relay unless the turn its path names is t_own, on its tool's own login,
// whose calls go to vendor. withOwn false leaves SetOwnLogin out, as on a
// key's gateway.
func ownGateway(t *testing.T, a adapter.Adapter, harnessName string, relay, vendor *hop, withOwn bool) (*httptest.Server, *rememberedSink, *Gateway) {
	t.Helper()
	ru, _ := url.Parse(relay.URL + "/relay/x")
	vu, _ := url.Parse(vendor.URL)
	sink := &rememberedSink{t: t}
	g := New(ru, a, sink)
	g.SendExchange()
	g.SetCredential(Credential{
		Turn: func(r *http.Request, session, turn string) *Refusal {
			if r.Header.Get("Authorization") != "Bearer "+ownStandIn || session != "s1" || turn != "t_key" {
				return &Refusal{Status: http.StatusUnauthorized, ContentType: "application/json", Body: []byte(`{"error":"no turn"}`)}
			}
			return nil
		},
		Read: func(*http.Request) (func(http.Header), Signin, *Refusal) { return nil, Signin{}, nil },
		Own: func(session, turn string) (Signin, bool) {
			if session == "s1" && turn == "t_own" {
				return Signin{Subscription: harnessName, Account: ownAccount}, true
			}
			return Signin{}, false
		},
	})
	if withOwn {
		g.SetOwnLogin(vu)
	}
	srv := httptest.NewServer(g)
	t.Cleanup(srv.Close)
	t.Cleanup(g.Close)
	return srv, sink, g
}

func ownPost(t *testing.T, srv *httptest.Server, path, cred, body string) int {
	t.Helper()
	req, _ := http.NewRequest("POST", srv.URL+path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+cred)
	resp, err := rawClient().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	return resp.StatusCode
}

// A key turn's call on the same gateway still goes to control's relay, with
// its stand-in and the exchange header, and never to the vendor.
func TestKeyTurnCallStillGoesToTheRelay(t *testing.T) {
	relay := newHop(t, "application/json", anthReply, nil)
	vendor := newHop(t, "application/json", anthReply, nil)
	srv, _, _ := ownGateway(t, anthropic.Adapter{}, "claude", relay, vendor, true)
	if st := ownPost(t, srv, "/s/s1/t/t_key/v1/messages", ownStandIn, anthRequest); st != 200 {
		t.Fatalf("status %d", st)
	}
	if n := len(vendor.got()); n != 0 {
		t.Errorf("the vendor got %d calls of a key turn", n)
	}
	got := relay.got()
	if len(got) != 1 || got[0].Get("Authorization") != "Bearer "+ownStandIn || got[0].Get(ExchangeHeader) == "" {
		t.Fatalf("relay got %+v", got)
	}
}

// A call whose path names no running turn is refused before anything: no
// vendor, no relay, no event, whatever credential it carries. So is an
// own-login turn's call on a gateway with no vendor address (a key's).
func TestOwnLoginCallOnNoRunningTurnIsRefused(t *testing.T) {
	for _, c := range []struct {
		name    string
		path    string
		withOwn bool
	}{
		{"a turn not running", "/s/s1/t/t_gone/v1/messages", true},
		{"no turn in the path", "/s/s1/v1/messages", true},
		{"another session", "/s/s2/t/t_own/v1/messages", true},
		{"a gateway with no vendor address", "/s/s1/t/t_own/v1/messages", false},
	} {
		relay := newHop(t, "application/json", anthReply, nil)
		vendor := newHop(t, "application/json", anthReply, nil)
		srv, sink, _ := ownGateway(t, anthropic.Adapter{}, "claude", relay, vendor, c.withOwn)
		// Refused at the entrance, before the reply: nothing comes later.
		if st := ownPost(t, srv, c.path, ownCred, anthRequest); st != http.StatusUnauthorized {
			t.Errorf("%s: status %d, want 401", c.name, st)
		}
		if len(relay.got())+len(vendor.got()) != 0 || len(sink.mem.Events()) != 0 {
			t.Errorf("%s: relay %d, vendor %d, events %d", c.name, len(relay.got()), len(vendor.got()), len(sink.mem.Events()))
		}
	}
}

const codexReplyForOwn = `{"model":"gpt-x","status":"completed","output":[],"usage":{"input_tokens":1,"output_tokens":1}}`

// Set-Cookie carries one cookie-pair before its first ';', then attributes
// (Path, Domain, Expires, SameSite) that are not credentials. Only the
// cookie's value is extracted, unquoted and percent-decoded, keeping any '='
// padding inside it and leaving attributes out.
func TestCredentialValuesSetCookie(t *testing.T) {
	h := http.Header{
		"Set-Cookie": {
			"session=FAKEsetCookieA0123456789==; Path=/; Domain=api.example.com; HttpOnly; Secure; SameSite=Strict",
			`quoted="FAKEsetCookieB0123456789"; Path=/`,
			"encoded=FAKE%2BsetCookieC0123456789; Path=/",
			"cleared=; Max-Age=0; Path=/",
		},
	}
	vals, readable := credentialValues(h, "")
	if !readable {
		t.Fatal("readable = false, want true")
	}
	for _, want := range []string{
		"FAKEsetCookieA0123456789==",
		"FAKEsetCookieB0123456789",
		"FAKE%2BsetCookieC0123456789",
		"FAKE+setCookieC0123456789",
	} {
		if !slices.Contains(vals, want) {
			t.Errorf("missing %q in %q", want, vals)
		}
	}
	for _, attr := range []string{"api.example.com", "Strict", "/"} {
		if slices.Contains(vals, attr) {
			t.Errorf("attribute %q extracted as credential: %q", attr, vals)
		}
	}
}
