//go:build integration

package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// A session AgentBus created whose first turn is a person's "!" line, across
// processes, control and a separate runner: once the line has ended, the
// session's row says resumable, and its next turn on an agent starts and is
// shown the line. A shell turn gives no vendor resume id, and resumable once
// waited for one, so every session started with "!" was stuck (0.6.10, session
// 595e01f2431dfaa9).
func TestXProcSessionStartedWithALineTakesTheNextTurn(t *testing.T) {
	t.Setenv("AB_TEST_OR_KEY", "test-key-value-resumable")
	folder := t.TempDir()
	var mu sync.Mutex
	var bodies []string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		bodies = append(bodies, string(b))
		mu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, opencodeStreamedReply)
	}))
	t.Cleanup(upstream.Close)
	x := startServerEnv(t, []string{"AGENTBUS_TEST_OPENROUTER_UPSTREAM=" + upstream.URL})
	code, raw := x.post("/api/v0/agents", map[string]any{"name": "GLM", "harness": "opencode",
		"access": "openrouter", "model": "z-ai/glm-5.3-flash", "key_env": "AB_TEST_OR_KEY"})
	var ag struct {
		ID string `json:"id"`
	}
	if code != http.StatusCreated || json.Unmarshal(raw, &ag) != nil || ag.ID == "" {
		t.Fatalf("create the opencode agent: %d %s", code, raw)
	}
	x.setAgentEnv("AGENTBUS_FAKE_OPENCODE_BODY=" + freshOpencodeBody("@PROMPT@"))
	x.addRunner("far", folder)
	x.waitFolders(1)
	var f xFolder
	for _, c := range x.folders() {
		if c.Name == filepath.Base(folder) {
			f = c
		}
	}
	code, raw = x.post("/api/v0/workspaces", map[string]any{"machine": f.Machine, "folder_ref": f.Ref, "sandbox": true})
	var w struct {
		Workspace string `json:"workspace"`
	}
	if code != http.StatusCreated || json.Unmarshal(raw, &w) != nil {
		t.Fatalf("workspace: %d %s", code, raw)
	}
	code, raw = x.post("/api/v0/sessions", map[string]any{"workspace": w.Workspace})
	var s struct {
		Session string `json:"session"`
	}
	if code != http.StatusCreated || json.Unmarshal(raw, &s) != nil {
		t.Fatalf("session: %d %s", code, raw)
	}
	sess := s.Session
	ended := func(id string) string {
		t.Helper()
		var v struct {
			Turn struct {
				State string `json:"state"`
			} `json:"turn"`
		}
		// A Copy turn waits for the runner's first wall probe.
		waitForN(t, "turn "+id+" to end", 30*time.Second, func() bool {
			code, raw := x.get("/api/v0/turns/" + id)
			v.Turn.State = ""
			return code == 200 && json.Unmarshal(raw, &v) == nil &&
				(v.Turn.State == "finished" || v.Turn.State == "failed" || v.Turn.State == "stopped")
		})
		return v.Turn.State
	}
	row := func() (resumable, open bool) {
		t.Helper()
		code, raw := x.get("/api/v0/sessions/" + sess)
		var v struct {
			Session struct {
				Resumable bool `json:"resumable"`
				Open      bool `json:"open"`
			} `json:"session"`
		}
		if code != 200 || json.Unmarshal(raw, &v) != nil {
			t.Fatalf("GET the session: %d %s", code, raw)
		}
		return v.Session.Resumable, v.Session.Open
	}
	// A session made and not yet run already takes its first turn.
	if r, _ := row(); !r {
		t.Error("a new session is not resumable")
	}
	code, bang := x.startTurnX(map[string]any{"session": sess, "agent": "shell", "prompt": "echo line-ran-first"})
	if code != http.StatusAccepted {
		t.Fatalf("the line: %d %+v", code, bang)
	}
	if st := ended(bang.Turn); st != "finished" {
		t.Fatalf("the line's turn: %s", st)
	}
	// The run's end is on the record; the row folds it in.
	waitForN(t, "the session to close its run", 10*time.Second, func() bool {
		_, open := row()
		return !open
	})
	if r, _ := row(); !r {
		t.Fatal("after its first turn, a shell line, the session is not resumable")
	}
	code, next := x.startTurnX(map[string]any{"session": sess, "agent": ag.ID, "prompt": "what ran?"})
	if code != http.StatusAccepted {
		t.Fatalf("the agent's turn after the line: %d %+v", code, next)
	}
	if st := ended(next.Turn); st != "finished" {
		t.Fatalf("the agent's turn after the line: %s", st)
	}
	mu.Lock()
	defer mu.Unlock()
	var carried string
	for _, b := range bodies {
		if strings.Contains(b, "what ran?") {
			carried = b
		}
	}
	if !strings.Contains(carried, "echo line-ran-first") || !strings.Contains(carried, "exit code: 0") {
		t.Fatalf("the agent's request after the line lacks it: %s", carried)
	}
}
