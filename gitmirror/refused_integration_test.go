//go:build integration

package gitmirror

import (
	"io"
	"net/http"
	"net/http/httptest"
	"path"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

// Each way the remote does not take a request has words of its own, for
// the box and for the outcome recorded, and none of the remote's: at the
// refs list, and at a push whose refs the remote refuses first, as GitHub
// does with a token that may only read. A push whose own request is
// answered 401 or 403 stays unknown, with what the status says added.
// Before 2026-12-23 a refused token and a missing repository read the
// same, and a refused push only as not sent.
func TestRemoteRefusalsHaveTheirOwnWords(t *testing.T) {
	for _, c := range []struct {
		name   string
		status int // 0 drops the connection
		want   string
		code   int // what the box's refs list gets
	}{
		{"token refused", 401, whyToken, 404},
		{"request refused", 403, whyRequest, 404},
		{"no repository", 404, whyUnread, 404},
		{"no answer", 0, whyRemote, 502},
		{"another status", 500, whyAnswer, 502},
		{"not git", 200, whyKept, 502},
	} {
		t.Run(c.name, func(t *testing.T) {
			u := newUpstream(t)
			u.repo(t)
			// The remote answers so only at the request refuse names: its
			// method and what it asks of git.
			git := u.srv.Config.Handler
			var refuse atomic.Value
			refuse.Store("")
			front := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				at := r.Method + " " + path.Base(r.URL.Path)
				if r.Method == "GET" {
					at = "GET " + r.URL.Query().Get("service")
				}
				if at != refuse.Load() {
					git.ServeHTTP(w, r)
					return
				}
				if c.status == 0 {
					panic(http.ErrAbortHandler)
				}
				w.Header().Set("Content-Type", "text/plain")
				w.WriteHeader(c.status)
				io.WriteString(w, "REMOTEWORDS "+token)
			}))
			t.Cleanup(front.Close)
			// Set before the box serves: its handler reads it.
			u.srv.URL = front.URL
			b := newBox(t, u)
			dir := t.TempDir()
			clone := filepath.Join(dir, "c")
			run(t, dir, "clone", "-q", b.url(), clone)
			run(t, clone, "checkout", "-q", "-b", "agent/r")
			commit(t, clone, "r.txt", "r\n")

			check := func(what, out string, got Outcome, want, push string) {
				t.Helper()
				if strings.Contains(out, token) || strings.Contains(out, "REMOTEWORDS") {
					t.Fatalf("%s: the box got the remote's words", what)
				}
				if got.Why != want || got.Push != push || !strings.Contains(out, want) {
					t.Errorf("%s: recorded %+v, want %q; the box saw %q", what, got, want, out)
				}
			}

			refuse.Store("GET git-receive-pack")
			out, ok := try(t, clone, "push", "origin", "agent/r")
			want := whyNotSent + ": " + c.want
			if c.status == 200 {
				want = whyNotSent
			}
			if ok {
				t.Error("the refused push worked")
			}
			check("push refs", out, b.last(), want, PushRejected)

			refuse.Store("POST git-receive-pack")
			if c.status == 401 || c.status == 403 {
				out, ok = try(t, clone, "push", "origin", "agent/r")
				if ok {
					t.Error("the refused push worked")
				}
				check("push", out, b.last(), whyUnknown+": "+c.want, PushUnknown)
			}

			refuse.Store("GET git-upload-pack")
			resp, err := http.Get(b.url() + "/info/refs?service=git-upload-pack")
			if err != nil {
				t.Fatal(err)
			}
			body, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			if resp.StatusCode != c.code {
				t.Errorf("the refs list: %d, want %d", resp.StatusCode, c.code)
			}
			check("refs", string(body), b.last(), c.want, "")
		})
	}
}
