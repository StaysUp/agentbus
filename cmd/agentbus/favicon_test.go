package main

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/staysup/agentbus/brand"
	"github.com/staysup/agentbus/cockpit"
)

// The page that opens the sign-in link links the icons at the service's
// address, and no icon's address carries the link's code.
func TestOpenPageLinksIcons(t *testing.T) {
	t.Parallel()
	p := openPage(signInLink("http://127.0.0.1:8787", "secret-code"))
	head, _, ok := strings.Cut(p, "</head>")
	if !ok || !strings.Contains(head, brand.Head("http://127.0.0.1:8787")) {
		t.Fatalf("the head does not link the icons: %s", head)
	}
	for _, link := range strings.Split(head, "<link ")[1:] {
		if strings.Contains(link, "secret-code") {
			t.Errorf("an icon's link carries the code: %s", link)
		}
	}
}

// The icons are served to a caller without a token, in a build with the
// cockpit packed, without it, and with no cockpit at all (a runner), each
// with the brand's bytes, unless a packed cockpit has its own file at that
// path. Never under a session's prefix, never to a write, never with a body.
func TestRouteServesIcons(t *testing.T) {
	t.Parallel()
	own := []byte(`<svg id="cockpit's own"/>`)
	packed := cockpit.New(fstest.MapFS{
		"index.html":  {Data: []byte("<!doctype html><html><head><title>AgentBus</title></head></html>")},
		"favicon.svg": {Data: own},
	})
	for _, c := range []struct {
		name string
		site site
	}{
		{"packed", packed},
		{"not packed", cockpit.New(fstest.MapFS{".keep": {}})},
		{"runner", nil},
	} {
		h := route(nil, vendors{cockpit: c.site}, false)
		for _, path := range brand.Paths() {
			want, ctype, _ := brand.File(path)
			if c.name == "packed" && path == "/favicon.svg" {
				want = own
			}
			r := httptest.NewRequest("GET", path, nil)
			r.Host = "127.0.0.1:8787"
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			if w.Code != 200 {
				t.Errorf("%s: GET %s: %d %s", c.name, path, w.Code, w.Body)
				continue
			}
			if got := w.Header().Get("Content-Type"); got != ctype {
				t.Errorf("%s: %s: Content-Type %q, want %q", c.name, path, got, ctype)
			}
			if !bytes.Equal(w.Body.Bytes(), want) {
				t.Errorf("%s: %s: not the expected bytes (%d, want %d)", c.name, path, w.Body.Len(), len(want))
			}
			if w.Header().Get("Connection") != "close" {
				t.Errorf("%s: %s: not served as a public reply", c.name, path)
			}
		}
		for _, tc := range []struct {
			method, path string
			body         string
			code         int
		}{
			{"GET", "/s/abc/favicon.ico", "", http.StatusNotFound},
			{"POST", "/favicon.ico", "", http.StatusNotFound},
			{"GET", "/favicon.ico", "0123456789", http.StatusBadRequest},
			{"GET", "/favicon/favicon.svg", "", http.StatusNotFound},
		} {
			r := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
			if tc.body == "" {
				r = httptest.NewRequest(tc.method, tc.path, nil)
			}
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			if w.Code != tc.code {
				t.Errorf("%s: %s %s: %d, want %d", c.name, tc.method, tc.path, w.Code, tc.code)
			}
		}
	}
}
