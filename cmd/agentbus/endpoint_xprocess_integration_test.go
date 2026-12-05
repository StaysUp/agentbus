//go:build integration

package main

// agentbus up started from an environment that sets ANTHROPIC_BASE_URL, as
// the Claude desktop app and Cursor do (#208), across real processes: up is
// the built binary, its built-in runner the process up starts, the agent the
// fake one. Before 0.6.10 every Claude turn was refused on turn one.

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestUpWithAnthropicBaseURLRunsClaude(t *testing.T) {
	t.Parallel() // its own up, runner and data folder
	bin := agentbusBinary(t)
	home := t.TempDir()
	v, vendorURL := newVendor(t)
	// The endpoint the service's environment names: it must get nothing.
	var elsewhere atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		elsewhere.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	t.Cleanup(other.Close)
	scratch := t.TempDir()
	callOut := filepath.Join(scratch, "call")
	report := filepath.Join(scratch, "report")
	env := append(os.Environ(),
		"AGENTBUS_HOME="+home,
		"AGENTBUS_FAKE_AUTH_EXIT=0", "CLAUDE_CODE_OAUTH_TOKEN="+fakeSubscription,
		"PATH="+fakeAgentDir(t, "claude")+string(os.PathListSeparator)+os.Getenv("PATH"),
		"AGENTBUS_FAKE_AGENT=1",
		"ANTHROPIC_BASE_URL="+other.URL,
		// The key for that endpoint, which must not travel to the vendor.
		"ANTHROPIC_AUTH_TOKEN=key-for-the-gateway", "ANTHROPIC_API_KEY=key-for-the-gateway",
		"AGENTBUS_TEST_UPSTREAM="+vendorURL,
		"AGENTBUS_FAKE_STDOUT=done",
		"AGENTBUS_FAKE_CALL_AFTER="+freshClaudeBody("hello"),
		"AGENTBUS_FAKE_CALL_OUT="+callOut,
		"AGENTBUS_FAKE_OUT="+report,
	)
	addr := freeAddr(t)
	// Cleanups run last first: up stops (startUp's), then its runner leaves.
	t.Cleanup(func() { waitRunnerGone(t, home) })
	startUp(t, bin, "up", addr, env)
	x := &xproc{t: t, bin: bin, serverHome: home, base: "http://" + addr, tok: readToken(t, home)}
	t.Cleanup(func() {
		if t.Failed() {
			for _, f := range []string{"service.log", "runner.log", "runner.out"} {
				b, _ := os.ReadFile(filepath.Join(home, "logs", f))
				t.Logf("%s:\n%s", f, b)
			}
		}
	})

	code, st := x.startTurnX(map[string]any{"agent": "claude", "folder": t.TempDir(), "prompt": "hello", "isolate": false})
	if code/100 != 2 || st.Turn == "" {
		t.Fatalf("start: %d %+v", code, st)
	}
	var state, why string
	waitForN(t, "the turn ends", 60*time.Second, func() bool {
		state, why = x.turnOf(st.Turn)
		return state != "running" && state != "queued" && state != ""
	})
	if state != "finished" {
		t.Fatalf("the turn ended %s (%s), want finished", state, why)
	}
	if b, _ := os.ReadFile(callOut); string(b) != "200" {
		t.Fatalf("the agent's model call got %q, want 200", b)
	}
	if !hasKind(x.recordKinds(st.Session), "model.responded") {
		t.Fatal("control's record of the session has no model call: it did not go through the gateway")
	}
	v.mu.Lock()
	bodies := append([]string(nil), v.bodies...)
	v.mu.Unlock()
	reached := false
	for _, b := range bodies {
		reached = reached || strings.Contains(b, `"text":"hello"`)
	}
	if !reached {
		t.Fatal("the turn's model call never reached the vendor")
	}
	if n := elsewhere.Load(); n != 0 {
		t.Fatalf("the endpoint in up's environment got %d calls, want 0", n)
	}
	// The agent never saw the service's value, nor the key for it.
	b, err := os.ReadFile(report)
	if err != nil {
		t.Fatal(err)
	}
	var rep fakeReport
	if err := json.Unmarshal(b, &rep); err != nil {
		t.Fatal(err)
	}
	for _, kv := range rep.Env {
		if strings.HasPrefix(kv, "ANTHROPIC_BASE_URL=") || strings.Contains(kv, "key-for-the-gateway") {
			t.Fatalf("the agent got %s from up's environment", kv)
		}
	}
}
