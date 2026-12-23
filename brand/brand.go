// Package brand holds the brand kit's favicon set, the one copy in the
// binary, and serves it at fixed paths for the pages agentbus serves itself:
// the docs, the page a build without the cockpit answers at /, and the page
// that opens the sign-in link.
//
// The files in favicon/ are the kit's own (agentbus-notes
// brand/final/favicon), byte for byte. Change them there and copy them here;
// never edit them here.
//
// It imports nothing of the module, so every package may use it.
package brand

import (
	"embed"
	"net/http"
)

//go:embed favicon
var files embed.FS

// icon is one file of the set: the path it is served at and linked by, its
// content type, and the attributes of its link in a page's head.
type icon struct {
	path, ctype, link string
}

// icons are the set, in the order a page's head links them: the SVG first,
// then the PNGs at 32 and 16, the ICO for browsers that take nothing else,
// and the home-screen icon.
var icons = []icon{
	{"/favicon.svg", "image/svg+xml", `rel="icon" type="image/svg+xml"`},
	{"/favicon-32.png", "image/png", `rel="icon" type="image/png" sizes="32x32"`},
	{"/favicon-16.png", "image/png", `rel="icon" type="image/png" sizes="16x16"`},
	{"/favicon.ico", "image/x-icon", `rel="icon" type="image/x-icon"`},
	{"/apple-touch-icon.png", "image/png", `rel="apple-touch-icon" sizes="180x180"`},
}

// Paths are the paths the set is served at, in the order Head links them.
func Paths() []string {
	out := make([]string, len(icons))
	for i, ic := range icons {
		out[i] = ic.path
	}
	return out
}

// Head is the link elements for a page's head. origin goes before each
// path: empty for a page this service serves, or the service's own
// scheme and host ("http://127.0.0.1:8787") for a page opened from a file.
// origin is not escaped: pass only a scheme and host.
func Head(origin string) string {
	s := ""
	for _, ic := range icons {
		s += `<link ` + ic.link + ` href="` + origin + ic.path + `">`
	}
	return s
}

// File is the bytes and content type of the icon served at path, or ok
// false when path is none of the set's.
func File(path string) (data []byte, ctype string, ok bool) {
	for _, ic := range icons {
		if ic.path == path {
			data, err := files.ReadFile("favicon" + path)
			if err != nil {
				return nil, "", false
			}
			return data, ic.ctype, true
		}
	}
	return nil, "", false
}

// Serves reports whether r is a read of one of the set's paths.
func Serves(r *http.Request) bool {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		return false
	}
	_, _, ok := File(r.URL.Path)
	return ok
}

// Handler answers a read of one of the set's paths with its file, and
// anything else with 404. It reads nothing of the request but its method
// and path, and the reply names nothing but the file.
var Handler http.Handler = http.HandlerFunc(serve)

func serve(w http.ResponseWriter, r *http.Request) {
	data, ctype, ok := File(r.URL.Path)
	if !ok || !Serves(r) {
		http.Error(w, "agentbus: no such icon", http.StatusNotFound)
		return
	}
	h := w.Header()
	h.Set("Content-Type", ctype)
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Cache-Control", "no-cache")
	// An SVG opened on its own is a document: it may run nothing and load
	// nothing but its own inline styles.
	h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'")
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodGet {
		_, _ = w.Write(data)
	}
}
