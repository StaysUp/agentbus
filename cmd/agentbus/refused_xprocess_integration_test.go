//go:build integration

package main

// A runner of an older release than control, across processes (issue #142):
// control refuses its takes, and the runner process stops and says why. A
// runner in the test's own process would not show the part under test, which
// is what the process prints and how it exits.

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/staysup/agentbus/jobs"
)

// newOlderProxy forwards HTTP to control, with the protocol of each take
// lowered by one on the way: to control the runner behind it is one of an
// older release, and control refuses it in its own words.
func newOlderProxy(t *testing.T, base string) *httptest.Server {
	t.Helper()
	u, err := url.Parse(base)
	if err != nil {
		t.Fatal(err)
	}
	rp := &httputil.ReverseProxy{Rewrite: func(r *httputil.ProxyRequest) { r.SetURL(u) }, FlushInterval: -1}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/runner/take") {
			var b map[string]json.RawMessage
			if json.NewDecoder(r.Body).Decode(&b) == nil {
				b["protocol"] = json.RawMessage(strconv.Itoa(jobs.ProtocolVersion - 1))
				nb, _ := json.Marshal(b)
				r.Body, r.ContentLength = io.NopCloser(bytes.NewReader(nb)), int64(len(nb))
			}
		}
		rp.ServeHTTP(w, r)
	}))
	t.Cleanup(func() { srv.CloseClientConnections(); srv.Close() })
	return srv
}

// The issue's steps: a runner signed in to control (its identity is saved), a
// control that speaks a newer runner protocol, and the runner started. It
// starts, since the check of its identity names no protocol. Its first take is
// refused. The process ends with a failure and control's reason on its own
// output, and the reason is in its log. Before, it ran on and logged only the
// status, every 30 s.
func TestXProcRunnerRefusedByControlStopsAndSaysWhy(t *testing.T) {
	t.Parallel() // its own control, runner and data folders
	x := startServer(t, "claude")
	p := newOlderProxy(t, x.base)
	home := t.TempDir()
	signInRunner(t, x.base, x.tok, home, "old")
	cmd := exec.Command(x.bin, "runner", "-server", p.URL, "-name", "old")
	cmd.Env = append(os.Environ(),
		"AGENTBUS_HOME="+home,
		"PATH="+fakeAgentDir(t)+string(os.PathListSeparator)+os.Getenv("PATH"),
		"AGENTBUS_FAKE_AGENT=1",
		"ANTHROPIC_BASE_URL=",
		"OPENAI_BASE_URL=",
		"CODEX_HOME="+t.TempDir(),
	)
	var out bytes.Buffer
	cmd.Stderr = &out
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		var exit *exec.ExitError
		if !errors.As(err, &exit) || exit.ExitCode() != 1 {
			t.Fatalf("the runner ended with %v, want exit code 1:\n%s", err, out.String())
		}
	case <-time.After(30 * time.Second):
		_ = cmd.Process.Kill()
		<-done
		b, _ := os.ReadFile(filepath.Join(home, "logs", "service.log"))
		t.Fatalf("the runner still ran 30 s after control refused its takes:\n%s\nservice.log:\n%s", out.String(), b)
	}
	const why = "run the same agentbus release on both"
	if s := out.String(); !strings.Contains(s, "stopped: control at "+p.URL+" refused this runner: ") || !strings.Contains(s, why) {
		t.Fatalf("the runner's own output does not give control's reason:\n%s", s)
	}
	b, err := os.ReadFile(filepath.Join(home, "logs", "service.log"))
	if err != nil {
		t.Fatal(err)
	}
	if s := string(b); !strings.Contains(s, "refused a take: ") || !strings.Contains(s, why) || strings.Contains(s, "retrying in") {
		t.Fatalf("the runner's log does not give control's reason, or logs a retry:\n%s", s)
	}
}
