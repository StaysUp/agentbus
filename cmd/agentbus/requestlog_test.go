package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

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
