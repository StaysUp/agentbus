//go:build integration

package gateway

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/staysup/agentbus/adapter"
	"github.com/staysup/agentbus/adapter/anthropic"
	"github.com/staysup/agentbus/adapter/chatcompletions"
	"github.com/staysup/agentbus/adapter/gemini"
	"github.com/staysup/agentbus/adapter/openai"
	"github.com/staysup/agentbus/body"
	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/store"
)

// A vendor that refuses a call can quote the credential it was sent in its
// error. The gateway records that error on model.responded; the record must
// hold no part of the key, in any API format. Every key here is made up.
func TestRefusalQuotingAKeyStoresNoKey(t *testing.T) {
	const (
		anthKey   = "sk-ant-api03-FAKEfake0123456789FAKEfake0123456789FAKEfake"
		projKey   = "sk-proj-FAKEfake0123456789FAKEfake0123456789FAKEfake"
		googleKey = "AIzaSyFAKEfake0123456789FAKEfake01234"
		orKey     = "sk-or-" + "v1-0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
		xaiKey    = "xai-FAKEfake0123456789FAKEfake0123456789FAKEfake0123456789"
		proxyKey  = "FAKEproxyValue0123456789"
		ghKey     = "ghp_FAKEfake0123456789FAKEfake0123456789"
		awsKey    = "AKIAIOSFODNN7EXAMPLE"
		jwt       = "eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiJmYWtlIn0.FAKEsignature0123456789_-abc"
		abKey     = "abs_a1b2c3d4e5f60718293a4b5c6d7e8f90a1b2c3d4"
		bearer    = "FAKEbearer0123456789.abcdef"
	)
	const (
		chatRequest   = `{"model":"m","messages":[{"role":"user","content":"hi"}]}`
		geminiRequest = `{"contents":[{"role":"user","parts":[{"text":"hi"}]}]}`
	)
	for _, c := range []struct {
		name, path, request, ctype string
		status                     int
		a                          adapter.Adapter
		body, key                  string
	}{
		{"Anthropic messages", "/v1/messages", okRequest, "application/json", 401, anthropic.Adapter{},
			`{"type":"error","error":{"type":"authentication_error","message":"invalid x-api-key ` + anthKey + `"}}`, anthKey},
		{"Anthropic messages, a streamed error", "/v1/messages", okRequest, "text/event-stream", 200, anthropic.Adapter{},
			"event: error\ndata: {\"type\":\"error\",\"error\":{\"type\":\"authentication_error\",\"message\":\"invalid x-api-key " + anthKey + "\"}}\n\n", anthKey},
		{"OpenAI chat completions", "/v1/chat/completions", chatRequest, "application/json", 401, chatcompletions.Adapter{},
			`{"error":{"message":"Incorrect API key provided: ` + projKey + `. You can find your API key at https://platform.openai.com/account/api-keys.","type":"invalid_request_error","code":"invalid_api_key"}}`, projKey},
		{"OpenAI responses", "/v1/responses", codexRequest, "application/json", 401, openai.Adapter{},
			`{"error":{"message":"Incorrect API key provided: ` + projKey + `.","type":"invalid_request_error","code":"invalid_api_key"}}`, projKey},
		{"Gemini", "/v1beta/models/gemini-x:generateContent", geminiRequest, "application/json", 403, gemini.Adapter{},
			`{"error":{"code":403,"message":"Consumer 'api_key:` + googleKey + `' has been suspended.","status":"PERMISSION_DENIED"}}`, googleKey},
		{"Gemini, a list", "/v1beta/models/gemini-x:streamGenerateContent", geminiRequest, "application/json", 400, gemini.Adapter{},
			`[{"error":{"code":400,"message":"API key not valid: ` + googleKey + `","status":"INVALID_ARGUMENT"}}]`, googleKey},
		{"OpenRouter", "/v1/chat/completions", chatRequest, "application/json", 401, chatcompletions.Adapter{},
			`{"error":{"message":"No auth credentials found for ` + orKey + `","code":401}}`, orKey},
		{"xAI", "/v1/chat/completions", chatRequest, "application/json", 400, chatcompletions.Adapter{},
			`{"code":"Client specified an invalid argument","error":"Incorrect API key provided: ` + xaiKey + `."}`, xaiKey},
		{"a proxy echoing X-Api-Key, as text", "/v1/messages", okRequest, "text/plain", 403, anthropic.Adapter{},
			"forbidden: X-Api-Key: " + proxyKey + " is not on the list", proxyKey},
		{"a GitHub token", "/v1/chat/completions", chatRequest, "application/json", 401, chatcompletions.Adapter{},
			`{"error":{"message":"Bad credentials ` + ghKey + `"}}`, ghKey},
		{"an AWS key id", "/v1/chat/completions", chatRequest, "application/json", 403, chatcompletions.Adapter{},
			`{"error":{"message":"The security token included in the request is invalid: ` + awsKey + `"}}`, awsKey},
		{"a JWT", "/v1/responses", codexRequest, "application/json", 401, openai.Adapter{},
			`{"error":{"message":"token ` + jwt + ` has expired"}}`, jwt},
		{"an AgentBus stand-in", "/v1/messages", okRequest, "application/json", 401, anthropic.Adapter{},
			`{"error":"unknown stand-in ` + abKey + `"}`, abKey},
		{"a Bearer token", "/v1/messages", okRequest, "text/plain", 401, anthropic.Adapter{},
			"refused header Authorization: Bearer " + bearer, bearer},
		// r1#3: Bearer and Basic credentials of letters only, no header name.
		{"r1#3 Bearer of letters", "/v1/messages", okRequest, "text/plain", 401, anthropic.Adapter{},
			"refused Bearer ABCDEFGHIJKLMNOPQRSTUVWXYZabcdef", "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdef"},
		{"r1#3 Basic of letters", "/v1/messages", okRequest, "text/plain", 401, anthropic.Adapter{},
			"refused Basic YWJjOmRlZmdoaWprbG1u", "YWJjOmRlZmdoaWprbG1u"},
		// r2#14: Bearer and small letters only.
		{"r2#14 Bearer of small letters", "/v1/messages", okRequest, "text/plain", 401, anthropic.Adapter{},
			"refused Bearer abcdefghijklmnopqrstuvwxyz", "abcdefghijklmnopqrstuvwxyz"},
		// r1#4: a named value on the next line, and one with a ; in it.
		{"r1#4 a value on the next line", "/v1/messages", okRequest, "application/json", 403, anthropic.Adapter{},
			"{\"detail\":\"refused\",\"api_key\":\n\"FAKEproxyNextLine0123456789\"}", "FAKEproxyNextLine0123456789"},
		{"r1#4 a value with a semicolon", "/v1/messages", okRequest, "text/plain", 403, anthropic.Adapter{},
			"refused X-Api-Key: FAKEproxy;secondPart0123456789 here", "secondPart0123456789"},
		// r1#5: a key past the adapters' 1 KiB bound on an error.
		{"r1#5 a key the bound cut", "/v1beta/models/gemini-x:generateContent", geminiRequest, "application/json", 403, gemini.Adapter{},
			`{"error":{"code":403,"message":"` + strings.Repeat("x", 1000) + " " + googleKey + `"}}`, googleKey},
		// r1#6: a JWT whose JSON has white space.
		{"r1#6 a JWT with spaces", "/v1/responses", codexRequest, "application/json", 401, openai.Adapter{},
			`{"error":{"message":"refused eyAiYWxnIjogIkhTMjU2IiB9.eyAic3ViIjogInNhbXBsZSIgfQ.FAKEsignature0123456789"}}`,
			"eyAic3ViIjogInNhbXBsZSIgfQ.FAKEsignature0123456789"},
		// cr#2: Authorization: Bearer and letters only.
		{"cr#2 Authorization, letters only", "/v1/messages", okRequest, "text/plain", 401, anthropic.Adapter{},
			"refused Authorization: Bearer abcdefghijklmnopqrstuvwx here", "abcdefghijklmnopqrstuvwx"},
		// cr#3: a quoted value with an escaped quote in it.
		{"cr#3 an escaped quote", "/v1/messages", okRequest, "text/plain", 401, anthropic.Adapter{},
			`refused password="first\"secondFAKE0123456789" end`, "secondFAKE0123456789"},
		// cr#4: a URL password holding an @.
		{"cr#4 a URL password with an @", "/v1/messages", okRequest, "text/plain", 502, anthropic.Adapter{},
			"connect postgres://alice:first@secondFAKE0123456789@db.example/app refused", "secondFAKE0123456789"},
	} {
		t.Run(c.name, func(t *testing.T) {
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				io.ReadAll(r.Body)
				w.Header().Set("Content-Type", c.ctype)
				w.WriteHeader(c.status)
				io.WriteString(w, c.body)
			}))
			defer upstream.Close()
			st, err := store.Open(filepath.Join(t.TempDir(), "events.db"))
			if err != nil {
				t.Fatal(err)
			}
			defer st.Close()
			u, _ := url.Parse(upstream.URL)
			gw := httptest.NewServer(New(u, c.a, st))
			defer gw.Close()

			resp, err := rawClient().Post(gw.URL+c.path, "application/json", strings.NewReader(c.request))
			if err != nil {
				t.Fatal(err)
			}
			io.ReadAll(resp.Body)
			resp.Body.Close()

			var recs []store.Record
			var responded bool
			for deadline := time.Now().Add(2 * time.Second); !responded && time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
				if recs, err = st.After(0, store.Filter{}, 100); err != nil {
					t.Fatal(err)
				}
				for _, r := range recs {
					responded = responded || r.Kind == event.ModelResponded
				}
			}
			if !responded {
				t.Fatalf("no model.responded stored: %v", recs)
			}
			var all strings.Builder
			for _, r := range recs {
				all.Write(r.Data)
				all.WriteByte('\n')
			}
			// No part of the key: its first and last 8 characters each.
			for _, part := range []string{c.key[:8], c.key[len(c.key)-8:]} {
				if strings.Contains(all.String(), part) {
					t.Errorf("the record holds %q of the key:\n%s", part, all.String())
				}
			}
			// The key is hidden, or past the bound and cut off whole (r1#5).
			if !strings.Contains(all.String(), `"error":"`) || !strings.Contains(all.String(), "[hidden]") && !strings.Contains(all.String(), "(cut)") {
				t.Errorf("the refusal's reason is not kept with the key hidden:\n%s", all.String())
			}
		})
	}
}

// r1#7: an ordinary count after a name ending in "tokens" is kept: the
// refusal stays readable.
func TestRefusalKeepsOrdinaryText(t *testing.T) {
	const msg = "request rejected: max_tokens=4096 is more than this model allows"
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(400)
		io.WriteString(w, `{"type":"error","error":{"type":"invalid_request_error","message":"`+msg+`"}}`)
	}))
	defer upstream.Close()
	st, err := store.Open(filepath.Join(t.TempDir(), "events.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	u, _ := url.Parse(upstream.URL)
	gw := httptest.NewServer(New(u, anthropic.Adapter{}, st))
	defer gw.Close()
	resp, err := rawClient().Post(gw.URL+"/v1/messages", "application/json", strings.NewReader(okRequest))
	if err != nil {
		t.Fatal(err)
	}
	io.ReadAll(resp.Body)
	resp.Body.Close()
	for deadline := time.Now().Add(2 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		recs, _ := st.After(0, store.Filter{}, 100)
		for _, r := range recs {
			if r.Kind == event.ModelResponded {
				if !strings.Contains(string(r.Data), msg) {
					t.Fatalf("the refusal changed: %s", r.Data)
				}
				return
			}
		}
	}
	t.Fatal("no model.responded")
}

// A vendor that echoes the credential it got, a key with no known prefix:
// in a refusal, in a reply's text, and in the request's own tool output that
// quoted it (kept as the call came in, before it went on: r2#1). The gateway
// saw it in the call's header, so no part of it reaches the record or the
// kept bodies. Each key is made up, one per case, so each case proves its
// own header.
func TestEchoedCredentialStoresNoKey(t *testing.T) {
	for _, c := range []struct {
		name, header, key string
		status            int
		reply             string
		sent              string // the header's value, @KEY@ for the key; "" is the key
	}{
		// r1#2: a key with no known prefix, quoted in a refusal.
		{"r1#2 X-Api-Key, refused", "X-Api-Key", "FAKEechoedA0123456789abcdef0123456789zz", 401, `{"type":"error","error":{"type":"authentication_error","message":"invalid x-api-key @KEY@"}}`, ""},
		{"Authorization, refused as text", "Authorization", "FAKEechoedB0123456789abcdef0123456789zz", 403, "forbidden for @KEY@", ""},
		// r1#1: quoted in the reply's text, and in the request's tool output.
		{"r1#1 Authorization, quoted in a reply", "Authorization", "FAKEechoedC0123456789abcdef0123456789zz", 200, `{"id":"msg_1","type":"message","role":"assistant","model":"m","content":[{"type":"text","text":"you sent @KEY@"}],"stop_reason":"end_turn","usage":{"input_tokens":3,"output_tokens":2}}`, ""},
		// r2#9: a credential header no format names, which the upstream takes.
		{"r2#9 Api-Key, quoted in a reply", "Api-Key", "FAKEechoedD0123456789abcdef0123456789zz", 200, `{"id":"msg_1","type":"message","role":"assistant","model":"m","content":[{"type":"text","text":"you sent @KEY@"}],"stop_reason":"end_turn","usage":{"input_tokens":3,"output_tokens":2}}`, ""},
		// r3#10: a quoted cookie value, and a header whose last word says key.
		{"r3#10 a quoted cookie", "Cookie", "FAKEechoedE0123456789abcdef0123456789zz", 401, `{"error":{"message":"rejected @KEY@"}}`, `session="@KEY@"`},
		{"r3#10 Ocp-Apim-Subscription-Key", "Ocp-Apim-Subscription-Key", "FAKEechoedF0123456789abcdef0123456789zz", 401, `{"error":{"message":"rejected @KEY@"}}`, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				io.ReadAll(r.Body)
				got := r.Header.Get(c.header)
				got = strings.TrimPrefix(got, "Bearer ")
				if c.sent != "" {
					got = c.key // the vendor read it out of the value sent
				}
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(c.status)
				io.WriteString(w, strings.ReplaceAll(c.reply, "@KEY@", got))
			}))
			defer upstream.Close()
			st, err := store.Open(filepath.Join(t.TempDir(), "events.db"))
			if err != nil {
				t.Fatal(err)
			}
			defer st.Close()
			u, _ := url.Parse(upstream.URL)
			g := New(u, anthropic.Adapter{}, st)
			g.KeepBodies(st)
			gw := httptest.NewServer(g)
			defer gw.Close()

			// The request's tool output quotes the key, as a CLI that printed
			// a refusal would send it back.
			key := c.key
			reqBody := `{"model":"m","messages":[{"role":"user","content":[{"type":"tool_result","tool_use_id":"t1","content":"printed ` + key + `"}]}]}`
			req, _ := http.NewRequest("POST", gw.URL+"/v1/messages", strings.NewReader(reqBody))
			req.Header.Set("Content-Type", "application/json")
			if c.sent != "" {
				req.Header.Set(c.header, strings.ReplaceAll(c.sent, "@KEY@", key))
			} else if c.header == "Authorization" {
				req.Header.Set("Authorization", "Bearer "+key)
			} else {
				req.Header.Set(c.header, key)
			}
			resp, err := rawClient().Do(req)
			if err != nil {
				t.Fatal(err)
			}
			io.ReadAll(resp.Body)
			resp.Body.Close()

			// The events, the kept request and, on a 200, the kept reply.
			var all strings.Builder
			kept := false
			for deadline := time.Now().Add(2 * time.Second); !kept && time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
				recs, err := st.After(0, store.Filter{}, 100)
				if err != nil {
					t.Fatal(err)
				}
				all.Reset()
				exchange, responded := "", false
				for _, r := range recs {
					all.Write(r.Data)
					all.WriteByte('\n')
					var e event.Event
					json.Unmarshal(r.Data, &e)
					exchange = e.Exchange
					responded = responded || e.Kind == event.ModelResponded
				}
				if !responded || exchange == "" {
					continue
				}
				cc, found, err := st.CallContext(exchange, true)
				if err != nil || !found {
					continue
				}
				b, _ := json.Marshal(cc)
				all.Write(b)
				if c.status == 200 {
					r, found, _ := st.Reply(exchange)
					if !found {
						continue
					}
					b, _ := json.Marshal(r)
					all.Write(b)
				}
				kept = true
			}
			if !kept {
				t.Fatalf("the call was not kept:\n%s", all.String())
			}
			// r2#1: the request's own piece too, kept as the call came in.
			if strings.Contains(all.String(), "FAKEechoed") || strings.Contains(all.String(), "6789zz") {
				t.Errorf("the record or a kept body holds the key:\n%s", all.String())
			}
			if !strings.Contains(all.String(), "[hidden]") {
				t.Errorf("no [hidden] in the record:\n%s", all.String())
			}
		})
	}
}

// refuseAll is a Rewriter that refuses every call, as own replay does when it
// cannot build a history: the agent's request is kept, and nothing goes on.
type refuseAll struct{}

func (refuseAll) Rewrite(string, string, []byte) Rewrite {
	return Rewrite{Refuse: &Refusal{Status: 409, ContentType: "application/json", Body: []byte(`{"error":"no"}`)}}
}

// r2#1: the credential a call carries is known before anything of the call
// is kept. A call the rewriter refuses never goes on to the vendor, so it is
// never forwarded: its kept request still holds no part of the key its tool
// output quotes. The key is made up.
func TestKeptBeforeForwardHoldsNoKey(t *testing.T) {
	const key = "FAKEneverForwarded0123456789abcdef"
	st, err := store.Open(filepath.Join(t.TempDir(), "events.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	g := New(&url.URL{Scheme: "http", Host: "127.0.0.1:9"}, anthropic.Adapter{}, st)
	kept := make(chan string, 1)
	g.KeepBodies(body.KeeperFunc(func(c body.Call) error {
		err := st.KeepCall(c)
		kept <- c.Exchange
		return err
	}))
	g.SetRewriter(refuseAll{})
	gw := httptest.NewServer(g)
	defer gw.Close()
	reqBody := `{"model":"m","messages":[{"role":"user","content":[{"type":"tool_result","tool_use_id":"t1","content":"printed ` + key + `"}]}]}`
	req, _ := http.NewRequest("POST", gw.URL+"/s/sess1/t/t_0123456789abcdef/v1/messages", strings.NewReader(reqBody))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Api-Key", key)
	resp, err := rawClient().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 409 {
		t.Fatalf("status %d, want the rewriter's refusal", resp.StatusCode)
	}
	var exchange string
	select {
	case exchange = <-kept:
	case <-time.After(2 * time.Second):
		t.Fatal("the request was not kept")
	}
	cc, found, err := st.CallContext(exchange, true)
	if err != nil || !found {
		t.Fatal(found, err)
	}
	if b, _ := json.Marshal(cc); strings.Contains(string(b), "FAKEneverForwarded") {
		t.Fatalf("the kept request holds the key:\n%s", b)
	}
}

// keptRefused sends one call the rewriter refuses, so it never goes on to a
// vendor, with headers h and body, through a gateway whose credential is cred
// (none when its Read is nil), and returns its kept request as JSON.
func keptRefused(t *testing.T, h http.Header, reqBody string, cred Credential) string {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "events.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	g := New(&url.URL{Scheme: "http", Host: "127.0.0.1:9"}, anthropic.Adapter{}, st)
	kept := make(chan string, 1)
	g.KeepBodies(body.KeeperFunc(func(c body.Call) error {
		err := st.KeepCall(c)
		kept <- c.Exchange
		return err
	}))
	g.SetRewriter(refuseAll{})
	if cred.Read != nil {
		g.SetCredential(cred)
	}
	gw := httptest.NewServer(g)
	defer gw.Close()
	req, _ := http.NewRequest("POST", gw.URL+"/s/sess1/t/t_0123456789abcdef/v1/messages", strings.NewReader(reqBody))
	req.Header = h.Clone()
	req.Header.Set("Content-Type", "application/json")
	resp, err := rawClient().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 409 {
		t.Fatalf("status %d, want the rewriter's refusal", resp.StatusCode)
	}
	var exchange string
	select {
	case exchange = <-kept:
	case <-time.After(2 * time.Second):
		t.Fatal("the request was not kept")
	}
	cc, found, err := st.CallContext(exchange, true)
	if err != nil || !found {
		t.Fatal(found, err)
	}
	b, _ := json.Marshal(cc)
	return string(b)
}

// r3#7: the credential control's Credential puts in the placeholder's place
// (a subscription, a key; after slice 4 the CLI's own login) is known as soon
// as it is read, before the call is kept: the agent's request quotes it, the
// call never goes on, and its kept request holds no part of it. Made up.
func TestInjectedCredentialKnownBeforeKept(t *testing.T) {
	const key = "FAKEinjected0123456789abcdef"
	cred := Credential{
		Turn: func(*http.Request, string, string) *Refusal { return nil },
		Read: func(*http.Request) (func(http.Header), Signin, *Refusal) {
			return func(h http.Header) { h.Set("X-Api-Key", key) }, Signin{}, nil
		},
	}
	h := http.Header{"X-Api-Key": {"standin-placeholder"}}
	got := keptRefused(t, h, `{"model":"m","messages":[{"role":"user","content":[{"type":"tool_result","tool_use_id":"t1","content":"printed `+key+`"}]}]}`, cred)
	if strings.Contains(got, "FAKEinjected") {
		t.Fatalf("the kept request holds the injected credential:\n%s", got)
	}
}

// r3#14: a header whose name holds a word like auth but does not end in one
// carries no credential: its value is not remembered, and the conversation
// that quotes it is kept as it was.
func TestOrdinaryHeaderValueNotRemembered(t *testing.T) {
	const link = "https://example.com/Report2026"
	h := http.Header{"X-Auth-Request-Redirect": {link}}
	got := keptRefused(t, h, `{"model":"m","messages":[{"role":"user","content":"read `+link+`"}]}`, Credential{})
	if !strings.Contains(got, link) {
		t.Fatalf("the kept request lost an ordinary link:\n%s", got)
	}
}
