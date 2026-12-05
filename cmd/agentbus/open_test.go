package main

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/staysup/agentbus/api"
)

// openHome is a data folder with a token and, when addr is not "", an
// address file holding it.
func openHome(t *testing.T, addr string) string {
	t.Helper()
	home := t.TempDir()
	if err := os.WriteFile(filepath.Join(home, "token"), []byte("open-test-token\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if addr != "" {
		if err := os.WriteFile(filepath.Join(home, addressFile), []byte(addr+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return home
}

// tokenSeen is a server that counts the requests that carried the token.
func tokenSeen(t *testing.T, h http.HandlerFunc) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var n atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.Header.Get("Authorization"), "open-test-token") {
			n.Add(1)
		}
		if h != nil {
			h(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"code":"abc"}`))
	}))
	t.Cleanup(srv.Close)
	return srv, &n
}

func runOpenTest(home string, env map[string]string, args ...string) (int, string, string) {
	var out, errb bytes.Buffer
	code := runOpen(append([]string{"-print"}, args...), home, func(k string) string { return env[k] }, &out, &errb)
	return code, out.String(), errb.String()
}

// open sends the token where the data folder's service recorded it listens,
// and with no address recorded it sends nothing.
func TestOpenUsesTheRecordedAddress(t *testing.T) {
	srv, seen := tokenSeen(t, nil)
	if code, out, errb := runOpenTest(openHome(t, srv.URL), nil); code != 0 || !strings.Contains(out, "/?t=abc") {
		t.Fatalf("with the address recorded: %d %q %q", code, out, errb)
	}
	if seen.Load() != 1 {
		t.Fatalf("the service saw the token %d times, want 1", seen.Load())
	}
	code, out, errb := runOpenTest(openHome(t, ""), nil)
	if code == 0 || out != "" || !strings.Contains(errb, "no agentbus up or server is recorded as running") {
		t.Fatalf("with no address recorded: %d %q %q", code, out, errb)
	}
	// Recorded, and nothing answers there.
	srv.Close()
	code, _, errb = runOpenTest(openHome(t, srv.URL), nil)
	if code == 0 || !strings.Contains(errb, "no AgentBus service answers on") {
		t.Fatalf("with the recorded service gone: %d %q", code, errb)
	}
}

// The token goes to this machine only: a -listen or a recorded address off
// loopback is refused before anything is sent, and a wildcard is 127.0.0.1.
func TestOpenSendsTheTokenToLoopbackOnly(t *testing.T) {
	for _, tc := range []struct{ listen, want string }{
		{"127.0.0.1:9", "127.0.0.1:9"},
		{"[::1]:9", "[::1]:9"},
		{"0.0.0.0:9", "127.0.0.1:9"},
		{"[::]:9", "127.0.0.1:9"},
		{":9", "127.0.0.1:9"},
		{"127.0.0.1", "127.0.0.1:8787"},
	} {
		if got, ok := loopbackTarget(withPort(tc.listen)); !ok || got != tc.want {
			t.Errorf("%s: %q %v, want %q", tc.listen, got, ok, tc.want)
		}
	}
	for _, listen := range []string{"192.0.2.1:8787", "10.0.0.1", "[2001:db8::1]:8787", "example.com:8787"} {
		if got, ok := loopbackTarget(withPort(listen)); ok {
			t.Errorf("%s: taken as %q", listen, got)
		}
		home := openHome(t, "")
		if code, _, errb := runOpenTest(home, nil, "-listen", listen); code != 2 || !strings.Contains(errb, "this machine's address") {
			t.Errorf("-listen %s: %d %q", listen, code, errb)
		}
		home = openHome(t, "http://"+listen)
		if code, _, errb := runOpenTest(home, nil); code != 1 || !strings.Contains(errb, "does not hold this machine's address") {
			t.Errorf("recorded %s: %d %q", listen, code, errb)
		}
	}
}

// No proxy from the environment, and a redirect is not followed with the
// token.
func TestOpenFollowsNoProxyOrRedirect(t *testing.T) {
	c := openClient()
	if tr, ok := c.Transport.(*http.Transport); !ok || tr.Proxy != nil {
		t.Fatal("open's client takes a proxy from the environment")
	}
	other, otherSeen := tokenSeen(t, nil)
	srv, _ := tokenSeen(t, func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL+api.SignInCodesPath, http.StatusTemporaryRedirect)
	})
	code, out, errb := runOpenTest(openHome(t, srv.URL), nil)
	if code == 0 || out != "" || !strings.Contains(errb, "answered status 307") {
		t.Fatalf("on a redirect: %d %q %q", code, out, errb)
	}
	if otherSeen.Load() != 0 {
		t.Fatal("the token followed the redirect")
	}
}

// Inside a turn, open refuses and sends nothing: the link would reach the
// turn's output and the record.
func TestOpenRefusesInsideATurn(t *testing.T) {
	srv, seen := tokenSeen(t, nil)
	code, out, errb := runOpenTest(openHome(t, srv.URL), map[string]string{"AGENTBUS_TOKEN": "abr_x", "AGENTBUS_URL": srv.URL})
	if code != 2 || out != "" || errb != openInTurn+"\n" {
		t.Fatalf("inside a turn: %d %q %q", code, out, errb)
	}
	if seen.Load() != 0 {
		t.Fatal("open sent the token from inside a turn")
	}
}

// -listen wins over the recorded address: the token goes to -listen only.
func TestOpenListenOverridesTheRecordedAddress(t *testing.T) {
	recorded, recordedSeen := tokenSeen(t, nil)
	asked, askedSeen := tokenSeen(t, nil)
	host := strings.TrimPrefix(asked.URL, "http://")
	code, out, errb := runOpenTest(openHome(t, recorded.URL), nil, "-listen", host)
	if code != 0 || !strings.Contains(out, "http://"+host+"/?t=abc") {
		t.Fatalf("with -listen: %d %q %q", code, out, errb)
	}
	if askedSeen.Load() != 1 || recordedSeen.Load() != 0 {
		t.Fatalf("-listen saw the token %d times, the recorded address %d", askedSeen.Load(), recordedSeen.Load())
	}
}

// A stop removes only the address it wrote: a later start's file stays.
func TestRemoveAddressKeepsALaterStartsFile(t *testing.T) {
	home := t.TempDir()
	first, err := writeAddress(home, "127.0.0.1:1111")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := writeAddress(home, "127.0.0.1:2222"); err != nil {
		t.Fatal(err)
	}
	removeAddress(home, first)
	b, err := os.ReadFile(filepath.Join(home, addressFile))
	if err != nil || strings.TrimSpace(string(b)) != "http://127.0.0.1:2222" {
		t.Fatalf("a later start's address file: %q %v", b, err)
	}
	removeAddress(home, string(b))
	if _, err := os.Stat(filepath.Join(home, addressFile)); err == nil {
		t.Fatal("its own address file stayed")
	}
}
