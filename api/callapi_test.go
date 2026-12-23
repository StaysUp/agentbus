package api

import (
	"encoding/json"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/staysup/agentbus/docs"
	"github.com/staysup/agentbus/gateway"
)

// callAPI sends one call_api tools/call with tok and returns the JSON-RPC
// answer.
func callAPI(t *testing.T, e *env, tok, method, path, body string) map[string]any {
	t.Helper()
	args := map[string]any{"method": method, "path": path}
	if body != "" {
		var b any
		if err := json.Unmarshal([]byte(body), &b); err != nil {
			t.Fatal(err)
		}
		args["body"] = b
	}
	a, _ := json.Marshal(args)
	_, v := rpc(t, e, tok, `{"jsonrpc":"2.0","id":21,"method":"tools/call","params":{"name":"call_api","arguments":`+string(a)+`}}`)
	return v
}

// direct sends the same call over HTTP with tok, as a turn's shell could
// before 0.6.12, and returns its status.
func direct(t *testing.T, e *env, tok, method, path, body string) int {
	t.Helper()
	var r *http.Request
	if body != "" {
		r, _ = http.NewRequest(method, e.srv.URL+path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
	} else {
		r, _ = http.NewRequest(method, e.srv.URL+path, nil)
	}
	r.Header.Set("Authorization", "Bearer "+tok)
	resp, _ := do(t, r)
	return resp.StatusCode
}

// callStatus is the HTTP status a call_api result carries: 200 for a result
// that is not an error, else the status its text starts with.
func callStatus(t *testing.T, v map[string]any) int {
	t.Helper()
	text := resultText(v)
	if dig(v, "result", "isError") != true {
		return http.StatusOK
	}
	f := strings.Fields(strings.TrimPrefix(text, "HTTP ") + " x")
	n, err := strconv.Atoi(f[0])
	if err != nil {
		t.Fatalf("an error result with no status: %q", text)
	}
	return n
}

// call_api does exactly what the turn's token could do over HTTP, no more: a
// route the token may not call stays refused with the same status, one it may
// call answers as it would, and an unknown path or method answers as the
// router does. A read runs at once; the default rules (tool:* allowed) let a
// write through to its route.
func TestCallAPIIsTheTurnTokensRights(t *testing.T) {
	t.Parallel()
	e := toolGateEnv(t, 50*time.Millisecond, 0, nil)
	for _, c := range []struct{ method, path, body string }{
		{"GET", "/api/v0/turns", ""},                       // its own session's turns
		{"GET", "/api/v0/agents", ""},                      // the saved agents
		{"GET", "/api/v0/sessions/s1", ""},                 // its own session
		{"GET", "/api/v0/tools", ""},                       // control's own: refused
		{"POST", "/api/v0/agents", `{"name":"x"}`},         // never changes the saved agents
		{"GET", "/api/v0/settings/permissions", ""},        // never reads its brakes' file
		{"PUT", "/api/v0/settings/instructions", `{}`},     // never changes its brakes
		{"GET", "/api/v0/approvals", ""},                   // never answers an approval
		{"GET", "/api/v0/sessions/other", ""},              // out of its tree
		{"POST", "/api/v0/turns/t_none/stop", ""},          // no such turn
		{"GET", "/api/v0/nothing", ""},                     // no such path
		{"DELETE", "/api/v0/turns", ""},                    // no such method
		{"GET", "/api/v0/version", ""},                     // public
		{"GET", "/api/v0/turns?limit=1", ""},               // a query
		{"GET", "/api/v0/sessions/s1/search?q=needle", ""}, // a search
	} {
		want := direct(t, e, mcpWriteTok, c.method, c.path, c.body)
		v := callAPI(t, e, mcpWriteTok, c.method, c.path, c.body)
		if got := callStatus(t, v); got != want {
			t.Errorf("%s %s: call_api %d (%q), over HTTP %d", c.method, c.path, got, resultText(v), want)
		}
		if strings.Contains(resultText(v), "no one answered") {
			t.Errorf("%s %s was held", c.method, c.path)
		}
	}
	// The guide for agents, the one path outside /api/v0/.
	if v := callAPI(t, e, mcpWriteTok, "GET", "/docs/llms.txt", ""); dig(v, "result", "isError") == true || !strings.Contains(resultText(v), "call_api") {
		t.Errorf("the guide: %v", v)
	}
	// The owner's token is not held to the rules, and gets the route's answer.
	if v := callAPI(t, e, token, "GET", "/api/v0/tools", ""); callStatus(t, v) != http.StatusOK {
		t.Errorf("the owner's call: %v", v)
	}
}

// A call names a path of this service and nothing else: no host, no . or ..
// part, no encoded one, not the tool server itself, not a stream, and a GET
// carries no body. Each is refused before it is sent, in fixed words.
func TestCallAPIRefusesABadCall(t *testing.T) {
	t.Parallel()
	e := toolGateEnv(t, 50*time.Millisecond, 0, nil)
	for _, c := range []struct{ method, path, body, why string }{
		{"GET", "http://evil.example/api/v0/turns", "", "must start /api/v0/"},
		{"GET", "//evil.example/api/v0/turns", "", "must start /api/v0/"},
		{"GET", "/api/v0/../v0/tools", "", "clean path"},
		{"GET", "/api/v0/%2e%2e/v0/tools", "", "clean path"},
		{"GET", "/api/v0//turns", "", "clean path"},
		{"POST", "/api/v0/mcp", `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`, "tool server itself"},
		{"GET", "/api/v0/events", "", "stream"},
		{"GET", "/api/v0/turns", `{"a":1}`, "takes no body"},
		{"HEAD", "/api/v0/turns", "", "method must be"},
		{"GET", "/docs/other", "", "must start /api/v0/"},
	} {
		v := callAPI(t, e, mcpWriteTok, c.method, c.path, c.body)
		if dig(v, "result", "isError") != true || !strings.Contains(resultText(v), c.why) {
			t.Errorf("%s %s: %q, want refused: %s", c.method, c.path, resultText(v), c.why)
		}
	}
	_, v := rpc(t, e, mcpWriteTok, `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"call_api","arguments":{"method":"GET","path":"/api/v0/turns","host":"x"}}}`)
	if dig(v, "result", "isError") != true {
		t.Errorf("an input it does not take: %v", v)
	}
	// from on a write is refused before it is sent: called again, it
	// would act again.
	_, v = rpc(t, e, mcpWriteTok, `{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"call_api","arguments":{"method":"POST","path":"/api/v0/sessions","body":{},"from":5}}}`)
	if dig(v, "result", "isError") != true || !strings.Contains(resultText(v), "GET only") {
		t.Errorf("from on a POST: %q, want refused", resultText(v))
	}
	for _, from := range []string{`-1`, `1.5`, `"9"`} {
		_, v := rpc(t, e, mcpWriteTok, `{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"call_api","arguments":{"method":"GET","path":"/api/v0/turns","from":`+from+`}}}`)
		if dig(v, "result", "isError") != true || !strings.Contains(resultText(v), "from must be") {
			t.Errorf("from %s: %q, want refused", from, resultText(v))
		}
	}
	// A from in range reads a call that runs from that byte of its reply
	// (the guide, which no call changes, unlike a list's seq).
	first := callAPI(t, e, mcpWriteTok, "GET", "/docs/llms.txt", "")
	whole := resultText(first)
	if callStatus(t, first) != http.StatusOK || len(whole) < 10 {
		t.Fatalf("GET /docs/llms.txt: %q", whole)
	}
	_, v = rpc(t, e, mcpWriteTok, `{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"call_api","arguments":{"method":"GET","path":"/docs/llms.txt","from":3}}}`)
	if got := resultText(v); callStatus(t, v) != http.StatusOK || !strings.HasPrefix(got, whole[3:]) || !strings.Contains(got, "[part: ") {
		t.Errorf("from 3: %q, want the reply from its byte 3 and a part note", got[:min(len(got), 80)])
	}
}

// decideCall's order, by the rules alone.
func TestDecideCall(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name   string
		rules  gateway.Rules
		method string
		want   gateway.Decision
	}{
		{"read, no rule", gateway.Rules{}, "GET", gateway.Allow},
		{"write, no rule", gateway.Rules{}, "POST", gateway.Ask},
		{"write, catch-all allow", gateway.Rules{Allow: []string{"tool:*"}}, "POST", gateway.Allow},
		{"read, catch-all forbid", gateway.Rules{Forbid: []string{"tool:*"}}, "GET", gateway.Allow},
		{"write, catch-all forbid", gateway.Rules{Forbid: []string{"tool:*"}}, "PUT", gateway.Refuse},
		{"write, method allowed over catch-all ask", gateway.Rules{Ask: []string{"tool:*"}, Allow: []string{"call_api:PATCH"}}, "PATCH", gateway.Allow},
		{"read, tool asked", gateway.Rules{Ask: []string{"tool:call_api"}}, "GET", gateway.Ask},
		{"read, tool asked, read allowed", gateway.Rules{Ask: []string{"call_api"}, Allow: []string{"tool:call_api:GET"}}, "GET", gateway.Allow},
		{"write, another method forbidden", gateway.Rules{Forbid: []string{"call_api:DELETE"}, Allow: []string{"tool:*"}}, "POST", gateway.Allow},
	} {
		if got, _, name := decideCall(c.rules, CallAPITool, c.method); got != c.want || name != "call_api:"+c.method {
			t.Errorf("%s: %v %s, want %v", c.name, got, name, c.want)
		}
	}
}

// The route a call names is the route the router picks, for every route of
// the table a token may call.
func TestCallRouteIsTheRoutersRoute(t *testing.T) {
	t.Parallel()
	e := toolGateEnv(t, 50*time.Millisecond, 0, nil)
	for i := range routes {
		rt := &routes[i]
		if rt.public || rt.self {
			continue
		}
		p := strings.NewReplacer("{id}", "x_1", "{call}", "c_1", "{n}", "1").Replace(rt.path)
		var first *route
		for j := range routes {
			r := &routes[j]
			if r.public || r.self || r.method != rt.method {
				continue
			}
			if _, _, ok := r.match(p); ok {
				first = r
				break
			}
		}
		if got := e.api.callRoute(rt.method, p); got != first {
			t.Errorf("%s %s: callRoute picks another route than the router", rt.method, rt.path)
		}
	}
}

// A reply over the cap is cut on a rune boundary, with a note that gives its
// whole size and the from of the next part; reading on from there joins up
// to the whole reply. One within the cap is as it was.
func TestCallReplyCut(t *testing.T) {
	t.Parallel()
	small := strings.Repeat("a", maxCallReply)
	if callReplyCut(small, 0, true, "") != small {
		t.Error("a reply within the cap was cut")
	}
	big := strings.Repeat("é", maxCallReply+5) // two bytes each
	var whole strings.Builder
	from, parts := 0, 0
	for ; parts < 10; parts++ {
		got := callReplyCut(big, from, true, "Page this route with ?limit=... and the previous page's next_before as ?before=....")
		head, note, ok := strings.Cut(got, "\n[part: ")
		if !ok || len(head) > maxCallReply || !strings.Contains(note, strconv.Itoa(len(big))+" bytes") {
			t.Fatalf("part %d: %d bytes, note %q", parts, len(head), note)
		}
		whole.WriteString(head)
		next := from + len(head)
		if next == len(big) {
			if strings.Contains(note, "Call again") {
				t.Errorf("the last part names a next part: %q", note)
			}
			break
		}
		if !strings.Contains(note, "from "+strconv.Itoa(next)+" for the next part") {
			t.Fatalf("part %d: note %q does not name from %d", parts, note, next)
		}
		if !strings.Contains(note, "next_before as ?before=") {
			t.Fatalf("part %d: note lacks route paging hint: %q", parts, note)
		}
		from = next
	}
	if whole.String() != big {
		t.Errorf("the parts join to %d bytes, want the reply's %d", whole.Len(), len(big))
	}
	// A from inside a rune starts at that rune; one past the end says so.
	if got := callReplyCut(big, 1, true, ""); !strings.HasPrefix(got, "é") {
		t.Errorf("from inside a rune: %q", got[:4])
	}
	if got := callReplyCut("abc", 9, true, ""); !strings.Contains(got, "past its end") {
		t.Errorf("from past the end: %q", got)
	}
	// A write's cut reply never says to call it again.
	if got := callReplyCut(big, 0, false, "Page this route with ?limit=... and the previous page's next_before as ?before=...."); strings.Contains(got, "Call again") || !strings.Contains(got, "not called again") {
		t.Errorf("a write's note: %q", got[len(got)-200:])
	}

	if got := callReplyCut(big, 0, true, ""); strings.Contains(got, "?limit=") {
		t.Errorf("unpaged route got pagination advice: %q", got[len(got)-200:])
	}
}

func TestPagingHintFollowsRouteCursor(t *testing.T) {
	t.Parallel()
	find := func(path string) *route {
		for i := range routes {
			if routes[i].method == "GET" && routes[i].path == path {
				return &routes[i]
			}
		}
		t.Fatalf("missing route %s", path)
		return nil
	}
	if got := pagingHint(find("/api/v0/turns")); got != "Page this route with ?limit=... and the previous page's next_before as ?before=...." {
		t.Fatalf("turns hint: %q", got)
	}
	if got := pagingHint(find("/api/v0/sessions")); got != "Page the first response with ?limit=...; on later pages, send its store and seq and the previous page's next_before as ?store=...&after=...&before=...&limit=...." {
		t.Fatalf("sessions hint: %q", got)
	}
	if got := pagingHint(find("/api/v0/workspaces/{id}/changes")); got != "Page the first response with ?limit=...; on later pages, send its event and next_before as ?event=...&before=...&limit=...." {
		t.Fatalf("workspace preview hint: %q", got)
	}
	if got := pagingHint(find("/api/v0/sessions/{id}/events")); got != "Page the first response with ?limit=...; on later pages, send its store and next_after as ?store=...&after=...&limit=...." {
		t.Fatalf("events hint: %q", got)
	}
	if got := pagingHint(find("/api/v0/agents")); got != "" {
		t.Fatalf("unpaged hint: %q", got)
	}
	if got := pagingHint(nil); got != "" {
		t.Fatalf("unknown route hint: %q", got)
	}
}

// call_api is listed to a turn whose rules let it use the tool server, with
// the apps, and to no token that is not a turn's.
func TestCallAPIListed(t *testing.T) {
	t.Parallel()
	e := mcpEnv(t)
	if !slices.Contains(toolNames(t, e, mcpWriteTok), CallAPITool) {
		t.Errorf("call_api is not listed: %v", toolNames(t, e, mcpWriteTok))
	}
	e = mcpEnvTools(t, false)
	if code, _ := rpc(t, e, mcpWriteTok, `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`); code != 403 {
		t.Errorf("tools off: tools/list answered %d", code)
	}
}

// Forbid wins over every allow at every level (review P2, 2026-12-06): a
// forbid on the whole tool refuses a method its own allow names, and a forbid
// on one method refuses that method under an allow on the whole tool, while
// another method still runs.
func TestCallAPIForbidWinsAtEveryLevel(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		rules  gateway.Rules
		method string
		want   gateway.Decision
	}{
		{gateway.Rules{Allow: []string{"tool:call_api:POST"}, Forbid: []string{"tool:call_api"}}, "POST", gateway.Refuse},
		{gateway.Rules{Allow: []string{"tool:call_api"}, Forbid: []string{"tool:call_api:POST"}}, "POST", gateway.Refuse},
		{gateway.Rules{Allow: []string{"tool:call_api"}, Forbid: []string{"tool:call_api:POST"}}, "GET", gateway.Allow},
	} {
		if got, _, _ := decideCall(c.rules, CallAPITool, c.method); got != c.want {
			t.Errorf("%+v %s: %v, want %v", c.rules, c.method, got, c.want)
		}
	}
}

// A call the route refuses reads as call_api's description and the guide say
// (CodeRabbit, 12-07): a tool error that starts with the status, HTTP 403
// Forbidden, then the route's JSON error.
func TestCallAPIRefusalIsAsDocumented(t *testing.T) {
	t.Parallel()
	e := toolGateEnv(t, 50*time.Millisecond, 0, nil)
	v := callAPI(t, e, mcpWriteTok, "GET", "/api/v0/sessions/other", "") // out of its tree
	want := toolStatus(http.StatusForbidden) + `: {"error":`
	if dig(v, "result", "isError") != true || !strings.HasPrefix(resultText(v), want) {
		t.Errorf("refused call: %q, want an error starting %q", resultText(v), want)
	}
	if d := callAPITool().Description; !strings.Contains(d, toolStatus(http.StatusForbidden)) {
		t.Errorf("call_api's description does not name %q: %s", toolStatus(http.StatusForbidden), d)
	}
	if !strings.Contains(string(docs.LLMsIntro), "`"+toolStatus(http.StatusForbidden)+"`") {
		t.Errorf("the guide does not name %q", toolStatus(http.StatusForbidden))
	}
	path, _ := callAPITool().Inputs["properties"].(map[string]any)["path"].(map[string]any)["description"].(string)
	if !strings.Contains(path, callGuide) || !strings.Contains(string(docs.LLMsIntro), "GET "+callGuide) {
		t.Errorf("the path's description or the guide does not name the one path outside /api/v0/: %q", path)
	}
}
