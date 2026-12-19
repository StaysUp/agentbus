//go:build integration

package main

// An OpenCode agent on the local provider (a local model endpoint,
// AGENTBUS_LOCAL_MODEL_URL) under agentbus up: its Chat Completions call
// goes through the service's /p/local path and control's relay, which takes
// the agent's stand-in off and adds no key, and the call is recorded as any
// other. The endpoint is not set by default, and a turn on it then refuses
// before it starts, in fixed words.

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/staysup/agentbus/credentials"
	"github.com/staysup/agentbus/jobs"
	"github.com/staysup/agentbus/store"
)

func TestUpLocalModelNoKeyOnRecordedCalls(t *testing.T) {
	t.Parallel()
	// The endpoint set: the call leaves with no credential of any kind.
	vendor := newChatVendor(t)
	home := t.TempDir()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ownEnv(t).Setenv("ABTEST_FAKE_AGENT", "1")
	ownEnv(t).Setenv("OPENCODE_CONFIG_CONTENT", "")
	svc, err := startT(t, config{listen: "127.0.0.1:0", home: home, upstream: mustURL("http://127.0.0.1:1"),
		chatgpt: mustURL("http://127.0.0.1:1"), localModel: mustURL(vendor.URL), logf: t.Logf,
		lookPath: func(string) (string, error) { return self, nil }, noReplay: true,
		heartbeat: 100 * time.Millisecond, turnWait: time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(svc.stop)
	tok := readToken(t, home)
	code, ag := sendAPI(t, svc, tok, "POST", "/api/v0/agents", map[string]any{"mode": "direct", "name": "OpenCode on a local model",
		"harness": "opencode", "access": "local", "model": "llama3.1"})
	if code != http.StatusCreated {
		t.Fatalf("agent: %d %v", code, ag)
	}
	report, release := filepath.Join(t.TempDir(), "report"), filepath.Join(t.TempDir(), "release")
	ownEnv(t).Setenv("ABTEST_FAKE_OUT", report)
	ownEnv(t).Setenv("ABTEST_FAKE_WAIT", release)
	ownEnv(t).Setenv("ABTEST_FAKE_EXIT", "0")
	code, out, raw := postRun(t, svc, tok, map[string]any{"agent": ag["id"], "folder": t.TempDir(), "prompt": "hi"})
	if code != http.StatusAccepted {
		t.Fatalf("turn: %d %s", code, raw)
	}
	session, turn := out["session"].(string), out["turn"].(string)
	waitFor(t, "the running turn's report", func() bool { _, err := os.Stat(report); return err == nil })
	env := envOf(t, report)
	placeholder := env[providerKeyEnv]
	if !strings.HasPrefix(placeholder, jobs.StandInPrefix) {
		t.Fatalf("the agent's placeholder: %q", placeholder)
	}
	// The run's OpenCode config: a provider of its own at the service's
	// path for it, reading the placeholder's variable, as a keyed provider's
	// is — the stand-in still binds the call to the turn.
	var cfg struct {
		Provider map[string]struct {
			Options struct{ BaseURL, APIKey string }
		}
		Model string
	}
	if err := json.Unmarshal([]byte(env["OPENCODE_CONFIG_CONTENT"]), &cfg); err != nil {
		t.Fatalf("the run's config: %v", err)
	}
	p := cfg.Provider["agentbus_local"]
	if cfg.Model != "agentbus_local/llama3.1" || p.Options.APIKey != "{env:"+providerKeyEnv+"}" ||
		!strings.HasSuffix(p.Options.BaseURL, "/s/"+session+"/t/"+turn+"/p/local/v1") {
		t.Fatalf("the run's config: %s", env["OPENCODE_CONFIG_CONTENT"])
	}
	req, _ := http.NewRequest("POST", p.Options.BaseURL+"/chat/completions",
		strings.NewReader(`{"model":"llama3.1","messages":[{"role":"user","content":"hi"}]}`))
	req.Header.Set("Authorization", "Bearer "+placeholder)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	reply, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("the model call: %d %s", resp.StatusCode, reply)
	}
	os.WriteFile(release, nil, 0o600)
	waitClosed(t, svc.store, session)

	// The endpoint saw the call with no credential: the stand-in went with
	// the relay's strip, and no key took its place.
	if got := vendor.seen(); len(got) != 1 || got[0] != "POST /v1/chat/completions " {
		t.Fatalf("the endpoint saw %v", got)
	}
	// Recorded like any other call of the turn: one model.responded for it,
	// answered 200, with the model's own name on it.
	recs, _ := svc.store.After(0, store.Filter{}, 100000)
	var answered int
	for _, r := range recs {
		var e struct {
			Kind, Session string
			Status        int
			Model         string
			Error         string
		}
		json.Unmarshal(r.Data, &e)
		if e.Kind != "model.responded" || e.Session != session {
			continue
		}
		answered++
		if e.Status != http.StatusOK || e.Error != "" {
			t.Errorf("the recorded call: %d %q", e.Status, e.Error)
		}
		// The record names the model the reply says it is (the fixture's
		// own), which is what a call of any harness records.
		if e.Model != "grok-4.7" {
			t.Errorf("the recorded call names %q", e.Model)
		}
	}
	if answered != 1 {
		t.Fatalf("%d model.responded, want 1", answered)
	}
	// The stand-in never reached the endpoint, and no key was made: nothing
	// of the turn's credential is in the record or a file under the home.
	if strings.Contains(vendorSeen(t, vendor), placeholder) {
		t.Fatal("the endpoint saw the stand-in")
	}
	for _, r := range recs {
		if strings.Contains(string(r.Data), placeholder) {
			t.Fatalf("the record holds the stand-in: %s", r.Data)
		}
	}
}

// With no endpoint set, a turn on a local model's agent refuses before it
// starts, in fixed words, and no call is made.
func TestUpLocalModelRefusedWithoutEndpoint(t *testing.T) {
	t.Parallel()
	vendor := newChatVendor(t)
	home := t.TempDir()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ownEnv(t).Setenv("ABTEST_FAKE_AGENT", "1")
	ownEnv(t).Setenv("OPENCODE_CONFIG_CONTENT", "")
	svc, err := startT(t, config{listen: "127.0.0.1:0", home: home, upstream: mustURL("http://127.0.0.1:1"),
		chatgpt: mustURL("http://127.0.0.1:1"), logf: t.Logf,
		lookPath: func(string) (string, error) { return self, nil }, noReplay: true,
		heartbeat: 100 * time.Millisecond, turnWait: time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(svc.stop)
	tok := readToken(t, home)
	code, ag := sendAPI(t, svc, tok, "POST", "/api/v0/agents", map[string]any{"mode": "direct", "name": "OpenCode on a local model",
		"harness": "opencode", "access": "local", "model": "llama3.1"})
	if code != http.StatusCreated {
		t.Fatalf("agent: %d %v", code, ag)
	}
	code, _, raw := postRun(t, svc, tok, map[string]any{"agent": ag["id"], "folder": t.TempDir(), "prompt": "hi"})
	if code != http.StatusBadRequest || !strings.Contains(raw, credentials.LocalNotSet) {
		t.Fatalf("a turn with no endpoint: %d %s", code, raw)
	}
	if got := vendor.seen(); len(got) != 0 {
		t.Fatalf("the endpoint was called: %v", got)
	}
}

// A local agent may name its model as the .gguf file's absolute path, as
// llama.cpp's server names it: the endpoint lists it, an agent saves on it,
// and the turn's config hands it to OpenCode after its provider's id and a
// slash (the double slash parses: OpenCode splits a model name at its first
// slash; checked live with opencode 2.5.1 against llama.cpp, 2026-12-17).
// Every other access refuses one (agents.Check).
func TestUpLocalModelPathShapedModel(t *testing.T) {
	t.Parallel()
	const pathModel = "/Users/jane/models/qwen2.gguf"
	// The fake endpoint: lists the path-shaped id, answers chat calls.
	vendor := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/v1/models" {
			io.WriteString(w, `{"object":"list","data":[{"id":"`+pathModel+`"}]}`)
			return
		}
		io.WriteString(w, `{"id":"c1","object":"chat.completion","model":"`+pathModel+`",`+
			`"choices":[{"index":0,"message":{"role":"assistant","content":"pong"},"finish_reason":"stop"}],`+
			`"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}}`)
	}))
	t.Cleanup(vendor.Close)
	home := t.TempDir()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ownEnv(t).Setenv("ABTEST_FAKE_AGENT", "1")
	ownEnv(t).Setenv("OPENCODE_CONFIG_CONTENT", "")
	svc, err := startT(t, config{listen: "127.0.0.1:0", home: home, upstream: mustURL("http://127.0.0.1:1"),
		chatgpt: mustURL("http://127.0.0.1:1"), localModel: mustURL(vendor.URL), logf: t.Logf,
		lookPath: func(string) (string, error) { return self, nil }, noReplay: true,
		heartbeat: 100 * time.Millisecond, turnWait: time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(svc.stop)
	tok := readToken(t, home)
	// The endpoint's list keeps the path-shaped id: the local lister's own
	// shape (models.localIDShape), which no other list takes.
	code, out := sendAPI(t, svc, tok, "GET", "/api/v0/harnesses/opencode/models?access=local", nil)
	if code != http.StatusOK {
		t.Fatalf("models list: %d %v", code, out)
	}
	list, _ := out["models"].([]any)
	if len(list) != 1 {
		t.Fatalf("models list: %v", out["models"])
	}
	if m, _ := list[0].(map[string]any); m["id"] != pathModel {
		t.Fatalf("the list dropped the path-shaped id: %v", out["models"])
	}
	// And an agent saves on it (agents.Check takes the local shape).
	code, ag := sendAPI(t, svc, tok, "POST", "/api/v0/agents", map[string]any{"mode": "direct", "name": "OpenCode on a path-shaped model",
		"harness": "opencode", "access": "local", "model": pathModel})
	if code != http.StatusCreated {
		t.Fatalf("agent: %d %v", code, ag)
	}
	// Its turn runs with the path as the model: the run's config hands it to
	// OpenCode whole, after the provider's id and a slash.
	report, release := filepath.Join(t.TempDir(), "report"), filepath.Join(t.TempDir(), "release")
	ownEnv(t).Setenv("ABTEST_FAKE_OUT", report)
	ownEnv(t).Setenv("ABTEST_FAKE_WAIT", release)
	ownEnv(t).Setenv("ABTEST_FAKE_EXIT", "0")
	code, out, raw := postRun(t, svc, tok, map[string]any{"agent": ag["id"], "folder": t.TempDir(), "prompt": "hi"})
	if code != http.StatusAccepted {
		t.Fatalf("turn: %d %s", code, raw)
	}
	session := out["session"].(string)
	waitFor(t, "the running turn's report", func() bool { _, err := os.Stat(report); return err == nil })
	env := envOf(t, report)
	var cfg struct {
		Provider map[string]struct {
			Models map[string]any
		}
		Model string
	}
	if err := json.Unmarshal([]byte(env["OPENCODE_CONFIG_CONTENT"]), &cfg); err != nil {
		t.Fatalf("the run's config: %v", err)
	}
	if cfg.Model != "agentbus_local/"+pathModel {
		t.Fatalf("the run's model: %q", cfg.Model)
	}
	if _, ok := cfg.Provider["agentbus_local"].Models[pathModel]; !ok {
		t.Fatalf("the run's config: %s", env["OPENCODE_CONFIG_CONTENT"])
	}
	os.WriteFile(release, nil, 0o600)
	waitClosed(t, svc.store, session)
}

// vendorSeen is what the endpoint saw, each call on its line.
func vendorSeen(t *testing.T, v *chatVendor) string {
	t.Helper()
	return strings.Join(v.seen(), "\n")
}

// Separate-runner test (AGENTS.md "Test across processes"): control holds
// AGENTBUS_LOCAL_MODEL_URL while the runner process does not; the runner's
// OpenCode turn relays through control to the local endpoint with no
// Authorization header, and the call is recorded.
func TestRunnerLocalModelNoKeyOnRecordedCalls(t *testing.T) {
	t.Parallel()
	vendor := newChatVendor(t)
	folder := t.TempDir()
	x := startServerEnv(t, []string{"AGENTBUS_LOCAL_MODEL_URL=" + vendor.URL}, "opencode")
	code, raw := x.post("/api/v0/agents", map[string]any{
		"mode": "direct", "name": "Local OpenCode on runner",
		"harness": "opencode", "access": "local", "model": "llama3.1",
	})
	var ag struct {
		ID string `json:"id"`
	}
	if code != http.StatusCreated || json.Unmarshal(raw, &ag) != nil || ag.ID == "" {
		t.Fatalf("create agent: %d %s", code, raw)
	}
	x.setAgentEnv("ABTEST_FAKE_OPENCODE_BODY=" + freshOpencodeBody("hi"))
	x.addRunner("far", folder)
	x.waitFolders(1)
	var f xFolder
	for _, c := range x.folders() {
		if c.Name == filepath.Base(folder) {
			f = c
		}
	}
	code, raw = x.post("/api/v0/workspaces", map[string]any{"machine": f.Machine, "folder_ref": f.Ref, "mode": "direct"})
	var ws struct {
		Workspace string `json:"workspace"`
	}
	if code != http.StatusCreated || json.Unmarshal(raw, &ws) != nil {
		t.Fatalf("workspace: %d %s", code, raw)
	}
	code, raw = x.post("/api/v0/sessions", map[string]any{"workspace": ws.Workspace})
	var sess struct {
		Session string `json:"session"`
	}
	if code != http.StatusCreated || json.Unmarshal(raw, &sess) != nil {
		t.Fatalf("session: %d %s", code, raw)
	}
	code, raw = x.post("/api/v0/turns", map[string]any{"session": sess.Session, "agent": ag.ID, "prompt": "hi"})
	var started struct {
		Turn string `json:"turn"`
	}
	if code != http.StatusAccepted || json.Unmarshal(raw, &started) != nil || started.Turn == "" {
		t.Fatalf("start turn: %d %s", code, raw)
	}
	waitFor(t, "runner local-model turn to end", func() bool {
		c, b := x.get("/api/v0/turns/" + started.Turn)
		if c != http.StatusOK {
			return false
		}
		var tv struct {
			Turn struct {
				State string `json:"state"`
			} `json:"turn"`
		}
		_ = json.Unmarshal(b, &tv)
		return tv.Turn.State == "completed" || tv.Turn.State == "failed"
	})
	seen := vendor.seen()
	if len(seen) != 1 || seen[0] != "POST /v1/chat/completions " {
		t.Fatalf("vendor saw %q, want single keyless POST /v1/chat/completions", seen)
	}
	code, raw = x.get("/api/v0/turns/" + started.Turn + "/calls")
	if code != http.StatusOK {
		t.Fatalf("turn calls: %d %s", code, raw)
	}
	var calls struct {
		Calls []struct {
			Path string `json:"path"`
		} `json:"calls"`
	}
	if err := json.Unmarshal(raw, &calls); err != nil || len(calls.Calls) == 0 {
		t.Fatalf("expected recorded calls, got %s (%v)", raw, err)
	}
}
