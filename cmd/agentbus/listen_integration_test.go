//go:build integration

package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/staysup/agentbus/api"
	"github.com/staysup/agentbus/cockpit"
)

// get sends GET path to addr with the given Host and token.
func get(t *testing.T, addr, host, path, tok string) (int, string) {
	t.Helper()
	req, _ := http.NewRequest("GET", "http://"+addr+path, nil)
	req.Host = host
	if tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

// The default, loopback, keeps the Host check exactly: a loopback name on
// another port is refused, as a Docker port publish would send it.
func TestLoopbackListenChecksHost(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	svc := startService(t, home, "http://127.0.0.1:1")
	tok := readToken(t, home)
	if !svc.loopback {
		t.Fatal("127.0.0.1 not loopback")
	}
	_, port, _ := net.SplitHostPort(svc.addr)
	for host, want := range map[string]int{
		"127.0.0.1:" + port: 200, "localhost:" + port: 200,
		"127.0.0.1:1": 403, "localhost:8788": 403, "evil.example:" + port: 403,
	} {
		if code, body := get(t, svc.addr, host, "/api/v0/agents", tok); code != want {
			t.Errorf("Host %q: %d %s, want %d", host, code, body, want)
		}
	}
}

func TestNonLoopbackListen(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	loginFake(t)
	svc, err := startT(t, config{listen: "0.0.0.0:0", home: home, upstream: mustURL("http://127.0.0.1:1"),
		chatgpt: mustURL("http://127.0.0.1:1"), logf: t.Logf})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(svc.stop)
	if svc.loopback {
		t.Fatal("0.0.0.0 reported as loopback")
	}
	tok := readToken(t, home)
	_, port, _ := net.SplitHostPort(svc.addr)
	local := "127.0.0.1:" + port
	// Any Host: a loopback name on another port (a Docker publish), a
	// machine's name, anything. The token is what guards the API.
	for _, host := range []string{local, "127.0.0.1:8788", "localhost:1", "myvm.example.com", "evil.example:" + port} {
		if code, body := get(t, local, host, "/api/v0/agents", tok); code != 200 {
			t.Errorf("Host %q with the token: %d %s, want 200", host, code, body)
		}
		if code, _ := get(t, local, host, "/api/v0/agents", ""); code != 401 {
			t.Errorf("Host %q without a token: %d, want 401", host, code)
		}
		if code, _ := get(t, local, host, "/api/v0/agents", "wrong"); code != 401 {
			t.Errorf("Host %q with a wrong token: %d, want 401", host, code)
		}
	}
	// A vendor path from this machine reaches the gateway: the upstream is
	// unreachable, so the gateway answers 502, not the 403 below.
	if code, body := get(t, local, local, "/v1/messages", ""); code == 403 {
		t.Errorf("vendor path from loopback: %d %s", code, body)
	}
}

// The agent is handed the loopback address, never 0.0.0.0, in both its
// vendor base URL and its tool server's.
func TestNonLoopbackHandsAgentsLoopback(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ownEnv(t).Setenv("ABTEST_FAKE_AGENT", "1")
	ownEnv(t).Setenv("ANTHROPIC_BASE_URL", "")
	ownEnv(t).Setenv("OPENAI_BASE_URL", "")
	loginFake(t)
	svc, err := startT(t, config{listen: "0.0.0.0:0", home: home, upstream: mustURL("http://127.0.0.1:1"),
		chatgpt: mustURL("http://127.0.0.1:1"), logf: t.Logf, noReplay: true,
		lookPath: func(string) (string, error) { return self, nil }})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(svc.stop)
	tok := readToken(t, home)
	report := filepath.Join(t.TempDir(), "report")
	ownEnv(t).Setenv("ABTEST_FAKE_OUT", report)
	ownEnv(t).Setenv("ABTEST_FAKE_EXIT", "0")
	_, port, _ := net.SplitHostPort(svc.addr)
	want := "http://127.0.0.1:" + port
	out, _ := postRunRunning(t, svc, tok, map[string]any{"agent": "claude", "folder": t.TempDir(), "prompt": "hi"})
	id, _ := out["session"].(string)
	// The gateway is the built-in runner's, which listens on loopback only;
	// control's API is still handed as its loopback address.
	base, _ := out["base_url"].(string)
	if !strings.HasPrefix(base, "http://127.0.0.1:") || !strings.Contains(base, "/s/"+id+"/t/") {
		t.Fatalf("base_url %q, want a loopback gateway of the turn", base)
	}
	waitClosed(t, svc.store, id)
	r := readReport(t, report)
	if s := settingsArg(r.Args); !strings.Contains(s, `"ANTHROPIC_BASE_URL":"`+base+`"`) {
		t.Errorf("child --settings %q, want gateway %q", s, base)
	}
	if r.ToolsBase != want {
		t.Errorf("child's tool server at %q, want %q", r.ToolsBase, want)
	}
}

// A request the router refuses before reading its body is answered at once,
// and its connection closed soon after, even when the body never arrives: the
// server would otherwise wait for the body with no deadline.
func TestRefusalDoesNotWaitForBody(t *testing.T) {
	t.Parallel()
	svc := startService(t, t.TempDir(), "http://127.0.0.1:1")
	// The cockpit's / and pages too, whether packed or not: a GET with a
	// body it never sends.
	for _, req := range []string{"POST /nothing", "POST /a/../v1", "GET /", "GET /settings", "GET /assets/index.js"} {
		method, path, _ := strings.Cut(req, " ")
		c, err := net.Dial("tcp", svc.addr)
		if err != nil {
			t.Fatal(err)
		}
		fmt.Fprintf(c, "%s %s HTTP/1.1\r\nHost: %s\r\nAccept: text/html\r\nContent-Length: 10\r\n\r\n", method, path, svc.addr)
		// A server that waited for the body never answers these reads.
		resp, err := http.ReadResponse(bufio.NewReader(c), nil)
		if err != nil {
			t.Fatalf("%s: no answer while the body is withheld: %v", path, err)
		}
		if resp.StatusCode/100 != 4 || !resp.Close {
			t.Errorf("%s: status %d, close %v; want a 4xx and a closed connection", path, resp.StatusCode, resp.Close)
		}
		io.Copy(io.Discard, resp.Body)
		// The socket itself must close, not only the header say so.
		if _, err := c.Read(make([]byte, 1)); err != io.EOF {
			t.Errorf("%s: the connection stayed open while the body is withheld: %v", path, err)
		}
		c.Close()
	}
}

// agentbus up serves the cockpit at / on loopback and on 0.0.0.0: in a
// source build, the page that says it is not packed, which links to the docs
// that answer. Its sign-in link's code trades once for the token, from the
// service's own address. A file the cockpit does not have gets 404 on both.
func TestRootServesTheCockpit(t *testing.T) {
	t.Parallel()
	for _, listen := range []string{"127.0.0.1:0", "0.0.0.0:0"} {
		home := t.TempDir()
		loginFake(t)
		svc, err := startT(t, config{listen: listen, home: home, upstream: mustURL("http://127.0.0.1:1"),
			chatgpt: mustURL("http://127.0.0.1:1"), logf: t.Logf})
		if err != nil {
			t.Fatal(err)
		}
		_, port, _ := net.SplitHostPort(svc.addr)
		host := "127.0.0.1:" + port
		code, body := get(t, svc.addr, host, "/", "")
		want := "The cockpit is not packed in this build"
		if cockpit.Packed() {
			want = `<meta name="agentbus" content="served">`
		}
		if code != 200 || !strings.Contains(body, want) {
			t.Errorf("%s: GET /: %d %s", listen, code, body)
		}
		if code, _ := get(t, svc.addr, host, "/docs", ""); code != 200 {
			t.Errorf("%s: /docs: %d, want 200", listen, code)
		}
		if code, _ := get(t, svc.addr, host, "/favicon.ico", ""); code != 200 {
			t.Errorf("%s: /favicon.ico: %d, want 200 (the brand kit's icon)", listen, code)
		}
		if code, body := get(t, svc.addr, host, "/robots.txt", ""); code != 404 {
			t.Errorf("%s: /robots.txt: %d %s, want 404", listen, code, body)
		}

		link := signInLink(svc.linkBase(), svc.api.NewSignInCode())
		u, _ := url.Parse(link)
		tradeCode := func() (int, string) {
			req, _ := http.NewRequest("POST", "http://"+svc.addr+api.SignInPath, strings.NewReader(`{"code":"`+u.Query().Get("t")+`"}`))
			req.Host = host
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Origin", "http://"+host)
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			b, _ := io.ReadAll(resp.Body)
			return resp.StatusCode, string(b)
		}
		if u.Host != host || u.Path != "/" {
			t.Errorf("%s: the link %s", listen, u.Redacted())
		}
		// The sign-in gives the cockpit a key of its own, never the first key.
		var in api.SignedIn
		if code, body := tradeCode(); code != 200 || json.Unmarshal([]byte(body), &in) != nil || in.Token == "" || in.Token == readToken(t, home) {
			t.Errorf("%s: the code's first use: %d", listen, code)
		} else if code, _ := keyCall(t, svc, in.Token, "GET", "/api/v0/sessions", ""); code != http.StatusOK {
			t.Errorf("%s: the cockpit's key: %d", listen, code)
		}
		if code, _ := tradeCode(); code != http.StatusUnauthorized {
			t.Errorf("%s: the code's second use: %d", listen, code)
		}
		svc.stop()
	}
}
