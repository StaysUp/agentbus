package brand

import (
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// kit is the brand kit's favicon set (agentbus-notes brand/final/favicon):
// each path, its content type, and the SHA-256 of the kit's own file. A
// file changed here and not in the kit fails this test.
var kit = []struct{ path, ctype, sum string }{
	{"/favicon.svg", "image/svg+xml", "dea0503c5bbef4e5c4a51d04aad398eed8af00c146508b87961901961efe9902"},
	{"/favicon-32.png", "image/png", "6cd0cf8b6dccc6d4863400c898a283d8e17d4c3ff066ef4d9d64fb58dbd96c12"},
	{"/favicon-16.png", "image/png", "452af237df8973be8aec0d5793288baeb12fddfa5da00ffb7cf791ef32e8f4e1"},
	{"/favicon.ico", "image/x-icon", "60a7c2499d28ac537ba458bc36d5bf040a1066e61b0b9a6b0f265e33a5bc0042"},
	{"/apple-touch-icon.png", "image/png", "d5d903ad2ed24a38289ac62e9358fcefd834cf7bf7421598ad0992d97f6fc424"},
}

func get(method, path string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	Handler.ServeHTTP(w, httptest.NewRequest(method, path, nil))
	return w
}

// Each icon answers with its content type and the kit's exact bytes, and
// HEAD with the headers and no body.
func TestIconsAreTheKits(t *testing.T) {
	if got := Paths(); len(got) != len(kit) {
		t.Fatalf("paths %v, want %d", got, len(kit))
	}
	for i, k := range kit {
		if Paths()[i] != k.path {
			t.Errorf("path %d: %s, want %s", i, Paths()[i], k.path)
		}
		w := get("GET", k.path)
		if w.Code != 200 {
			t.Errorf("GET %s: %d", k.path, w.Code)
			continue
		}
		if got := w.Header().Get("Content-Type"); got != k.ctype {
			t.Errorf("%s: Content-Type %q, want %q", k.path, got, k.ctype)
		}
		if w.Header().Get("X-Content-Type-Options") != "nosniff" {
			t.Errorf("%s: no nosniff", k.path)
		}
		sum := sha256.Sum256(w.Body.Bytes())
		if hex.EncodeToString(sum[:]) != k.sum {
			t.Errorf("%s: not the kit's bytes (%d bytes)", k.path, w.Body.Len())
		}
		h := get("HEAD", k.path)
		if h.Code != 200 || h.Body.Len() != 0 || h.Header().Get("Content-Type") != k.ctype {
			t.Errorf("HEAD %s: %d, %d bytes, %q", k.path, h.Code, h.Body.Len(), h.Header().Get("Content-Type"))
		}
	}
}

// Only reads of the set's paths are served: nothing else of the embedded
// folder, and no other method.
func TestOnlyTheSet(t *testing.T) {
	for _, tc := range []struct{ method, path string }{
		{"GET", "/"},
		{"GET", "/favicon"},
		{"GET", "/favicon/favicon.svg"},
		{"GET", "/brand.go"},
		{"GET", "/favicon.SVG"},
		{"GET", "/s/abc/favicon.ico"},
		{"POST", "/favicon.ico"},
		{"PUT", "/favicon.svg"},
		{"DELETE", "/favicon.svg"},
	} {
		r := httptest.NewRequest(tc.method, tc.path, nil)
		if Serves(r) {
			t.Errorf("%s %s: served", tc.method, tc.path)
		}
		if w := get(tc.method, tc.path); w.Code != http.StatusNotFound {
			t.Errorf("%s %s: %d, want 404", tc.method, tc.path, w.Code)
		}
	}
}

// The head links the set in its order, svg first, at origin.
func TestHead(t *testing.T) {
	want := `<link rel="icon" type="image/svg+xml" href="/favicon.svg">` +
		`<link rel="icon" type="image/png" sizes="32x32" href="/favicon-32.png">` +
		`<link rel="icon" type="image/png" sizes="16x16" href="/favicon-16.png">` +
		`<link rel="icon" type="image/x-icon" href="/favicon.ico">` +
		`<link rel="apple-touch-icon" sizes="180x180" href="/apple-touch-icon.png">`
	if got := Head(""); got != want {
		t.Errorf("Head:\n%s\nwant\n%s", got, want)
	}
	if got := Head("http://127.0.0.1:8787"); !strings.Contains(got, `href="http://127.0.0.1:8787/favicon.svg"`) ||
		strings.Count(got, `href="http://127.0.0.1:8787/`) != len(kit) {
		t.Errorf("Head at an origin: %s", got)
	}
}
