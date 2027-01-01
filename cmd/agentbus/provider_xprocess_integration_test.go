//go:build integration

package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// A server and a runner in separate OS processes use the control server's
// Ollama endpoint. The runner is deliberately given a different, unusable
// AGENTBUS_OLLAMA_URL: only control owns that setting, and model calls must
// reach the configured Ollama server through control's relay.
func TestXProcOllamaProviderUsesControlEndpoint(t *testing.T) {
	t.Parallel()
	const model = "llama3.1:8b"
	var mu sync.Mutex
	var calls []string
	record := func(s string) {
		mu.Lock()
		calls = append(calls, s)
		mu.Unlock()
	}
	ollama := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" || r.Header.Get("X-Api-Key") != "" || r.Header.Get("X-Goog-Api-Key") != "" {
			t.Errorf("Ollama received a credential on %s %s: %v", r.Method, r.URL.Path, r.Header)
		}
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/tags":
			record("GET /api/tags")
			io.WriteString(w, `{"models":[{"name":"`+model+`"}]}`)
		case r.Method == http.MethodPost && r.URL.Path == "/api/show":
			var body struct {
				Model string `json:"model"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Errorf("decode Ollama /api/show: %v", err)
				http.Error(w, "bad request", http.StatusBadRequest)
				return
			}
			record("POST /api/show " + body.Model)
			if body.Model != model {
				http.NotFound(w, r)
				return
			}
			io.WriteString(w, `{"capabilities":["completion","tools"]}`)
		case r.Method == http.MethodPost && r.URL.Path == "/v1/chat/completions":
			var body struct {
				Model string `json:"model"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Errorf("decode Ollama chat completion: %v", err)
				http.Error(w, "bad request", http.StatusBadRequest)
				return
			}
			record("POST /v1/chat/completions " + body.Model)
			if body.Model != model {
				http.NotFound(w, r)
				return
			}
			io.WriteString(w, `{"id":"chatcmpl-local","object":"chat.completion","model":"`+model+`","choices":[{"index":0,"message":{"role":"assistant","content":"hello from local Ollama"},"finish_reason":"stop"}],"usage":{"prompt_tokens":3,"completion_tokens":4,"total_tokens":7}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer ollama.Close()

	// This environment belongs to control, not the test process or runner.
	x := startServerEnv(t, []string{"AGENTBUS_OLLAMA_URL=" + ollama.URL}, "opencode")
	folder := t.TempDir()
	// If the runner tries to configure or call its own Ollama endpoint, it
	// fails. All provider discovery and model calls must go through control.
	x.setAgentEnv(
		"AGENTBUS_OLLAMA_URL=http://127.0.0.1:1",
		`ABTEST_FAKE_OPENCODE_BODY={"model":"`+model+`","messages":[{"role":"user","content":"hello"}]}`,
	)
	x.addRunner("far", folder)
	fs := x.folders()
	if len(fs) != 1 {
		t.Fatalf("control's folders: %+v", fs)
	}

	code, raw := x.get("/api/v0/harnesses/opencode/models?access=ollama")
	if code != http.StatusOK {
		t.Fatalf("list installed Ollama models: %d %s", code, raw)
	}
	var list struct {
		Models []struct {
			ID string `json:"id"`
		} `json:"models"`
		Source string `json:"source"`
	}
	if err := json.Unmarshal(raw, &list); err != nil || list.Source != "provider" || len(list.Models) != 1 || list.Models[0].ID != model {
		t.Fatalf("Ollama model list: %v %s", err, raw)
	}

	code, raw = x.post("/api/v0/agents", map[string]any{
		"from": map[string]any{"package": "opencode"},
		"name": "OpenCode on remote Ollama", "access": "ollama", "model": list.Models[0].ID, "mode": "direct",
	})
	if code != http.StatusCreated {
		t.Fatalf("create Ollama agent: %d %s", code, raw)
	}
	var agent struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(raw, &agent); err != nil || agent.ID == "" {
		t.Fatalf("created Ollama agent: %v %s", err, raw)
	}

	code, workspaceRaw := x.postWorkspace(map[string]any{
		"folder_ref": fs[0].Ref, "machine": fs[0].Machine, "mode": "direct",
	})
	if code/100 != 2 {
		t.Fatalf("create remote workspace: %d %s", code, workspaceRaw)
	}
	var workspace struct {
		Workspace string `json:"workspace"`
	}
	if err := json.Unmarshal(workspaceRaw, &workspace); err != nil || workspace.Workspace == "" {
		t.Fatalf("decode remote workspace: %v %s", err, workspaceRaw)
	}
	code, sessionRaw := x.post("/api/v0/sessions", map[string]any{"workspace": workspace.Workspace})
	if code/100 != 2 {
		t.Fatalf("create remote session: %d %s", code, sessionRaw)
	}
	var session struct {
		Session string `json:"session"`
	}
	if err := json.Unmarshal(sessionRaw, &session); err != nil || session.Session == "" {
		t.Fatalf("decode remote session: %v %s", err, sessionRaw)
	}
	code, turnRaw := x.post("/api/v0/turns", map[string]any{
		"session": session.Session, "agent": agent.ID, "prompt": "hello",
	})
	var turn turnStart
	if err := json.Unmarshal(turnRaw, &turn); err != nil || code/100 != 2 || turn.Session == "" {
		t.Fatalf("start remote Ollama turn: %d %v %s", code, err, turnRaw)
	}
	waitFor(t, "the remote runner's Ollama turn in control's record", func() bool {
		return hasKind(x.recordKinds(turn.Session), "run.ended")
	})
	kinds := x.recordKinds(turn.Session)
	for _, want := range []string{"turn.started", "model.requested", "model.responded", "run.ended"} {
		if !hasKind(kinds, want) {
			t.Fatalf("control's record lacks %s: %v", want, kinds)
		}
	}

	mu.Lock()
	got := append([]string(nil), calls...)
	mu.Unlock()
	want := []string{"GET /api/tags", "POST /api/show " + model, "POST /v1/chat/completions " + model}
	if len(got) != len(want) {
		t.Fatalf("Ollama requests = %v, want %v", got, want)
	}
	for _, request := range want {
		if !strings.Contains(strings.Join(got, "\n"), request) {
			t.Fatalf("Ollama requests = %v, missing %q", got, request)
		}
	}
	if got := strings.Join(got, "\n"); strings.Contains(got, "Bearer ") {
		t.Fatalf("the runner's stand-in reached Ollama: %s", got)
	}
}
