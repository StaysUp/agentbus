//go:build integration

package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// A turn's token across processes (#150): control and a separate runner,
// which reaches control through a proxy that holds the attempt's finish, as
// a large upload does. The test calls control's API with the agent's token
// once the agent exits, as a process it left behind would. The runner's live
// forward brings run.ended to control first, so the token gets 401 before
// the finish arrives. Before the fix it worked until the finish.

const finishHold = 6 * time.Second

// finishHoldProxy passes every call on to control, an attempt's finish after
// finishHold.
type finishHoldProxy struct {
	srv       *httptest.Server
	mu        sync.Mutex
	forwarded time.Time // when the first finish went on to control
}

func newFinishHoldProxy(t *testing.T, base string) *finishHoldProxy {
	t.Helper()
	u, err := url.Parse(base)
	if err != nil {
		t.Fatal(err)
	}
	p := &finishHoldProxy{}
	rp := &httputil.ReverseProxy{Rewrite: func(r *httputil.ProxyRequest) { r.SetURL(u) }, FlushInterval: -1}
	p.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/api/v0/runner/attempts/") && strings.HasSuffix(r.URL.Path, "/finish") {
			select {
			case <-time.After(finishHold):
			case <-r.Context().Done():
				return
			}
			p.mu.Lock()
			if p.forwarded.IsZero() {
				p.forwarded = time.Now()
			}
			p.mu.Unlock()
		}
		rp.ServeHTTP(w, r)
	}))
	t.Cleanup(func() { p.srv.CloseClientConnections(); p.srv.Close() })
	return p
}

func (p *finishHoldProxy) finishAt() time.Time {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.forwarded
}

func TestXProcTurnTokenEndsWhenChildExits(t *testing.T) {
	folder := t.TempDir()
	x := startServer(t, "claude")
	p := newFinishHoldProxy(t, x.base)
	report := filepath.Join(t.TempDir(), "report")
	release := filepath.Join(t.TempDir(), "go")
	x.setAgentEnv("AGENTBUS_FAKE_OUT="+report, "AGENTBUS_FAKE_WAIT="+release, "AGENTBUS_FAKE_WAIT_S=120",
		"AGENTBUS_FAKE_STDOUT=done", "AGENTBUS_FAKE_WRITE=made.txt=hello")
	x.addRunnerVia(p.srv.URL, "far", folder)
	fs := x.folders()
	code, st := x.startTurnX(map[string]any{"agent": "claude", "folder_ref": fs[0].Ref, "machine": fs[0].Machine,
		"prompt": "hello", "isolate": true})
	if code/100 != 2 || st.Turn == "" {
		t.Fatalf("start: %d %+v", code, st)
	}
	waitForN(t, "the agent's report", 60*time.Second, func() bool { _, err := os.Stat(report); return err == nil })
	b, err := os.ReadFile(report)
	if err != nil {
		t.Fatal(err)
	}
	var rep fakeReport
	if err := json.Unmarshal(b, &rep); err != nil {
		t.Fatal(err)
	}
	tok := ""
	for _, kv := range rep.Env {
		if v, ok := strings.CutPrefix(kv, "AGENTBUS_TOKEN="); ok {
			tok = v
		}
	}
	if !strings.HasPrefix(tok, "abr_") {
		t.Fatalf("no control-minted turn token in the agent's environment: %q", tok)
	}
	call := func() int {
		req, _ := http.NewRequest("GET", x.base+"/api/v0/sessions/"+st.Session+"/events", nil)
		req.Header.Set("Authorization", "Bearer "+tok)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			return 0
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	if c := call(); c != http.StatusOK {
		t.Fatalf("the running turn's token: %d, want 200", c)
	}
	// The agent exits now; the left-behind caller is this test.
	if err := os.WriteFile(release, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	t0 := time.Now()
	var refused time.Time
	for deadline := t0.Add(30 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if c := call(); c == http.StatusUnauthorized {
			refused = time.Now()
			break
		}
	}
	waitForN(t, "the finish reaches control", 60*time.Second, func() bool { return !p.finishAt().IsZero() })
	fin := p.finishAt()
	if refused.IsZero() {
		t.Fatal("the turn token was never refused")
	}
	if !refused.Before(fin) {
		t.Fatalf("the turn token kept working until the attempt finished: refused +%s, finish +%s",
			refused.Sub(t0).Round(time.Millisecond), fin.Sub(t0).Round(time.Millisecond))
	}
}
