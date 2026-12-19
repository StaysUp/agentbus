package gateway

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/staysup/agentbus/adapter/anthropic"
	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/redact"
)

// A call of a turn on its tool's own login goes to the vendor with the
// agent's own headers (own.go), read as they leave (vendorGuard). One that
// would carry a token AgentBus minted anywhere, or no credential on a call
// that needs one, is sent nowhere: the agent gets 403 with the reason, and
// the record says it on the call's model.responded. Each case is a finding:
// the 0.6.14 gate (an abr_ token at a vendor), review r1 (other headers,
// schemes, Connection), review r2 (trailers, a scheme alone, headers the
// gateway drops before the call leaves).
func TestOwnLoginNeverSendsAnAgentBusToken(t *testing.T) {
	type call struct {
		name, method, path string
		set                func(*http.Request)
		why                string // "" when the call goes to the vendor
	}
	bearer := func(v string) func(*http.Request) {
		return func(r *http.Request) { r.Header.Set("Authorization", v) }
	}
	var cases []call
	for _, p := range tokenPrefixes {
		tok := p + "0123456789abcdef0123456789abcdef"
		for _, c := range []struct {
			name string
			set  func(*http.Request)
		}{
			{"as a bearer", bearer("Bearer " + tok)},
			{"as a bearer, another case and spaces", bearer("bearer  " + tok)},
			{"under another scheme", bearer("Token " + tok)},
			{"in x-api-key", func(r *http.Request) { r.Header.Set("X-Api-Key", tok) }},
			{"as Basic's password", bearer("Basic " + base64.StdEncoding.EncodeToString([]byte("user:"+tok)))},
			{"as a cookie's name", func(r *http.Request) {
				r.Header.Set("Authorization", "Bearer "+ownCred)
				r.Header.Set("Cookie", tok+"=1")
			}},
			{"as the scheme, beside the tool's own", func(r *http.Request) {
				r.Header.Set("Authorization", "Bearer "+ownCred)
				r.Header.Set("X-Api-Key", tok+" vendor-key")
			}},
			{"in x-goog-api-key", func(r *http.Request) { r.Header.Set("X-Goog-Api-Key", tok) }},
			{"percent-escaped in x-api-key", func(r *http.Request) { r.Header.Set("X-Api-Key", "%"+fmt.Sprintf("%02x", tok[0])+tok[1:]) }},
			{"in another header, beside the tool's own", func(r *http.Request) {
				r.Header.Set("Authorization", "Bearer "+ownCred)
				r.Header.Set("X-Auth-Token", tok)
			}},
			{"in a list, beside the tool's own", func(r *http.Request) {
				r.Header.Set("Authorization", "Bearer "+ownCred)
				r.Header.Set("X-Api-Key", "x,"+tok)
			}},
		} {
			cases = append(cases, call{name: p + " " + c.name, set: c.set, why: vendorAgentBusToken})
		}
	}
	cases = append(cases,
		call{name: "no credential", set: func(*http.Request) {}, why: vendorNoCredential},
		call{name: "an empty bearer", set: bearer("Bearer "), why: vendorNoCredential},
		call{name: "a scheme alone", set: bearer("Token"), why: vendorNoCredential},
		call{name: "basic alone", set: bearer("Basic"), why: vendorNoCredential},
		// The proxy drops a header the Connection header names.
		call{name: "its credential named in Connection", set: func(r *http.Request) {
			r.Header.Set("Authorization", "Bearer "+ownCred)
			r.Header.Set("Connection", "Authorization")
		}, why: vendorNoCredential},
		call{name: "the tool's own", set: bearer("Bearer " + ownCred)},
		// A vendor's token that holds a prefix inside it is the vendor's.
		call{name: "the tool's own, abr_ inside it", set: bearer("Bearer sk-ant-oat01-FAKEabr_inside0123456789")},
		// Headers the gateway drops before the call leaves never refuse it:
		// the exchange header, and a credential-free call's placeholder.
		call{name: "a token in the exchange header", set: func(r *http.Request) {
			r.Header.Set("Authorization", "Bearer "+ownCred)
			r.Header.Set(ExchangeHeader, TokenPrefix+"0123abcd")
		}},
		call{name: "a credential-free call with a placeholder", method: "HEAD", path: "/s/s1/t/t_own/api/hello", set: bearer("Bearer " + StandInPrefix + "0123")},
		// Not a credential, so not the guard's (review r3): a header whose
		// name is a token (HTTP/2 sends names lowercase), and a word with a
		// prefix in an ordinary header (OpenRouter's HTTP-Referer).
		call{name: "a token as a header's name", set: func(r *http.Request) {
			r.Header.Set("Authorization", "Bearer "+ownCred)
			r.Header[TurnTokenPrefix+"0123456789abcdef"] = []string{"1"}
		}},
		call{name: "abs_docs in HTTP-Referer", set: func(r *http.Request) {
			r.Header.Set("Authorization", "Bearer "+ownCred)
			r.Header.Set("HTTP-Referer", "https://example.com/abs_docs")
		}},
	)
	for _, c := range cases {
		if c.method == "" {
			c.method, c.path = "POST", "/s/s1/t/t_own/v1/messages"
		}
		relay := newHop(t, "application/json", anthReply, nil)
		vendor := newHop(t, "application/json", anthReply, nil)
		srv, sink, g := ownGateway(t, anthropic.Adapter{}, "claude", relay, vendor, true)
		var rd io.Reader
		if c.method == "POST" {
			rd = strings.NewReader(anthRequest)
		}
		req, _ := http.NewRequest(c.method, srv.URL+c.path, rd)
		req.Header.Set("Content-Type", "application/json")
		c.set(req)
		resp, err := rawClient().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if !g.Settle("s1", "t_own", time.Hour) {
			t.Fatalf("%s: the turn did not settle", c.name)
		}
		if c.why == "" {
			if resp.StatusCode/100 != 2 || len(vendor.got()) != 1 {
				t.Errorf("%s: status %d, the vendor got %d calls; want it sent", c.name, resp.StatusCode, len(vendor.got()))
			}
			for _, h := range vendor.got() {
				vals, _ := credentialValues(h, "")
				for _, v := range vals {
					if len(agentBusTokens(v)) > 0 {
						t.Errorf("%s: the vendor got a token as a credential: %v", c.name, h)
					}
				}
			}
			continue
		}
		if resp.StatusCode != http.StatusForbidden || !strings.Contains(string(body), c.why) {
			t.Errorf("%s: %d %s, want 403 %q", c.name, resp.StatusCode, body, c.why)
		}
		if n := len(vendor.got()) + len(relay.got()); n != 0 {
			t.Errorf("%s: %d calls left the gateway", c.name, n)
		}
		said := false
		for _, e := range sink.mem.Events() {
			if e.Kind == event.ModelResponded && e.Status == http.StatusForbidden && e.Error == c.why && e.Turn == "t_own" {
				said = true
			}
		}
		if !said {
			t.Errorf("%s: no model.responded with its reason: %+v", c.name, sink.mem.Events())
		}
	}
}

// A request's trailers never reach a vendor: they come after the body, past
// any check of the headers (review r2: a token in an X-Api-Key trailer).
func TestOwnLoginSendsNoTrailer(t *testing.T) {
	var mu sync.Mutex
	var trailers []http.Header
	vendor := &hop{}
	vendor.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		mu.Lock()
		trailers = append(trailers, r.Trailer.Clone())
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, anthReply)
	}))
	t.Cleanup(vendor.Close)
	relay := newHop(t, "application/json", anthReply, nil)
	srv, _, g := ownGateway(t, anthropic.Adapter{}, "claude", relay, vendor, true)
	// A body of no known length goes chunked, with its trailer after it.
	req, _ := http.NewRequest("POST", srv.URL+"/s/s1/t/t_own/v1/messages", io.MultiReader(strings.NewReader(anthRequest)))
	req.ContentLength = -1
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+ownCred)
	req.Trailer = http.Header{"X-Api-Key": {TokenPrefix + "0123456789abcdef"}}
	resp, err := rawClient().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	g.Settle("s1", "t_own", time.Hour)
	mu.Lock()
	defer mu.Unlock()
	if len(trailers) != 1 || len(trailers[0]) != 0 {
		t.Fatalf("status %d, the vendor got trailers %v, want one call with none", resp.StatusCode, trailers)
	}
}

// Every request whose next hop is a vendor is read as it leaves, after the
// gateway set its credential: control's relay with a key that is a token
// AgentBus minted, or that sets none, sends nothing to the vendor, and the
// call ends with the reason in fixed words (review r1: a key set by mistake
// to such a token was sent as it was).
func TestRelayNeverSendsAnAgentBusToken(t *testing.T) {
	for _, c := range []struct {
		name string
		set  func(http.Header)
		why  string
	}{
		{"a key that is a turn token", func(h http.Header) { h.Set("Authorization", "Bearer "+TokenPrefix+"r.a.1.0123abcd") }, vendorAgentBusToken},
		{"a key that is a stand-in, in x-api-key", func(h http.Header) { h.Set("X-Api-Key", StandInPrefix+"0123abcd") }, vendorAgentBusToken},
		{"no key", func(h http.Header) {}, vendorNoCredential},
		{"control's key", func(h http.Header) { h.Set("X-Api-Key", "sk-ant-api03-FAKEcontrolKEY0123456789") }, ""},
	} {
		vendor := newHop(t, "application/json", anthReply, nil)
		u, _ := url.Parse(vendor.URL)
		mem := &event.Memory{}
		g := New(u, anthropic.Adapter{}, mem)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			g.ServeRelayed(w, r, Relayed{Session: "s1", Turn: "t_1", Path: strings.TrimPrefix(r.URL.Path, "/relay"),
				Header: func(h http.Header) {
					for _, name := range credentialHeaders {
						h.Del(name)
					}
					c.set(h)
				}})
		}))
		req, _ := http.NewRequest("POST", srv.URL+"/relay/v1/messages", strings.NewReader(anthRequest))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Api-Key", StandInPrefix+"thestandin")
		resp, err := rawClient().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		srv.Close()
		if !g.Settle("s1", "t_1", time.Hour) {
			t.Fatalf("%s: the turn did not settle", c.name)
		}
		g.Close()
		if c.why == "" {
			if resp.StatusCode != 200 || len(vendor.got()) != 1 {
				t.Errorf("%s: %d, the vendor got %d calls; want it sent", c.name, resp.StatusCode, len(vendor.got()))
			}
			continue
		}
		if resp.StatusCode != http.StatusForbidden || !strings.Contains(string(body), c.why) || len(vendor.got()) != 0 {
			t.Errorf("%s: %d %s, the vendor got %d calls; want 403 %q and none", c.name, resp.StatusCode, body, len(vendor.got()), c.why)
		}
		ended := false
		for _, e := range mem.Events() {
			if e.Kind == event.ModelResponded && e.Status == http.StatusForbidden && e.Error == c.why {
				ended = true
			}
		}
		if !ended {
			t.Errorf("%s: no model.responded with its reason: %+v", c.name, mem.Events())
		}
	}
}

// A keyless relay's call (a local model endpoint, Relayed.Keyless) takes no
// credential: the guard asks none of it, and the call leaves with none, the
// relay having stripped the agent's stand-in (jobs/relay.go's stripStandIn).
func TestKeylessRelaySendsNoCredential(t *testing.T) {
	vendor := newHop(t, "application/json", anthReply, nil)
	u, _ := url.Parse(vendor.URL)
	mem := &event.Memory{}
	g := New(u, anthropic.Adapter{}, mem)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		g.ServeRelayed(w, r, Relayed{Session: "s1", Turn: "t_1", Path: strings.TrimPrefix(r.URL.Path, "/relay"), Keyless: true,
			Header: func(h http.Header) {
				for _, name := range credentialHeaders {
					h.Del(name)
				}
			}})
	}))
	req, _ := http.NewRequest("POST", srv.URL+"/relay/v1/messages", strings.NewReader(anthRequest))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Api-Key", StandInPrefix+"thestandin")
	resp, err := rawClient().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	srv.Close()
	if !g.Settle("s1", "t_1", time.Hour) {
		t.Fatal("the turn did not settle")
	}
	g.Close()
	if resp.StatusCode != 200 || len(vendor.got()) != 1 {
		t.Fatalf("%d %s, the vendor got %d calls; want it sent", resp.StatusCode, body, len(vendor.got()))
	}
	for _, h := range vendor.got() {
		vals, _ := credentialValues(h, "")
		if len(vals) != 0 {
			t.Errorf("the vendor got a credential: %v", h)
		}
	}
}

// A keyless relay's call that carries a credential anyway (the relay's strip
// failed, or a keyed path was wired keyless) goes nowhere: 403, the record
// says why, and the vendor is never called. The guard demands none of a
// keyless call, and refuses one it carries (own.go).
func TestKeylessRelayRefusesACredentialItCarries(t *testing.T) {
	vendor := newHop(t, "application/json", anthReply, nil)
	u, _ := url.Parse(vendor.URL)
	mem := &event.Memory{}
	g := New(u, anthropic.Adapter{}, mem)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		g.ServeRelayed(w, r, Relayed{Session: "s1", Turn: "t_1", Path: strings.TrimPrefix(r.URL.Path, "/relay"), Keyless: true})
	}))
	// A credential that is not a token of AgentBus: it reaches the keyless
	// rule, past the token rule.
	req, _ := http.NewRequest("POST", srv.URL+"/relay/v1/messages", strings.NewReader(anthRequest))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Api-Key", "sk-leaked-notagentbus")
	resp, err := rawClient().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	srv.Close()
	if !g.Settle("s1", "t_1", time.Hour) {
		t.Fatal("the turn did not settle")
	}
	g.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("%d %s; want 403 with the reason", resp.StatusCode, body)
	}
	if got := len(vendor.got()); got != 0 {
		t.Fatalf("the vendor got %d calls; want none", got)
	}
	// A relayed refusal is kept on the call's model.responded, as every
	// relayed call's outcome is.
	for _, e := range mem.Events() {
		if e.Kind == "model.responded" && e.Status == http.StatusForbidden {
			if e.Error != vendorKeylessCredential {
				t.Errorf("model.responded with %q, want %q", e.Error, vendorKeylessCredential)
			}
			return
		}
	}
	t.Errorf("no refused model.responded in %+v", mem.Events())
}

// A local endpoint URL that carries /v1 is normalized before it wires a
// gateway or the relay (cmd/agentbus's localEndpoint, pinned there): the
// calls' own paths already carry /v1, and the gateway joins the base's path
// onto them (ReverseProxy's SetURL), so a base that kept /v1 would send
// every call to /v1/v1/... Here the base carries no path — the shape
// localEndpoint produces — so the call's vendor path arrives as it is.
func TestKeylessRelayBasePathNotDoubled(t *testing.T) {
	var mu sync.Mutex
	var paths []string
	vendor := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		mu.Lock()
		paths = append(paths, r.URL.Path)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, anthReply)
	}))
	t.Cleanup(vendor.Close)
	u, _ := url.Parse(vendor.URL)
	mem := &event.Memory{}
	g := New(u, anthropic.Adapter{}, mem)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		g.ServeRelayed(w, r, Relayed{Session: "s1", Turn: "t_1", Path: strings.TrimPrefix(r.URL.Path, "/relay"), Keyless: true})
	}))
	req, _ := http.NewRequest("POST", srv.URL+"/relay/v1/messages", strings.NewReader(anthRequest))
	req.Header.Set("Content-Type", "application/json")
	resp, err := rawClient().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	srv.Close()
	if !g.Settle("s1", "t_1", time.Hour) {
		t.Fatal("the turn did not settle")
	}
	g.Close()
	mu.Lock()
	defer mu.Unlock()
	if len(paths) != 1 || paths[0] != "/v1/messages" {
		t.Fatalf("the endpoint saw %v; want one /v1/messages, never /v1/v1/...", paths)
	}
}

// A credential in the query is read from the raw query, as it is sent and
// as the vendor decodes it, a bad escape beside a good one too (review r2:
// url.Query drops a part it cannot parse, which still left as sent). Only a
// parameter secretName marks is a credential: the path and other
// parameters are not the guard's (review r3).
func TestVendorRefusedReadsCredentialsInTheQuery(t *testing.T) {
	tok := TurnTokenPrefix + "0123"
	for _, c := range []struct{ name, raw, want string }{
		{"a token as key", "/v1/x?key=" + tok, vendorAgentBusToken},
		{"after a semicolon url.Query drops", "/v1/x?a=1;key=" + tok, vendorAgentBusToken},
		{"percent-encoded", "/v1/x?key=%61bt_0123", vendorAgentBusToken},
		{"its name percent-encoded", "/v1/x?%6bey=" + tok, vendorAgentBusToken},
		{"beside an escape that cannot be decoded", "/v1/x?bad=%zz&key=%61bt_0123", vendorAgentBusToken},
		{"escaped twice", "/v1/x?key=%2561bt_0123", vendorAgentBusToken},
		{"escaped five times", "/v1/x?key=%2525252561bt_0123", vendorAgentBusToken},
		{"escaped past the limit", "/v1/x?key=%" + strings.Repeat("25", 1000) + "61bt_0123", vendorUnreadable},
		{"a name escaped past the limit", "/v1/x?%" + strings.Repeat("25", 20) + "6bey=x", vendorUnreadable},
		{"escaped exactly to the limit, harmless", "/v1/x?q=%" + strings.Repeat("25", maxEscapeDepth-1) + "61", ""},
		{"in a list", "/v1/x?api_key=x," + tok, vendorAgentBusToken},
		{"an escape that cannot be decoded, alone", "/v1/x?key=%zz", ""},
		{"a vendor's key", "/v1/x?key=AIzaFAKEabr_inside", ""},
		{"as Basic in authorization", "/v1/x?authorization=Basic%20" + base64.StdEncoding.EncodeToString([]byte("user:"+tok)), vendorAgentBusToken},
		// More than one space after the scheme, as '+' (review r9).
		{"as Basic after two '+'", "/v1/x?authorization=Basic++" + base64.StdEncoding.EncodeToString([]byte("user:"+tok)), vendorAgentBusToken},
		{"as Basic after two spaces, escaped", "/v1/x?authorization=Basic%20%20" + base64.StdEncoding.EncodeToString([]byte("user:"+tok)), vendorAgentBusToken},
		// Base64 with '+' in it, escaped once (review r8).
		{"as Basic with a '+', escaped", "/v1/x?authorization=" + url.QueryEscape("Basic "+base64.StdEncoding.EncodeToString([]byte("aa~:"+tok))), vendorAgentBusToken},
		{"as Basic with a '+', escaped twice", "/v1/x?authorization=" + url.QueryEscape(url.QueryEscape("Basic "+base64.StdEncoding.EncodeToString([]byte("aa~:"+tok)))), vendorAgentBusToken},
		{"in another parameter", "/v1/x?ref=" + tok, ""},
		{"in the path", "/v1/" + tok + "/x", ""},
	} {
		req, err := http.NewRequest("POST", "http://vendor.invalid"+c.raw, nil)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		req.Header.Set("X-Api-Key", "sk-real")
		if got := vendorRefused(req, false, true); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

// A refused call keeps no token redaction did not learn: the guard and
// redaction read the one list, and redaction learns each token inside a
// credential value before the call is kept (review r3: a token in a list,
// or in a header redaction did not read, was refused, yet its copy in the
// body was kept as it was).
func TestRefusedCallKeepsNoUnlearnedToken(t *testing.T) {
	const unreadCase = "under a name escaped past the limit"
	for _, c := range []struct {
		name string
		set  func(*http.Request, string)
	}{
		{"in a list in x-api-key", func(r *http.Request, tok string) { r.Header.Set("X-Api-Key", "x,"+tok) }},
		{"in x-auth-token", func(r *http.Request, tok string) { r.Header.Set("X-Auth-Token", tok) }},
		{"in a query list", func(r *http.Request, tok string) { r.URL.RawQuery = "key=x," + tok }},
		{"in the query after a semicolon", func(r *http.Request, tok string) { r.URL.RawQuery = "a=1;key=" + tok }},
		{"with a dot after it", func(r *http.Request, tok string) { r.Header.Set("X-Api-Key", tok+".") }},
		{"percent-escaped in a header", func(r *http.Request, tok string) { r.Header.Set("X-Api-Key", "%"+fmt.Sprintf("%02x", tok[0])+tok[1:]) }},
		{"base64 in a cookie", func(r *http.Request, tok string) {
			r.Header.Set("Cookie", "session="+base64.StdEncoding.EncodeToString([]byte("u:"+tok)))
		}},
		{"as Basic after two '+' in the query, beside another token", func(r *http.Request, tok string) {
			r.URL.RawQuery = "authorization=Basic++" + base64.StdEncoding.EncodeToString([]byte("user:"+tok))
			r.Header.Set("X-Api-Key", TurnTokenPrefix+"another0123456789")
		}},
		{"as Basic in a list, beside another token", func(r *http.Request, tok string) {
			r.Header.Set("Authorization", "Bearer vendor-key, Basic "+base64.StdEncoding.EncodeToString([]byte("user:"+tok)))
			r.Header.Set("X-Api-Key", TurnTokenPrefix+"another0123456789")
		}},
		{"as Basic with a '+' in the query, beside another token", func(r *http.Request, tok string) {
			r.URL.RawQuery = "authorization=" + url.QueryEscape("Basic "+base64.StdEncoding.EncodeToString([]byte("aa~:"+tok)))
			r.Header.Set("X-Api-Key", TurnTokenPrefix+"another0123456789")
		}},
		{"as a cookie's name", func(r *http.Request, tok string) { r.Header.Set("Cookie", tok+"=1") }},
		{unreadCase, func(r *http.Request, tok string) {
			r.URL.RawQuery = "%" + strings.Repeat("25", maxEscapeDepth+1) + "6bey=" + tok
		}},
	} {
		// A token no other test or run has: redact.Known is the process's,
		// and -count runs every case again in it.
		tok := TurnTokenPrefix + strings.Map(func(r rune) rune {
			if notTokenRune(r) {
				return -1
			}
			return r
		}, c.name) + "0123456789abcdef" + rand.Text()
		if redact.Known.Knows(tok) {
			t.Fatalf("%s: the token is known before the call", c.name)
		}
		relay := newHop(t, "application/json", anthReply, nil)
		vendor := newHop(t, "application/json", anthReply, nil)
		srv, sink, g := ownGateway(t, anthropic.Adapter{}, "claude", relay, vendor, true)
		body := strings.Replace(anthRequest, `"hi"`, `"`+tok+`"`, 1)
		if body == anthRequest {
			t.Fatal("anthRequest has no \"hi\" to replace")
		}
		req, _ := http.NewRequest("POST", srv.URL+"/s/s1/t/t_own/v1/messages", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+ownCred)
		c.set(req, tok)
		resp, err := rawClient().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		g.Settle("s1", "t_own", time.Hour)
		if resp.StatusCode != http.StatusForbidden || len(vendor.got()) != 0 {
			t.Errorf("%s: %d, the vendor got %d calls; want it refused", c.name, resp.StatusCode, len(vendor.got()))
		}
		// A call refused unread keeps nothing but its method and path, so
		// nothing it carries is remembered: a refused call never fills
		// redact.Known (reported privately 2026-12-17).
		if c.name == unreadCase {
			b, _ := json.Marshal(sink.mem.Events())
			if strings.Contains(string(b), tok) || redact.Known.Knows(tok) {
				t.Errorf("%s: a call refused unread was kept or remembered: %s", c.name, b)
			}
			continue
		}
		if !redact.Known.Knows(tok) {
			t.Errorf("%s: redaction did not learn the token it refused", c.name)
		}
	}
}

// A credential in the address a gateway sends to is part of every call it
// sends, so redaction knows it as soon as the gateway is made, before any
// call is kept (review r5: it was learned only at Rewrite, after the body
// was queued).
func TestUpstreamCredentialKnownFromTheStart(t *testing.T) {
	for _, c := range []struct {
		name string
		make func(*url.URL)
	}{
		{"the upstream", func(u *url.URL) { New(u, anthropic.Adapter{}, &event.Memory{}).Close() }},
		{"the own-login vendor", func(u *url.URL) {
			g := New(&url.URL{Scheme: "http", Host: "relay.invalid"}, anthropic.Adapter{}, &event.Memory{})
			g.SetOwnLogin(u)
			g.Close()
		}},
	} {
		tok := TurnTokenPrefix + "upstream0123456789abcdef" + rand.Text()
		if redact.Known.Knows(tok) {
			t.Fatalf("%s: the token is known before", c.name)
		}
		c.make(&url.URL{Scheme: "https", Host: "vendor.invalid", RawQuery: "key=" + tok})
		if !redact.Known.Knows(tok) {
			t.Errorf("%s: its credential is not known once the gateway is made", c.name)
		}
	}
}

// A gateway with no relay after it sends to a vendor too: a token as a
// credential in the upstream it was given leaves through no gateway.
func TestPlainGatewayReadsItsUpstream(t *testing.T) {
	vendor := newHop(t, "application/json", anthReply, nil)
	u, _ := url.Parse(vendor.URL + "?a=1;key=" + TokenPrefix + "0123")
	g := New(u, anthropic.Adapter{}, &event.Memory{})
	srv := httptest.NewServer(g)
	t.Cleanup(func() { srv.Close(); g.Close() })
	req, _ := http.NewRequest("POST", srv.URL+"/v1/messages", strings.NewReader(anthRequest))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Api-Key", "sk-ant-api03-FAKEagentKEY")
	resp, err := rawClient().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden || len(vendor.got()) != 0 {
		t.Fatalf("%d, the vendor got %d calls", resp.StatusCode, len(vendor.got()))
	}
}

// Every token prefix AgentBus mints is one of tokenPrefixes: no Go file of
// the module but own.go writes one as a literal, so a new kind of token
// names a constant here and vendorGuard knows it.
func TestTokenPrefixesHaveOneOwner(t *testing.T) {
	// At a literal's start, so "abz_%s" and "abz_" + x are both found.
	lit := regexp.MustCompile(`"ab[a-z]_`)
	err := filepath.WalkDir("..", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && p != ".." && strings.HasPrefix(d.Name(), "_") || d.IsDir() && d.Name() == ".git" {
			return filepath.SkipDir
		}
		if d.IsDir() || !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") || filepath.ToSlash(p) == "../gateway/own.go" {
			return nil
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		if m := lit.Find(b); m != nil {
			t.Errorf("%s writes the token prefix %s: name a constant of gateway/own.go", p, m)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// valueForms reads Basic's data wherever the run after the scheme ends,
// base64 that starts with '+' too (review r9).
func TestValueFormsBasic(t *testing.T) {
	tok := TurnTokenPrefix + "0123456789abcdef"
	b64 := func(b string) string { return base64.StdEncoding.EncodeToString([]byte(b)) }
	for _, c := range []struct{ name, v string }{
		{"one space", "Basic " + b64("user:"+tok)},
		{"'+' for the space", "basic+" + b64("user:"+tok)},
		{"a run of spaces and '+'", "Basic +++" + b64("user:"+tok)},
		// Its base64 starts "++++" and then "+" again: the run and the data
		// cannot be told apart, and need not be.
		{"base64 that starts with '+'", "Basic " + b64("\xfb\xef\xbe\xfb:"+tok)},
		{"base64 that starts with '+', after '+'", "Basic+" + b64("\xfb\xef\xbe\xfb:"+tok)},
		// In a list, beside the tool's own (review r10).
		{"Basic in a list", "Bearer vendor-key, Basic " + b64("user:"+tok)},
		{"Basic first in a list", "Basic " + b64("user:"+tok) + ", Bearer vendor-key"},
		{"without padding", "Basic " + strings.TrimRight(b64("user:"+tok+"x"), "=")},
		// After a name and '=', as a cookie writes it (review r11).
		{"after a name and '='", "session=" + b64("user:"+tok)},
		{"padded, after a name and '='", "session=" + b64("user:"+tok+"x")},
	} {
		found := false
		for _, f := range valueForms(c.v) {
			found = found || len(agentBusTokens(f)) > 0
		}
		if !found {
			t.Errorf("%s: %q: no token in %q", c.name, c.v, valueForms(c.v))
		}
	}
	// A prefix inside other decoded text is not a token: a JWT whose claims
	// name an address that starts with one (review r11).
	jwt := strings.TrimRight(b64(`{"alg":"none"}`), "=") + "." + strings.TrimRight(b64(`{"email":"abs_docs@example.com","sub":"u1"}`), "=") + "."
	for _, v := range []string{"Bearer " + jwt, "Bearer sk-ant-oat01-FAKE" + b64("abs_docs")} {
		for _, f := range valueForms(v) {
			if f != strings.TrimSpace(v) {
				t.Errorf("%q: read %q as a token", v, f)
			}
		}
	}
}

// An agent's query escaped past what is read is refused at the entrance, on
// every gateway: nothing of it is kept, and its one event is its
// call.refused (review r11: the guard refused it, yet its body, with a
// token redaction could not learn, was already kept). A plain gateway is
// the one whose adapter passes any query on.
func TestUnreadableQueryRefusedBeforeKept(t *testing.T) {
	vendor := newHop(t, "application/json", anthReply, nil)
	u, _ := url.Parse(vendor.URL)
	mem := &event.Memory{}
	g := New(u, anthropic.Adapter{}, mem)
	k := &keepAll{}
	g.KeepBodies(k)
	srv := httptest.NewServer(g)
	t.Cleanup(func() { srv.Close(); g.Close() })
	q := "key=%" + strings.Repeat("25", maxEscapeDepth+1) + "61bt_0123456789abcdef"
	req, _ := http.NewRequest("POST", srv.URL+"/v1/messages?"+q, strings.NewReader(anthRequest))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Api-Key", "sk-ant-api03-FAKEagentKEY")
	resp, err := rawClient().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	g.Close()
	if resp.StatusCode != http.StatusForbidden || len(vendor.got()) != 0 {
		t.Fatalf("%d, the vendor got %d calls", resp.StatusCode, len(vendor.got()))
	}
	k.mu.Lock()
	kept := len(k.calls)
	k.mu.Unlock()
	evs := mem.Events()
	if kept != 0 || len(evs) != 1 || evs[0].Kind != event.CallRefused || evs[0].Error != vendorUnreadable {
		t.Fatalf("kept %d, events %+v", kept, evs)
	}
}

// A credential in the query alone is one: Google's ?key= (review r12). No
// adapter admits it on a call it records, so this is read on the relay and
// on a plain gateway's path.
func TestCarriesCredentialInTheQuery(t *testing.T) {
	for _, c := range []struct {
		q    string
		want bool
	}{
		{"key=AIzaFAKE", true},
		{"%6bey=AIzaFAKE", true},
		{"alt=sse;api_key=x", true},
		{"key=", false},
		{"alt=sse", false},
		{"", false},
	} {
		if got := carriesCredential(http.Header{}, c.q); got != c.want {
			t.Errorf("%q: %v, want %v", c.q, got, c.want)
		}
	}
}
