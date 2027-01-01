//go:build integration

package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/staysup/agentbus/packages/packagestest"
)

// Two clients edit one saved agent on a real control process (issue #609,
// DESIGN_PRINCIPLES.md #23). Both read it; client A saves a new model from
// its read; client B, still holding its read, saves a new name and gets 412,
// and the agent keeps A's edit. On 59dad10 B's PUT answered 200 and put the
// model back. The version is kept in control's jobs.db, in the
// agent's row: after control restarts, the agent's ETag is the same and B's old one is still
// refused.
func TestXProcAgentEditFromAnOldReadIsRefused(t *testing.T) {
	x := startServer(t)
	send := func(method, path, match string, body any) (int, http.Header, []byte) {
		t.Helper()
		var rd io.Reader
		if body != nil {
			b, _ := json.Marshal(body)
			rd = bytes.NewReader(b)
		}
		req, _ := http.NewRequest(method, x.base+path, rd)
		req.Header.Set("Authorization", "Bearer "+x.tok)
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		if match != "" {
			req.Header.Set("If-Match", match)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("%s %s: %v", method, path, err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, resp.Header, b
	}
	type agent struct {
		ID    string `json:"id"`
		Name  string `json:"name"`
		Model string `json:"model"`
	}
	read := func(path string) (agent, string) {
		t.Helper()
		code, h, b := send("GET", path, "", nil)
		var a agent
		if code != http.StatusOK || json.Unmarshal(b, &a) != nil {
			t.Fatalf("GET %s: %d %s", path, code, b)
		}
		if h.Get("ETag") == "" {
			t.Fatalf("GET %s sent no ETag", path)
		}
		return a, h.Get("ETag")
	}

	code, _, b := send("POST", "/api/v0/agents", "", packagestest.Fields(map[string]any{"name": "Reviewer", "harness": "claude", "access": "subscription", "model": "sonnet", "mode": "direct"}))
	var made agent
	if code != http.StatusCreated || json.Unmarshal(b, &made) != nil || made.ID == "" {
		t.Fatalf("POST /api/v0/agents: %d %s", code, b)
	}
	path := "/api/v0/agents/" + made.ID

	_, tagA := read(path)
	_, tagB := read(path)
	if tagA != tagB {
		t.Fatalf("two reads of one agent: ETags %s and %s", tagA, tagB)
	}
	code, h, b := send("PUT", path, tagA, map[string]any{"name": "Reviewer", "harness": "claude", "access": "subscription", "model": "opus"})
	if code != http.StatusOK || h.Get("ETag") == "" || h.Get("ETag") == tagA {
		t.Fatalf("client A's PUT: %d ETag %q %s, want 200 and a new ETag", code, h.Get("ETag"), b)
	}
	edited := h.Get("ETag")
	code, _, b = send("PUT", path, tagB, map[string]any{"name": "Reviewer two", "harness": "claude", "access": "subscription", "model": "sonnet"})
	if code != http.StatusPreconditionFailed || !strings.Contains(string(b), "the agent changed since the version in If-Match was read") {
		t.Fatalf("client B's PUT from its old read: %d %s, want 412", code, b)
	}
	if a, tag := read(path); a.Model != "opus" || a.Name != "Reviewer" || tag != edited {
		t.Fatalf("after B's refused PUT: %+v ETag %s, want A's edit at %s", a, tag, edited)
	}

	// The version lives in control's database, not its memory.
	x.whileStopped(func() {})
	if a, tag := read(path); a.Model != "opus" || tag != edited {
		t.Fatalf("after control restarted: %+v ETag %s, want A's edit at %s", a, tag, edited)
	}
	if code, _, b := send("DELETE", path, tagB, nil); code != http.StatusPreconditionFailed {
		t.Fatalf("client B's DELETE from its old read after the restart: %d %s, want 412", code, b)
	}
	if code, _, b := send("DELETE", path, edited, nil); code != http.StatusNoContent {
		t.Fatalf("DELETE at the current version: %d %s, want 204", code, b)
	}
}
