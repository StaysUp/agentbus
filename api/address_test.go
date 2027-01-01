package api

import (
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/store"
)

// CheckURL takes a clean origin only, the one shape a browser sends.
func TestCheckURL(t *testing.T) {
	t.Parallel()
	for raw, ok := range map[string]bool{
		"https://ctl.test":           true,
		"http://ctl.test":            true,
		"https://ctl.test:8443":      true,
		"http://192.168.1.10:8787":   true,
		"https://[2001:db8::1]":      true,
		"https://[2001:db8::1]:8443": true,
		"":                           false,
		"ctl.test":                   false,
		"//ctl.test":                 false,
		"ftp://ctl.test":             false,
		"https://":                   false,
		"https://ctl.test/":          false,
		"https://ctl.test/ab":        false,
		"https://ctl.test?x=1":       false,
		"https://ctl.test?":          false,
		"https://ctl.test#x":         false,
		"https://me@ctl.test":        false,
		"https://Control.Example":    false,
		"HTTPS://ctl.test":           false,
		"https://ctl.test.":          false,
		"https://ctl.test:":          false,
		"https://ctl.test:443":       false,
		"http://ctl.test:80":         false,
		"https://ctl.test:0":         false,
		"https://ctl.test:08443":     false,
		"https://ctl.test:65536":     false,
		"https://ctl.test:99999":     false,
		"https://ctl.test:123456":    false,
		"https://[fe80::1%25en0]":    false,
		"https://ctl-1.my-net.test":  true,
		"https://ctl-1.my_net.test":  false, // no certificate names it, and the join refuses it
		"https://localhost:8443":     true,
		"https://xn--bcher-kva.test": true,
		// A browser rewrites each of these, so its Host and Origin would never match.
		"https://[2001:0db8:0:0:0:0:0:1]:8443": false,
		"https://[2001:DB8::1]":                false,
		"https://[::ffff:192.168.1.10]":        false,
		"https://127.1:8443":                   false,
		"https://2130706433":                   false,
		"https://0x7f.0.0.1":                   false,
		"https://0x7f000001":                   false,
		"https://192.168.01.10":                false,
		"https://ctl.10":                       false,
		"https://b\u00fccher.test":             false,
		"https://ctl%2etest":                   false,
		// No name of a host, and not safe in a command line.
		"https://ctl;id.test":     false,
		"https://ctl$x.test":      false,
		"https://ctl'.test":       false,
		"https://ctl..test":       false,
		"https://.ctl.test":       false,
		"https://me:pw@ctl.test":  false,
		"https://control example": false,
		" https://ctl.test":       false,
	} {
		if got := CheckURL(raw); got != ok {
			t.Errorf("CheckURL(%q) = %v, want %v", raw, got, ok)
		}
	}
	// As long as the join's own limit, and one byte more.
	part := strings.Repeat("a", 63) + "."
	longest := "https://" + part + part + part[:60] + ".a"
	longest += strings.Repeat("a", 200-len(longest))
	if !CheckURL(longest) || !queue.ServerOK(longest) {
		t.Errorf("an address of %d bytes is refused", len(longest))
	}
	if CheckURL(longest + "a") {
		t.Error("an address too long to join by is taken")
	}
	st, err := store.Open(filepath.Join(t.TempDir(), "events.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if _, err := New(Config{Store: st, Keys: keysOf(token), Port: "1", URL: "https://ctl.test/"}); err == nil {
		t.Error("New took a URL with a path")
	}
}

// urlEnv is an API on loopback that was told its address, url.
func urlEnv(t *testing.T, url string, anyHost bool) (*httptest.Server, *API, string) {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "events.db"))
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewUnstartedServer(nil)
	_, port, _ := net.SplitHostPort(srv.Listener.Addr().String())
	a, err := New(Config{Store: st, Keys: keysOf(token), Port: port, URL: url, AnyHost: anyHost, BaseURL: "http://127.0.0.1:" + port})
	if err != nil {
		t.Fatal(err)
	}
	srv.Config.Handler = a
	srv.Start()
	t.Cleanup(func() { srv.Close(); st.Close() })
	return srv, a, port
}

// With -url, its host passes the Host check, and only it: another port,
// another name, a name that ends in it, a trailing dot and a forwarding header
// are refused as every other name is. Upper case is the same name. The
// loopback names go on working, for an agent's own calls.
func TestHostCheckTakesTheURL(t *testing.T) {
	t.Parallel()
	srv, _, port := urlEnv(t, "https://ctl.test", false)
	type hostCase struct {
		host string
		hdr  map[string]string
		want int
	}
	for _, c := range []hostCase{
		{"ctl.test", nil, 200},
		{"CTL.Test", nil, 200},
		{"127.0.0.1:" + port, nil, 200},
		{"localhost:" + port, nil, 200},
		{"[::1]:" + port, nil, 200},
		{"ctl.test:443", nil, 403},
		{"ctl.test:8443", nil, 403},
		{"ctl.test:" + port, nil, 403},
		{"ctl.test.", nil, 403},
		{"evil.ctl.test", nil, 403},
		{"evilctl.test", nil, 403},
		{"ctl.test.evil.example", nil, 403},
		{"evil.example", nil, 403},
		{"127.0.0.1", nil, 403},
		{"evil.example", map[string]string{"X-Forwarded-Host": "ctl.test"}, 403},
		{"evil.example", map[string]string{"Forwarded": "host=ctl.test;proto=https"}, 403},
		{"evil.example", map[string]string{"X-Forwarded-For": "127.0.0.1", "X-Forwarded-Proto": "https"}, 403},
	} {
		r, _ := http.NewRequest("GET", srv.URL+"/api/v0/sessions", nil)
		r.Host = c.host
		r.Header.Set("Authorization", "Bearer "+token)
		for k, v := range c.hdr {
			r.Header.Set(k, v)
		}
		resp, body := do(t, r)
		if resp.StatusCode != c.want {
			t.Errorf("Host %q %v: %d %s, want %d", c.host, c.hdr, resp.StatusCode, body, c.want)
			continue
		}
		noToken(t, resp, body)
		if c.want == 403 {
			// It says which setting to change, and nothing of the
			// service's own names or port.
			if !strings.Contains(body, "-url") || strings.Contains(body, "ctl.test") || strings.Contains(body, port) || resp.Header.Get("Access-Control-Allow-Origin") != "" {
				t.Errorf("Host %q: the refusal %s", c.host, body)
			}
		}
	}
	// A port in the URL is the port the Host must name.
	srv2, _, _ := urlEnv(t, "https://ctl.test:8443", false)
	for host, want := range map[string]int{"ctl.test:8443": 200, "ctl.test": 403, "ctl.test:443": 403} {
		r, _ := http.NewRequest("GET", srv2.URL+"/api/v0/sessions", nil)
		r.Host = host
		r.Header.Set("Authorization", "Bearer "+token)
		if resp, body := do(t, r); resp.StatusCode != want {
			t.Errorf("-url with a port, Host %q: %d %s, want %d", host, resp.StatusCode, body, want)
		}
	}
	// Beyond loopback the Host check stays off, as before: -url does not
	// turn it on.
	srv3, _, _ := urlEnv(t, "https://ctl.test", true)
	r, _ := http.NewRequest("GET", srv3.URL+"/api/v0/sessions", nil)
	r.Host = "192.168.1.10:8787"
	r.Header.Set("Authorization", "Bearer "+token)
	if resp, body := do(t, r); resp.StatusCode != 200 {
		t.Errorf("beyond loopback: %d %s", resp.StatusCode, body)
	}
}

// With -url, a sign-in is taken from that one origin exactly, through a proxy
// that keeps Host and one that sets it to control's loopback address. Its
// scheme and port count; a name that ends in it, a trailing dot and a
// forwarding header do not help another origin.
func TestSignInTakesTheURLsOrigin(t *testing.T) {
	t.Parallel()
	srv, a, port := urlEnv(t, "https://ctl.test", false)
	loop := "127.0.0.1:" + port
	for _, c := range []struct {
		host, origin string
		hdr          map[string]string
		want         int
	}{
		{"ctl.test", "https://ctl.test", map[string]string{"Sec-Fetch-Site": "same-origin"}, 200},
		{"ctl.test", "", nil, 200},
		{"CTL.TEST", "https://ctl.test", nil, 200},
		// A proxy that sets Host to control's own address.
		{loop, "https://ctl.test", nil, 200},
		// On this machine, at the loopback address, as before.
		{loop, "http://" + loop, nil, 200},
		{"ctl.test", "http://ctl.test", nil, 403},
		{"ctl.test", "http://ctl.test", map[string]string{"X-Forwarded-Proto": "https"}, 403},
		{"ctl.test", "http://ctl.test", map[string]string{"Forwarded": "proto=https"}, 403},
		{"ctl.test", "https://ctl.test:8443", nil, 403},
		{"ctl.test", "https://ctl.test.", nil, 403},
		{"ctl.test", "https://evil.ctl.test", nil, 403},
		{"ctl.test", "https://ctl.test.evil.example", nil, 403},
		{"ctl.test", "https://evil.example", nil, 403},
		{"ctl.test", "https://evil.example", map[string]string{"X-Forwarded-Host": "evil.example"}, 403},
		{"ctl.test", "null", nil, 403},
		{"ctl.test", "https://ctl.test", map[string]string{"Sec-Fetch-Site": "cross-site"}, 403},
		{loop, "http://ctl.test", nil, 403},
		{loop, "https://evil.example", nil, 403},
	} {
		code := a.NewSignInCode()
		body, _ := json.Marshal(SignInRequest{Code: code})
		r, _ := http.NewRequest("POST", srv.URL+SignInPath, strings.NewReader(string(body)))
		r.Host = c.host
		r.Header.Set("Content-Type", "application/json")
		if c.origin != "" {
			r.Header.Set("Origin", c.origin)
		}
		for k, v := range c.hdr {
			r.Header.Set(k, v)
		}
		resp, got := do(t, r)
		if resp.StatusCode != c.want || resp.Header.Get("Access-Control-Allow-Origin") != "" {
			t.Errorf("Host %q, Origin %q %v: %d %s, want %d", c.host, c.origin, c.hdr, resp.StatusCode, got, c.want)
		}
		if c.want != 200 {
			noToken(t, resp, got)
		}
	}
}
