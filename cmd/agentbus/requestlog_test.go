package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/staysup/agentbus/adapter/anthropic"
	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/gateway"
	"github.com/staysup/agentbus/logfile"
)

// A model call the agent left is logged as one it left, with no vendor
// status (#1036): it read as a failing vendor when it was logged 502.
func TestRequestLogSaysTheAgentLeft(t *testing.T) {
	path := filepath.Join(t.TempDir(), "service.log")
	l, err := logfile.Open(path, 1<<20, time.Now)
	if err != nil {
		t.Fatal(err)
	}
	h := logRequests(l, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(gateway.StatusAgentLeft)
	}))
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("POST", "/s/s1/t/t_1/v1/messages", nil))
	l.Close()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := string(b); !strings.Contains(got, "status=499") || !strings.Contains(got, gateway.AgentClosed) || strings.Contains(got, "status=502") {
		t.Fatalf("the log line does not say the agent left: %s", got)
	}
}

// A model call the gateway sent on has its prepare_ms in its request line
// (#1033), beside the whole duration; a request the gateway sends on no
// model call of, such as the API's, has none.
func TestRequestLogSaysHowLongACallWasPrepared(t *testing.T) {
	path := filepath.Join(t.TempDir(), "service.log")
	l, err := logfile.Open(path, 1<<20, time.Now)
	if err != nil {
		t.Fatal(err)
	}
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"model":"m","content":[{"type":"text","text":"ok"}],"stop_reason":"end_turn","usage":{}}`)
	}))
	t.Cleanup(up.Close)
	g := gateway.New(mustURL(up.URL), anthropic.Adapter{}, &event.Memory{})
	t.Cleanup(g.Close)
	h := logRequests(l, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/") {
			w.WriteHeader(http.StatusOK)
			return
		}
		g.ServeHTTP(w, r)
	}))
	body := `{"model":"m","tools":[{"name":"Bash"}],"messages":[{"role":"user","content":"hi"}]}`
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("POST", "/s/s1/t/t_1/v1/messages", strings.NewReader(body)))
	g.Settle("s1", "t_1", time.Minute)
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", "/api/v0/turns", nil))
	l.Close()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	if len(lines) != 2 || !regexp.MustCompile(`path=/v1/messages status=200 duration=\S+ prepare_ms=\d+$`).MatchString(lines[0]) || strings.Contains(lines[1], "prepare_ms") {
		t.Fatalf("the request lines: %q, want prepare_ms on the model call's only", lines)
	}
}
