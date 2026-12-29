package main

import (
	"bytes"
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
)

func TestNotPackedLine(t *testing.T) {
	t.Parallel()
	got := notPackedLine("127.0.0.1:8787")
	for _, want := range []string{
		"The cockpit is not packed in this build",
		"serve the API only",
		"http://127.0.0.1:8787/docs",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in %q", want, got)
		}
	}
	// It ends with the one command that adds the cockpit (#147), the same
	// line the README gives for the install script.
	if !strings.HasSuffix(got, ": "+installCommand) {
		t.Errorf("want it to end with the install command, got %q", got)
	}
	readme, err := os.ReadFile(filepath.Join(root(t), "README.md"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(readme), "\n"+installCommand+"\n") {
		t.Errorf("the README does not give the install command %q", installCommand)
	}
	if strings.Contains(got, "\n") {
		t.Errorf("want one line, got %q", got)
	}
}

func TestListenErrorInUse(t *testing.T) {
	t.Parallel()
	got := listenError("127.0.0.1:8787", syscall.EADDRINUSE).Error()
	for _, want := range []string{"-listen 127.0.0.1:8787", "is in use", "pick another port"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in %q", want, got)
		}
	}
	if strings.Contains(got, "bind:") || strings.Contains(got, "address already") {
		t.Errorf("leaked Go's message: %q", got)
	}
}

func TestListenErrorOther(t *testing.T) {
	t.Parallel()
	got := listenError("127.0.0.1:8787", errors.New("permission denied")).Error()
	if !strings.Contains(got, "could not be bound") {
		t.Errorf("got %q", got)
	}
	if strings.Contains(got, "permission denied") {
		t.Errorf("leaked Go's message: %q", got)
	}
}

func TestStartRefusesAPortInUse(t *testing.T) {
	t.Parallel()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	home := t.TempDir()
	up, _ := url.Parse("http://127.0.0.1:1")
	_, err = startT(t, config{listen: ln.Addr().String(), home: home, upstream: up, chatgpt: mustURL("http://127.0.0.1:1"), logf: t.Logf})
	if err == nil {
		t.Fatal("started on a port already in use")
	}
	got := err.Error()
	if !strings.Contains(got, "is in use") {
		t.Fatalf("%q", got)
	}
	if strings.Contains(got, "bind:") || strings.Contains(got, "address already") {
		t.Fatalf("leaked Go's message: %q", got)
	}
}

func TestCheckListen(t *testing.T) {
	t.Parallel()
	type want struct{ ok, loopback bool }
	for addr, w := range map[string]want{
		"127.0.0.1:8787": {true, true}, "[::1]:8787": {true, true},
		"0.0.0.0:8787": {true, false}, ":8787": {true, false}, "[::]:8787": {true, false},
		"192.168.1.2:8787": {true, false}, "[fd00::1]:8787": {true, false},
		// A name resolves through the hosts file, which can map it anywhere.
		"localhost:8787": {false, false}, "myhost:8787": {false, false},
		// Loopback, but the Host check names only 127.0.0.1, localhost and [::1].
		"127.0.0.2:8787": {false, false}, "127.1.2.3:8787": {false, false}, "[::ffff:127.0.0.2]:8787": {false, false},
		"[fe80::1%en0]:8787": {false, false}, "8787": {false, false}, "": {false, false},
	} {
		loopback, err := checkListen(addr)
		if (err == nil) != w.ok || loopback != w.loopback {
			t.Errorf("%q: loopback %v, err %v; want ok %v loopback %v", addr, loopback, err, w.ok, w.loopback)
		}
	}
}

// -listen may name an IP alone; it then gets port 8787. A name gets no port,
// so checkListen still refuses it.
func TestListenWithoutPort(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{
		"0.0.0.0": "0.0.0.0:8787", "127.0.0.1": "127.0.0.1:8787", "[::1]": "[::1]:8787", "::1": "[::1]:8787",
		"[::]": "[::]:8787",
		// Already a full form, or not an IP: unchanged.
		"0.0.0.0:9000": "0.0.0.0:9000", ":9000": ":9000", "[::1]:9000": "[::1]:9000",
		"localhost": "localhost", "myhost": "myhost", "8787": "8787", "": "",
	} {
		if got := withPort(in); got != want {
			t.Errorf("withPort(%q) = %q, want %q", in, got, want)
		}
	}
	type want struct{ ok, loopback bool }
	for in, w := range map[string]want{
		"0.0.0.0": {true, false}, "127.0.0.1": {true, true}, "[::1]": {true, true},
		"localhost": {false, false}, "myhost": {false, false}, "127.0.0.2": {false, false},
	} {
		loopback, err := checkListen(withPort(in))
		if (err == nil) != w.ok || loopback != w.loopback {
			t.Errorf("%q: loopback %v, err %v; want ok %v loopback %v", in, loopback, err, w.ok, w.loopback)
		}
	}
}

func TestAgentAddrStaysOnThisMachine(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{
		"0.0.0.0:8787": "127.0.0.1:8787", "[::]:8787": "127.0.0.1:8787",
		"127.0.0.1:8787": "127.0.0.1:8787", "[::1]:8787": "[::1]:8787",
		"192.168.1.2:8787": "192.168.1.2:8787",
	} {
		a, _ := net.ResolveTCPAddr("tcp", in)
		if got := agentAddr(a); got != want {
			t.Errorf("%s: %s, want %s", in, got, want)
		}
	}
}

// Each vendor path reaches its own gateway: an OpenRouter agent's calls go
// under /openrouter, by API format.
func TestRouteOpenRouter(t *testing.T) {
	t.Parallel()
	var hit string
	gw := func(name string) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hit = name })
	}
	keyed := map[string]http.Handler{apiKeyPrefix("claude"): gw("key-claude"), apiKeyPrefix("codex"): gw("key-codex"), apiKeyPrefix("agy"): gw("key-agy")}
	h := route(nil, vendors{anthropic: gw("anthropic"), openai: gw("openai"), openrouterAnth: gw("or-anthropic"), openrouterResps: gw("or-responses"),
		openrouterChat: gw("or-chat"), gemini: gw("gemini"), keyed: keyed}, false)
	for path, want := range map[string]string{
		"/s/abc/t/t_1/v1/messages":                         "anthropic",
		"/s/abc/t/t_1/backend-api/codex/responses":         "openai",
		"/s/abc/t/t_1/openrouter/v1/messages":              "or-anthropic",
		"/s/abc/t/t_1/openrouter/v1/messages/count_tokens": "or-anthropic",
		"/s/abc/t/t_1/openrouter/v1/responses":             "or-responses",
		"/s/abc/t/t_1/openrouter/v1/chat/completions":      "or-chat",
		"/s/abc/t/t_1/openrouter/v1/chat/completionsx":     "or-anthropic",
		"/s/abc/t/t_1/openrouter/v1/models":                "or-anthropic",
		"/s/abc/t/t_1/v1internal:streamGenerateContent":    "gemini",
		"/v1internal:loadCodeAssist":                       "gemini",
		"/s/abc/t/t_1/v1internalx:streamGenerateContent":   "",
		// An agent on its vendor's API key, under /key/<harness>.
		"/s/abc/t/t_1/key/claude/v1/messages":                                             "key-claude",
		"/s/abc/t/t_1/key/codex/v1/responses":                                             "key-codex",
		"/s/abc/t/t_1/key/agy/v1beta/models/gemini-3.1-pro-preview:streamGenerateContent": "key-agy",
		"/s/abc/t/t_1/key/claudex/v1/messages":                                            "",
		"/s/abc/t/t_1/key/opencode/v1/messages":                                           "",
	} {
		hit = ""
		r := httptest.NewRequest("POST", path, nil)
		r.RemoteAddr = "127.0.0.1:5000"
		h.ServeHTTP(httptest.NewRecorder(), r)
		if hit != want {
			t.Errorf("%s reached %q, want %q", path, hit, want)
		}
	}
}

// With no agy gateway, the Code Assist path is answered 404 and sent
// nowhere.
func TestRouteNoGemini(t *testing.T) {
	t.Parallel()
	hit := false
	gw := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hit = true })
	h := route(nil, vendors{anthropic: gw, openai: gw, openrouterAnth: gw, openrouterResps: gw}, false)
	r := httptest.NewRequest("POST", "/s/abc/t/t_1/v1internal:streamGenerateContent", nil)
	r.RemoteAddr = "127.0.0.1:5000"
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, r)
	if hit || rec.Code != http.StatusNotFound {
		t.Fatalf("reached %v, status %d", hit, rec.Code)
	}
}

// With the service beyond loopback, the vendor paths answer only callers on
// this machine; the API answers anyone with the token.
func TestGatewayThisMachineOnly(t *testing.T) {
	t.Parallel()
	reached := func(name string, hit *bool) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { *hit = true })
	}
	var anth, oai bool
	local := &net.TCPAddr{IP: net.ParseIP("172.17.0.2"), Port: 8787}
	for _, tc := range []struct {
		open   bool
		remote string
		path   string
		want   bool
	}{
		{false, "192.0.2.9:5000", "/v1/messages", true}, // loopback listen: only this machine connects
		{true, "127.0.0.1:5000", "/v1/messages", true},
		{true, "[::1]:5000", "/s/abc/t/t_1/v1/messages", true},
		{true, "172.17.0.2:5000", "/backend-api/codex/responses", true}, // its own address
		{true, "172.17.0.1:5000", "/v1/messages", false},                // the Docker host
		{true, "192.0.2.9:5000", "/s/abc/t/t_1/backend-api/codex/responses", false},
		{true, "192.0.2.9:5000", "/s/abc/v1/messages", false},
		{true, "192.0.2.9:5000", "/backend-api/codex", false},
		{true, "192.0.2.9:5000", "/s/abc/t/t_1/openrouter/v1/messages", false},
		{true, "[::1]:5000", "/s/abc/t/t_1/openrouter/v1/messages", true},
	} {
		anth, oai = false, false
		h := route(nil, vendors{anthropic: reached("anthropic", &anth), openai: reached("openai", &oai), openrouterAnth: reached("openrouter", &anth), openrouterResps: reached("openrouter", &oai)}, tc.open)
		r := httptest.NewRequest("POST", tc.path, nil)
		r.RemoteAddr = tc.remote
		r = r.WithContext(context.WithValue(r.Context(), http.LocalAddrContextKey, net.Addr(local)))
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if got := anth || oai; got != tc.want {
			t.Errorf("open %v from %s to %s: reached %v (status %d), want %v", tc.open, tc.remote, tc.path, got, w.Code, tc.want)
		}
		if !tc.want && (w.Code != http.StatusForbidden || w.Header().Get("Connection") != "close") {
			t.Errorf("open %v from %s to %s: status %d, Connection %q; want 403 and close", tc.open, tc.remote, tc.path, w.Code, w.Header().Get("Connection"))
		}
	}
}

// Only the vendor paths are this machine's alone. In a runner, which serves
// no cockpit, the root sends anyone to the docs, the brand's icons, which the
// docs link, go to anyone, and a path no vendor claims gets 404 from every
// caller, as on loopback: a browser asking for /robots.txt is told there is
// none, not that it is on the wrong machine.
func TestRootAndUnroutedPaths(t *testing.T) {
	t.Parallel()
	reached := false
	gw := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { reached = true })
	local := &net.TCPAddr{IP: net.ParseIP("172.17.0.2"), Port: 8787}
	for _, open := range []bool{false, true} {
		for _, remote := range []string{"127.0.0.1:5000", "172.17.0.1:5000"} {
			for _, tc := range []struct {
				method, path string
				code         int
				location     string
			}{
				{"GET", "/", http.StatusFound, "/docs"},
				{"HEAD", "/", http.StatusFound, "/docs"},
				{"GET", "/?x=1", http.StatusFound, "/docs"},
				{"POST", "/", http.StatusNotFound, ""},
				{"GET", "/favicon.ico", http.StatusOK, ""},
				{"GET", "/robots.txt", http.StatusNotFound, ""},
				{"GET", "/index.html", http.StatusNotFound, ""},
				{"GET", "/s/abc", http.StatusNotFound, ""},
				{"GET", "/s/abc/favicon.ico", http.StatusNotFound, ""},
				{"GET", "/s/abc/t/t_1/", http.StatusNotFound, ""},
				{"GET", "/v1x", http.StatusNotFound, ""},
				{"GET", "/backend-api", http.StatusNotFound, ""},
				{"GET", "/s/abc/t/t_1/openrouter", http.StatusNotFound, ""},
				{"POST", "/s/abc/t/t_1/openrouter/v2/x", http.StatusNotFound, ""},
			} {
				reached = false
				h := route(nil, vendors{anthropic: gw, openai: gw, openrouterAnth: gw, openrouterResps: gw, gemini: gw}, open)
				r := httptest.NewRequest(tc.method, tc.path, nil)
				r.RemoteAddr = remote
				r = r.WithContext(context.WithValue(r.Context(), http.LocalAddrContextKey, net.Addr(local)))
				w := httptest.NewRecorder()
				h.ServeHTTP(w, r)
				if w.Code != tc.code || w.Header().Get("Location") != tc.location || reached {
					t.Errorf("open %v from %s: %s %s: %d, Location %q, reached %v; want %d, Location %q, not reached",
						open, remote, tc.method, tc.path, w.Code, w.Header().Get("Location"), reached, tc.code, tc.location)
				}
			}
		}
	}
}

// In up and server the cockpit answers / and every GET path no vendor
// claims, to any caller; a vendor path, a session's prefix, a write and the
// API are what they were.
func TestCockpitAtRoot(t *testing.T) {
	t.Parallel()
	gwReached, cockpitReached := false, false
	gw := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { gwReached = true })
	ck := fakeSite{func(w http.ResponseWriter, r *http.Request) { cockpitReached = true }}
	local := &net.TCPAddr{IP: net.ParseIP("172.17.0.2"), Port: 8787}
	for _, open := range []bool{false, true} {
		for _, tc := range []struct {
			method, path string
			cockpit, gw  bool
			code         int
		}{
			{"GET", "/", true, false, 200},
			{"HEAD", "/", true, false, 200},
			{"GET", "/?t=abc", true, false, 200},
			{"GET", "/settings", true, false, 200},
			{"GET", "/assets/index-1.js", true, false, 200},
			// The brand's icon, not the cockpit's (package brand).
			{"GET", "/favicon.ico", false, false, 200},
			{"GET", "/robots.txt", false, false, 404},
			{"GET", "/runners", false, false, 404},
			{"POST", "/", false, false, 404},
			{"POST", "/settings", false, false, 404},
			{"GET", "/s/abc", false, false, 404},
			{"GET", "/s/abc/favicon.ico", false, false, 404},
			{"GET", "/s/abc/t/t_1/", false, false, 404},
			{"GET", "/v1x", false, false, 404},
			{"GET", "/backend-api", false, false, 404},
		} {
			gwReached, cockpitReached = false, false
			h := route(nil, vendors{anthropic: gw, openai: gw, openrouterAnth: gw, openrouterResps: gw, gemini: gw, cockpit: ck}, open)
			r := httptest.NewRequest(tc.method, tc.path, nil)
			r.RemoteAddr = "172.17.0.1:5000"
			r = r.WithContext(context.WithValue(r.Context(), http.LocalAddrContextKey, net.Addr(local)))
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			if w.Code != tc.code || cockpitReached != tc.cockpit || gwReached != tc.gw {
				t.Errorf("open %v: %s %s: %d, cockpit %v, gateway %v; want %d, %v, %v",
					open, tc.method, tc.path, w.Code, cockpitReached, gwReached, tc.code, tc.cockpit, tc.gw)
			}
		}
		// A vendor path stays the gateway's, and this machine's alone.
		gwReached, cockpitReached = false, false
		h := route(nil, vendors{anthropic: gw, openai: gw, openrouterAnth: gw, openrouterResps: gw, gemini: gw, cockpit: ck}, open)
		r := httptest.NewRequest("GET", "/v1/models", nil)
		r.RemoteAddr = "127.0.0.1:5000"
		r = r.WithContext(context.WithValue(r.Context(), http.LocalAddrContextKey, net.Addr(local)))
		h.ServeHTTP(httptest.NewRecorder(), r)
		if !gwReached || cockpitReached {
			t.Errorf("open %v: GET /v1/models reached gateway %v, cockpit %v", open, gwReached, cockpitReached)
		}
	}
}

// The link names the address the service listens on, and loopback for a
// wildcard one.
func TestSignInLink(t *testing.T) {
	t.Parallel()
	for listen, want := range map[string]string{
		"127.0.0.1:8787":    "http://127.0.0.1:8787/?t=abc",
		"0.0.0.0:9000":      "http://127.0.0.1:9000/?t=abc",
		"[::]:9001":         "http://127.0.0.1:9001/?t=abc",
		"[::1]:9002":        "http://[::1]:9002/?t=abc",
		"192.168.1.10:9003": "http://192.168.1.10:9003/?t=abc",
		// up passes the listener's own address, which is numeric; a named
		// port is still only text here, never parsed as a URL.
		"127.0.0.1:http-alt": "http://127.0.0.1:http-alt/?t=abc",
	} {
		if got := signInLink(listen, "abc"); got != want {
			t.Errorf("%s: %s, want %s", listen, got, want)
		}
	}
}

// A browser opens only on a desktop of this person's: not over SSH, not
// on a Linux with no display. When none opens, the reason says which case.
func TestBrowserCommand(t *testing.T) {
	t.Parallel()
	env := func(kv ...string) func(string) string {
		return func(k string) string {
			for i := 0; i+1 < len(kv); i += 2 {
				if kv[i] == k {
					return kv[i+1]
				}
			}
			return ""
		}
	}
	found := func(string) (string, error) { return "/usr/bin/xdg-open", nil }
	missing := func(string) (string, error) { return "", os.ErrNotExist }
	for _, tc := range []struct {
		name, goos string
		getenv     func(string) string
		look       func(string) (string, error)
		want       string
		why        string
	}{
		{"mac", "darwin", env(), found, "open", ""},
		{"mac over ssh", "darwin", env("SSH_CONNECTION", "1 2 3 4"), found, "", noBrowserSSH},
		{"linux desktop", "linux", env("DISPLAY", ":0"), found, "/usr/bin/xdg-open", ""},
		{"linux wayland", "linux", env("WAYLAND_DISPLAY", "wayland-0"), found, "/usr/bin/xdg-open", ""},
		{"linux no display", "linux", env(), found, "", noBrowserNoDisplay},
		{"linux no xdg-open", "linux", env("DISPLAY", ":0"), missing, "", noBrowserNoXDGOpen},
		{"linux over ssh", "linux", env("DISPLAY", ":10", "SSH_TTY", "/dev/pts/1"), found, "", noBrowserSSH},
		{"other", "windows", env(), found, "", noBrowserUnsupported},
	} {
		argv, why := browserCommand(tc.goos, tc.getenv, tc.look)
		if got := strings.Join(argv, " "); got != tc.want {
			t.Errorf("%s: %q, want %q", tc.name, got, tc.want)
		}
		if why != tc.why {
			t.Errorf("%s: why %q, want %q", tc.name, why, tc.why)
		}
	}
}

// openBrowser answers why no browser opened: over SSH it never tries, so
// no page is written and no program starts.
func TestOpenBrowserAnswersWhy(t *testing.T) {
	t.Parallel()
	ssh := func(k string) string {
		if k == "SSH_CONNECTION" {
			return "1 2 3 4"
		}
		return ""
	}
	home := t.TempDir()
	if why := openBrowser(home, "http://127.0.0.1:8787/?t=abc", ssh); why != noBrowserSSH {
		t.Errorf("ssh: %q, want %q", why, noBrowserSSH)
	}
	if _, err := os.Stat(filepath.Join(home, openFile)); !os.IsNotExist(err) {
		t.Errorf("ssh: page written or stat failed: %v", err)
	}
}

// The sign-in block prints the link, and when opening was asked and no
// browser opens, why: up -open over SSH prints the forward lines, plain up
// prints the link alone. SSH decides before the OS check, so this runs
// everywhere.
func TestPrintSignInLink(t *testing.T) {
	t.Parallel()
	ssh := func(k string) string {
		if k == "SSH_CONNECTION" {
			return "1 2 3 4"
		}
		return ""
	}
	link := "http://127.0.0.1:8787/?t=abc"
	for _, tc := range []struct {
		name    string
		tryOpen bool
		want    []string
		absent  []string
	}{
		{"up -open over ssh", true,
			[]string{link, "No browser opened: this is an SSH session", "ssh -N -o ExitOnForwardFailure=yes -L 127.0.0.1:8787:127.0.0.1:8787 <host>"},
			nil},
		{"up without -open over ssh", false,
			[]string{link},
			[]string{"No browser opened"}},
	} {
		var out bytes.Buffer
		printSignInLink(&out, t.TempDir(), link, tc.tryOpen, ssh)
		got := out.String()
		for _, w := range tc.want {
			if !strings.Contains(got, w) {
				t.Errorf("%s: missing %q in:\n%s", tc.name, w, got)
			}
		}
		for _, a := range tc.absent {
			if strings.Contains(got, a) {
				t.Errorf("%s: unwanted %q in:\n%s", tc.name, a, got)
			}
		}
	}
}

// up -open with no display prints the no-display line. Linux-only: the
// opener dispatches on runtime.GOOS, and only Linux maps an empty
// environment to no display (darwin would spawn a browser here).
func TestPrintSignInLinkNoDisplay(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("no-display opener branch is Linux-only")
	}
	t.Parallel()
	none := func(string) string { return "" }
	link := "http://127.0.0.1:8787/?t=abc"
	var out bytes.Buffer
	printSignInLink(&out, t.TempDir(), link, true, none)
	got := out.String()
	for _, w := range []string{link, "No browser opened: no display here"} {
		if !strings.Contains(got, w) {
			t.Errorf("missing %q in:\n%s", w, got)
		}
	}
}

// The no-browser lines say why and what to do: the SSH lines carry the
// forward with the link's own host and port, the others point at the link
// above.
func TestNoBrowserLines(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		why  string
		link string
		want string
	}{
		{
			"ssh loopback default port",
			noBrowserSSH,
			"http://127.0.0.1:8787/?t=abc",
			"No browser opened: this is an SSH session, and the link above is this machine's loopback. If it does not open on your machine, forward it first. On your own machine (not in this shell), run (replace <host> with the ssh target you used to get here; leave it running, then open the link above):\n" +
				"  ssh -N -o ExitOnForwardFailure=yes -L 127.0.0.1:8787:127.0.0.1:8787 <host>\n" +
				"The two 8787s must match. If ssh says the port is taken, stop what holds it on your machine, or restart with -listen 127.0.0.1:NEWPORT and use the new link.\n",
		},
		{
			"ssh loopback custom port",
			noBrowserSSH,
			"http://127.0.0.1:9000/?t=abc",
			"No browser opened: this is an SSH session, and the link above is this machine's loopback. If it does not open on your machine, forward it first. On your own machine (not in this shell), run (replace <host> with the ssh target you used to get here; leave it running, then open the link above):\n" +
				"  ssh -N -o ExitOnForwardFailure=yes -L 127.0.0.1:9000:127.0.0.1:9000 <host>\n" +
				"The two 9000s must match. If ssh says the port is taken, stop what holds it on your machine, or restart with -listen 127.0.0.1:NEWPORT and use the new link.\n",
		},
		{
			"ssh lan link",
			noBrowserSSH,
			"http://192.168.1.10:9003/?t=abc",
			"No browser opened: this is an SSH session. If your browser reaches 192.168.1.10 directly over a trusted network or VPN, just open the link above: no tunnel needed. Otherwise, on your own machine (not in this shell), run (replace <host> with the ssh target you used to get here; leave it running):\n" +
				"  ssh -N -o ExitOnForwardFailure=yes -L 127.0.0.1:9003:192.168.1.10:9003 <host>\n" +
				"then open this link on your own machine (the same sign-in, through the tunnel):\n" +
				"  http://127.0.0.1:9003/?t=abc\n",
		},
		{
			"ssh ipv6 lan link",
			noBrowserSSH,
			"http://[2001:db8::1]:9004/?t=abc",
			"No browser opened: this is an SSH session, and the link above uses IPv6 (2001:db8::1), which has no simple tunnel form. If your browser reaches it directly over a trusted network, just open the link above; otherwise restart with -listen 127.0.0.1:9004 and use the new link.\n",
		},
		{
			"ssh ipv4-mapped ipv6 link",
			noBrowserSSH,
			"http://[::ffff:192.168.1.10]:9003/?t=abc",
			"No browser opened: this is an SSH session, and the link above uses IPv6 (::ffff:192.168.1.10), which has no simple tunnel form. If your browser reaches it directly over a trusted network, just open the link above; otherwise restart with -listen 127.0.0.1:9003 and use the new link.\n",
		},
		{
			"ssh ipv4-mapped loopback link",
			noBrowserSSH,
			"http://[::ffff:127.0.0.1]:9005/?t=abc",
			"No browser opened: this is an SSH session, and the link above uses IPv6 (::ffff:127.0.0.1), which has no simple tunnel form. If your browser reaches it directly over a trusted network, just open the link above; otherwise restart with -listen 127.0.0.1:9005 and use the new link.\n",
		},
		{
			"ssh loopback v6 link",
			noBrowserSSH,
			"http://[::1]:9002/?t=abc",
			"No browser opened: this is an SSH session, and the link above uses [::1], which has no simple tunnel form. Restart with -listen 127.0.0.1:9002 and use the new link.\n",
		},
		{
			"no display",
			noBrowserNoDisplay,
			"http://127.0.0.1:8787/?t=abc",
			"No browser opened: no display here (neither DISPLAY nor WAYLAND_DISPLAY is set). Open the link above in a browser on this machine.\n",
		},
		{
			"no xdg-open",
			noBrowserNoXDGOpen,
			"http://127.0.0.1:8787/?t=abc",
			"No browser opened: xdg-open is not installed. Open the link above in a browser on this machine.\n",
		},
		{
			"unsupported",
			noBrowserUnsupported,
			"http://127.0.0.1:8787/?t=abc",
			"No browser opened: opening one is not supported on this system. Open the link above in a browser on this machine.\n",
		},
		{
			"unknown reason falls back",
			"bogus",
			"http://127.0.0.1:8787/?t=abc",
			"No browser opened: opening one is not supported on this system. Open the link above in a browser on this machine.\n",
		},
	} {
		if got := noBrowserLines(tc.why, tc.link); got != tc.want {
			t.Errorf("%s:\n%s\nwant:\n%s", tc.name, got, tc.want)
		}
	}
}

// The forward's host and port come from the printed link; a link that does
// not parse answers loopback and the default port.
func TestLinkHostPort(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		link string
		host string
		port string
	}{
		{"http://127.0.0.1:8787/?t=abc", "127.0.0.1", "8787"},
		{"http://127.0.0.1:9000/?t=abc", "127.0.0.1", "9000"},
		{"http://192.168.1.10:9003/?t=abc", "192.168.1.10", "9003"},
		{"http://[::1]:9002/?t=abc", "::1", "9002"},
		{"http://127.0.0.1/?t=abc", "127.0.0.1", "8787"},
		{"http:///x", "127.0.0.1", "8787"},
		{"http://[::1", "127.0.0.1", "8787"},
	} {
		if host, port := linkHostPort(tc.link); host != tc.host || port != tc.port {
			t.Errorf("%s: %s:%s, want %s:%s", tc.link, host, port, tc.host, tc.port)
		}
	}
}

// fakeSite serves what the cockpit has here: /, /settings and
// /assets/index-1.js.
type fakeSite struct{ h http.HandlerFunc }

func (f fakeSite) ServeHTTP(w http.ResponseWriter, r *http.Request) { f.h(w, r) }
func (f fakeSite) Serves(r *http.Request) bool {
	return (r.Method == "GET" || r.Method == "HEAD") &&
		(r.URL.Path == "/" || r.URL.Path == "/settings" || r.URL.Path == "/assets/index-1.js")
}

// The browser is opened on a page of the person's own, never on the link:
// a program's arguments are in the process list for every user to read.
func TestOpenPageHoldsTheLinkPrivately(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	link := "http://127.0.0.1:8787/?t=c0ffee"
	page, err := writeOpenPage(home, link)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(page, "c0ffee") {
		t.Fatalf("the page's path %s holds the code", page)
	}
	info, err := os.Stat(page)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("the page's mode: %v %v", info, err)
	}
	b, _ := os.ReadFile(page)
	for _, want := range []string{`content="0;url=http://127.0.0.1:8787/?t=c0ffee"`, `location.replace("http://127.0.0.1:8787/?t=c0ffee")`, `content="no-referrer"`} {
		if !strings.Contains(string(b), want) {
			t.Errorf("the page lacks %s:\n%s", want, b)
		}
	}
	// A later link's page is not removed by an earlier one's timer.
	if _, err := writeOpenPage(home, link+"2"); err != nil {
		t.Fatal(err)
	}
	removeOpenPage(page, link)
	if _, err := os.Stat(page); err != nil {
		t.Fatal("an earlier link's timer removed a later page")
	}
	removeOpenPage(page, link+"2")
	if _, err := os.Stat(page); !os.IsNotExist(err) {
		t.Fatalf("the page stayed: %v", err)
	}
	// A link that would break out of the attribute or the script is escaped.
	if p := openPage(`http://x/?t="><script>`); strings.Contains(p, `"><script>`) {
		t.Fatalf("not escaped: %s", p)
	}
}

// The cockpit takes no body: one sent is refused before the cockpit sees it.
func TestCockpitRefusesABody(t *testing.T) {
	t.Parallel()
	reached := false
	ck := fakeSite{func(w http.ResponseWriter, r *http.Request) { reached = true }}
	h := route(nil, vendors{cockpit: ck}, false)
	r := httptest.NewRequest("GET", "/settings", strings.NewReader("0123456789"))
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusBadRequest || reached || w.Header().Get("Connection") != "close" {
		t.Fatalf("GET /settings with a body: %d, reached %v, Connection %q", w.Code, reached, w.Header().Get("Connection"))
	}
}
