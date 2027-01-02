package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/staysup/agentbus/adapter/anthropic"
	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/gateway"
	"github.com/staysup/agentbus/logfile"
)

// A vendor's reply can have interim ones (1xx) before it, which the gateway
// passes on as they come. The request's line has the status of the reply
// itself, so a vendor's refusal is still in the log.
func TestRequestLogHasTheReplysStatusAfterAnInterimOne(t *testing.T) {
	vendor := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusEarlyHints)
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer vendor.Close()
	g := gateway.New(mustURL(vendor.URL), anthropic.Adapter{}, &event.Memory{})
	defer g.Close()
	path := filepath.Join(t.TempDir(), "service.log")
	l, err := logfile.Open(path, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	srv := httptest.NewServer(logRequests(l, g))
	resp, err := http.Post(srv.URL+"/v1/messages", "application/json", strings.NewReader(`{"model":"claude-x","messages":[{"role":"user","content":"hi"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	srv.Close() // waits for the handler, which writes the line last
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("the caller got %d", resp.StatusCode)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), "request method=POST path=/v1/messages status=503 ") {
		t.Fatalf("the line does not have the reply's status: %s", b)
	}
}

// 101 is a 1xx that ends the reply (net/http), so it is the status.
func TestStatusRecorderKeepsTheReplysOwnStatus(t *testing.T) {
	for _, c := range []struct {
		name string
		sent []int
		body string
		want int
	}{
		{"interim, then an error", []int{102, 103, 529}, "", 529},
		{"interim, then a body alone", []int{103}, "ok", 200},
		{"switching protocols", []int{101}, "", 101},
		{"the first final one stays", []int{404, 200}, "", 404},
	} {
		r := &statusRecorder{ResponseWriter: httptest.NewRecorder()}
		for _, code := range c.sent {
			r.WriteHeader(code)
		}
		if c.body != "" {
			_, _ = r.Write([]byte(c.body))
		}
		if r.status != c.want {
			t.Errorf("%s: status %d, want %d", c.name, r.status, c.want)
		}
	}
}
