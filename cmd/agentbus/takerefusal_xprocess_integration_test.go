//go:build integration

package main

// A take control refuses reaches the runner's log with control's own reason,
// across processes: control and a separate runner process, the runner asking
// for its take as a runner of another protocol does (#142). Before the
// change the runner threw control's reply away and the line carried the
// status and the wait alone.

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"strconv"
	"testing"

	"github.com/staysup/agentbus/jobs"
)

// olderTakeProxy forwards HTTP to control, asking each take with the protocol
// of an older release. A build of another protocol cannot be had here, and
// control refuses a take by the protocol in its body alone, so the proxy
// stands where the older runner would.
type olderTakeProxy struct {
	srv      *httptest.Server
	protocol int // what each take asks as
}

func newOlderTakeProxy(t *testing.T, base string, protocol int) *olderTakeProxy {
	t.Helper()
	u, err := url.Parse(base)
	if err != nil {
		t.Fatal(err)
	}
	rp := &httputil.ReverseProxy{Rewrite: func(r *httputil.ProxyRequest) { r.SetURL(u) }, FlushInterval: -1}
	p := &olderTakeProxy{protocol: protocol}
	p.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v0/runner/take" {
			b, _ := io.ReadAll(r.Body)
			var body map[string]any
			if json.Unmarshal(b, &body) == nil {
				body["protocol"] = p.protocol
				if out, err := json.Marshal(body); err == nil {
					b = out
				}
			}
			r.Body = io.NopCloser(bytes.NewReader(b))
			r.ContentLength = int64(len(b))
		}
		rp.ServeHTTP(w, r)
	}))
	t.Cleanup(p.srv.Close)
	return p
}

func (p *olderTakeProxy) url() string { return p.srv.URL }

// The runner's log holds control's reason for the refused take, so the person
// reading it reads that both sides must run the same release, and the runner
// stays online: only its takes are refused, not its heartbeats.
func TestXProcTakeRefusalReasonReachesTheRunnerLog(t *testing.T) {
	t.Parallel()
	x := startServer(t)
	p := newOlderTakeProxy(t, x.base, jobs.MinProtocol-1)
	x.addRunnerVia(p.url(), "older")
	why := "this runner speaks another runner protocol than control (" + strconv.Itoa(jobs.ProtocolVersion) + "): run the same agentbus release on both"
	waitLog(t, stateOf(x.runnerHomes["older"]), "answered 400 to a take: "+why+"; retrying in ")
	if r, ok := x.runnerNamed("older"); !ok || !r.Online {
		t.Fatalf("the refused runner on GET /api/v0/runners: %+v, listed %v", r, ok)
	}
}
