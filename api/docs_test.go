package api

import (
	"bytes"
	"net/http"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/staysup/agentbus/brand"
	"github.com/staysup/agentbus/docs"
)

func getNoToken(t *testing.T, e *env, path, host string) (*http.Response, string) {
	t.Helper()
	r := e.req(t, "GET", path, nil)
	r.Header.Del("Authorization")
	if host != "" {
		r.Host = host
	}
	return do(t, r)
}

// The description, the viewer and the guide for agents
// are served without the token, from the binary, with no session data.
func TestDocsServedWithoutToken(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	emit(t, e.store, "turn.started", "secret-session")
	desc, _ := spec()
	viewer, _ := os.ReadFile("viewer/redoc.standalone.js")
	for _, tc := range []struct {
		path, ctype string
		want        []byte
	}{
		{"/api/v0/openapi.json", "application/json", desc},
		{"/docs", "text/html; charset=utf-8", nil},
		{"/docs/llms.txt", "text/markdown; charset=utf-8", guide()},
		{"/docs/redoc.standalone.js", "text/javascript; charset=utf-8", viewer},
	} {
		resp, body := getNoToken(t, e, tc.path, "")
		if resp.StatusCode != 200 {
			t.Errorf("%s: %d %s", tc.path, resp.StatusCode, body)
			continue
		}
		if got := resp.Header.Get("Content-Type"); got != tc.ctype {
			t.Errorf("%s: Content-Type %q, want %q", tc.path, got, tc.ctype)
		}
		if tc.want != nil && (len(tc.want) == 0 || !bytes.Equal([]byte(body), tc.want)) {
			t.Errorf("%s: not what the service built (%d bytes, want %d)", tc.path, len(body), len(tc.want))
		}
		if resp.Header.Get("X-Content-Type-Options") != "nosniff" {
			t.Errorf("%s: no nosniff", tc.path)
		}
		for _, secret := range []string{token, "secret-session", e.store.ID()} {
			if strings.Contains(body, secret) {
				t.Errorf("%s: carries %q", tc.path, secret)
			}
		}
	}
	if len(viewer) < 100000 || !bytes.Contains(viewer[:2000], []byte("exports.Redoc")) {
		t.Errorf("viewer/redoc.standalone.js is not the Redoc bundle (%d bytes)", len(viewer))
	}
}

// The page loads the bundled viewer from this service and names no other
// address, so it works offline, and its policy keeps the browser from
// fetching anything elsewhere.
func TestDocsPageIsLocal(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	resp, page := getNoToken(t, e, "/docs", "")
	if resp.StatusCode != 200 {
		t.Fatalf("/docs: %d", resp.StatusCode)
	}
	if regexp.MustCompile(`(?i)(https?:)?//[a-z0-9]`).MatchString(page) {
		t.Errorf("the page names an outside address:\n%s", page)
	}
	for _, want := range []string{`<script src="/docs/redoc.standalone.js"></script>`, `spec-url="/api/v0/openapi.json"`} {
		if !strings.Contains(page, want) {
			t.Errorf("the page lacks %s", want)
		}
	}
	// The menu shows the summaries the headings show, the method and path
	// sit under each heading, and search is off.
	for _, want := range []string{" hide-hostname", " path-in-middle-panel", ` side-nav-style="summary-only"`, " disable-search"} {
		if !strings.Contains(page, want) {
			t.Errorf("the page lacks %s", want)
		}
	}
	csp := resp.Header.Get("Content-Security-Policy")
	for _, want := range []string{"default-src 'none'", "script-src 'self'", "connect-src 'self'", "img-src 'self' data:", "frame-ancestors 'none'"} {
		if !strings.Contains(csp, want) {
			t.Errorf("Content-Security-Policy %q lacks %q", csp, want)
		}
	}
	if strings.Contains(csp, "worker-src") {
		t.Errorf("Content-Security-Policy allows a worker, which only Redoc's search used: %q", csp)
	}
	if strings.Contains(csp, "http") {
		t.Errorf("Content-Security-Policy allows an outside address: %q", csp)
	}
}

// The docs obey the Host check like the rest of the API.
func TestDocsRefusedForWrongHost(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	for _, p := range []string{"/docs", "/docs/llms.txt", "/docs/redoc.standalone.js", "/api/v0/openapi.json"} {
		resp, body := getNoToken(t, e, p, "evil.example:"+e.port)
		if resp.StatusCode != http.StatusForbidden {
			t.Errorf("%s with a wrong Host: %d %s, want 403", p, resp.StatusCode, body)
		}
		if strings.Contains(body, "ReDoc") || strings.Contains(body, "openapi") {
			t.Errorf("%s with a wrong Host leaked the content", p)
		}
	}
}

// Only GET and HEAD reach the docs; an unknown path under /docs is 404
// without a token, and the rest of the API still needs one.
func TestDocsMethodsAndUnknownPaths(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	for _, p := range []string{"/docs", "/docs/llms.txt", "/api/v0/openapi.json"} {
		r := e.req(t, "POST", p, strings.NewReader("{}"))
		r.Header.Del("Authorization")
		if resp, body := do(t, r); resp.StatusCode != http.StatusMethodNotAllowed || resp.Header.Get("Allow") != "GET, HEAD" {
			t.Errorf("POST %s: %d %q %s, want 405 with Allow GET, HEAD", p, resp.StatusCode, resp.Header.Get("Allow"), body)
		}
		r = e.req(t, "HEAD", p, nil)
		r.Header.Del("Authorization")
		if resp, _ := do(t, r); resp.StatusCode != 200 {
			t.Errorf("HEAD %s: %d", p, resp.StatusCode)
		}
	}
	if resp, _ := getNoToken(t, e, "/docs/nothing", ""); resp.StatusCode != http.StatusNotFound {
		t.Errorf("/docs/nothing: %d, want 404", resp.StatusCode)
	}
	if resp, _ := getNoToken(t, e, "/api/v0/sessions", ""); resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("/api/v0/sessions without a token: %d, want 401", resp.StatusCode)
	}
	if resp, _ := getNoToken(t, e, "/api/v0/openapi.jsonx", ""); resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("/api/v0/openapi.jsonx without a token: %d, want 401", resp.StatusCode)
	}
}

func TestReservedDocs(t *testing.T) {
	t.Parallel()
	for p, want := range map[string]bool{"/docs": true, "/docs/": true, "/docs/llms.txt": true,
		"/docsx": false, "/s/abc/docs": false, "/v1/docs": false} {
		r, _ := http.NewRequest("GET", "http://127.0.0.1"+p, nil)
		if got := Reserved(r); got != want {
			t.Errorf("Reserved(%s) = %v, want %v", p, got, want)
		}
	}
}

// The served guide lists exactly the client API's routes: a new route without
// its line fails here, and a line for a removed route does too. Every route
// the page names anywhere, in its hand-written opening too, is one this
// service serves (#177: the guide named POST /api/v0/turns/{id}/review after
// the route was removed). A placeholder segment (T, S, W or {name}) matches
// any id; a query is ignored.
func TestServedGuideListsExactlyTheRoutes(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	resp, body := getNoToken(t, e, "/docs/llms.txt", "")
	if resp.StatusCode != 200 {
		t.Fatalf("/docs/llms.txt: %d", resp.StatusCode)
	}
	want := map[string]bool{}
	for _, rt := range routes {
		if !rt.self && !removedRoute(rt) {
			want[rt.method+" "+rt.path] = true
		}
	}
	listed := map[string]bool{}
	for _, m := range regexp.MustCompile("(?m)^\\| `([A-Z]+ /[^`]*)` \\|").FindAllStringSubmatch(body, -1) {
		if listed[m[1]] {
			t.Errorf("the table lists %s twice", m[1])
		}
		listed[m[1]] = true
	}
	for r := range want {
		if !listed[r] {
			t.Errorf("the served guide has no line for %s", r)
		}
	}
	for r := range listed {
		if !want[r] {
			t.Errorf("the served guide lists %s, which the service does not serve", r)
		}
	}
	// A row carries what a call needs, from the route's own fields: the
	// body, the query and the answer; a person-only route sits apart.
	for _, frag := range []string{
		"| `POST /api/v0/turns` | Start a turn. `{session?,agent?,prompt",
		"`?session",
		"| `POST /api/v0/workspaces/{id}/apply` |",
		" → 202 `{",
	} {
		if !strings.Contains(body, frag) {
			t.Errorf("the served guide lacks %q", frag)
		}
	}
	person := body[strings.Index(body, permissionsHeading):]
	if !strings.Contains(person, "`PUT /api/v0/settings/permissions`") || strings.Contains(body[:len(body)-len(person)], "`PUT /api/v0/settings/permissions`") {
		t.Error("an admin route is not listed under the permissions level, or is listed above it")
	}
	// The policy decides those routes: a Direct turn's by its key, and a Copy
	// or Sandbox turn's mode takes them away (TestAModesTurnMakesNoKey).
	if strings.Contains(body, "Direct turns only") || strings.Contains(body, "acts as its owner and may call them") {
		t.Error("the served guide says a Direct turn may call the permissions routes as its owner")
	}
	for _, frag := range []string{"A key's policy decides them", "when the key it acts with allows it"} {
		if !strings.Contains(person, frag) {
			t.Errorf("the guide's permissions routes lack %q", frag)
		}
	}
	if strings.Contains(body, "/api/v0/commands") {
		t.Error("a removed route is in the guide")
	}
	if !strings.HasPrefix(body, string(docs.LLMsIntro)) {
		t.Error("the served guide does not open with the hand-written intro")
	}
	served := map[string]bool{}
	for _, rt := range routes {
		served[rt.method+" "+routeShape(rt.path)] = true
	}
	named := regexp.MustCompile(`\b(GET|POST|PUT|PATCH|DELETE) "?(/api/v0/[^\s`+"`"+`|"?]*)`).FindAllStringSubmatch(body, -1)
	if len(named) < 20 {
		t.Fatalf("the guide names %d routes; the pattern no longer reads it", len(named))
	}
	for _, m := range named {
		if !served[m[1]+" "+routeShape(strings.TrimRight(m[2], ",.;:)"))] {
			t.Errorf("the guide names %s %s, which the service does not serve", m[1], m[2])
		}
	}
}

// routeShape is path with each id segment as {}: a {name} of the routes, or
// the guide's one-letter T, S, W or E.
func routeShape(path string) string {
	segs := strings.Split(strings.TrimRight(path, "/"), "/")
	for i, s := range segs {
		if (strings.HasPrefix(s, "{") && strings.HasSuffix(s, "}")) || (len(s) == 1 && s[0] >= 'A' && s[0] <= 'Z') {
			segs[i] = "{}"
		}
	}
	return strings.Join(segs, "/")
}

// The guide tells an agent that a turn's processes end with the turn (#767).
// The Long commands part is where the guide talks about work inside a turn.
func TestGuideSaysATurnsProcessesEndWithTheTurn(t *testing.T) {
	t.Parallel()
	intro := string(docs.LLMsIntro)
	i := strings.Index(intro, "## Long commands")
	j := strings.Index(intro, "## Integrations")
	if i < 0 || j < 0 || j <= i {
		t.Fatal("the guide has no Long commands part before Integrations")
	}
	part := intro[i:j]
	for _, want := range []string{
		"A turn's processes end when the turn ends",
		"Do not start a process in a turn for use after it",
		"do not restart it each turn",
		"one `run_command`",
		"meant to run until it is stopped",
		"one visible command",
	} {
		if !strings.Contains(part, want) {
			t.Errorf("the Long commands part of the guide lacks %q", want)
		}
	}
}

// Both docs pages link the brand's icons in their head (package brand,
// served by the router).
func TestDocsPagesLinkIcons(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	for _, path := range []string{"/docs", "/docs/runner"} {
		resp, body := getNoToken(t, e, path, "")
		if resp.StatusCode != 200 {
			t.Fatalf("%s: %d %s", path, resp.StatusCode, body)
		}
		head, _, ok := strings.Cut(body, "</head>")
		if !ok || !strings.Contains(head, brand.Head("")) {
			t.Errorf("%s: the head does not link the icons: %s", path, head)
		}
	}
}
