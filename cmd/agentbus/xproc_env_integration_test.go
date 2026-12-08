//go:build integration

package main

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"testing"
)

// A runner's own secrets never reach its agents. A runner runs a key turn in
// a home of its own, and such a turn keeps only the variables every program
// needs, those AgentBus set for it, and those named in -pass-env. (A plan
// turn runs in the runner's real home, on its tool's own login there, since
// 0.6.11.) The secrets here are dummies in the runner process's
// environment. (2026-11-24: a runner's GH_TOKEN and AWS keys reached every
// agent it ran.)
func TestXProcRunnerKeepsItsSecrets(t *testing.T) {
	folder := t.TempDir()
	secrets := map[string]string{
		"GH_TOKEN":              "dummy-gh-token",
		"GITHUB_TOKEN":          "dummy-github-token",
		"AWS_SECRET_ACCESS_KEY": "dummy-aws-secret",
		"OPENAI_API_KEY":        "dummy-openai-key",
	}
	for k, v := range secrets {
		t.Setenv(k, v)
	}
	t.Setenv("LANG", "C.UTF-8")
	report := filepath.Join(t.TempDir(), "report.json")
	t.Setenv("AB_TEST_OR_KEY", "test-key-value-env")
	x := startServer(t, "claude")
	code, raw := x.post("/api/v0/agents", map[string]any{"name": "OR", "harness": "claude",
		"access": "openrouter", "model": "anthropic/claude-haiku-5-5", "key_env": "AB_TEST_OR_KEY"})
	var ag struct {
		ID string `json:"id"`
	}
	if code != http.StatusCreated || json.Unmarshal(raw, &ag) != nil || ag.ID == "" {
		t.Fatalf("create the OpenRouter agent: %d %s", code, raw)
	}
	x.setAgentEnv("ABTEST_FAKE_OUT="+report, "ABTEST_TOOL_HOME=/opt/tool")
	x.addRunner("far", folder)

	fs := x.folders()
	var st turnStart
	code, st = x.startTurnX(map[string]any{"agent": ag.ID, "folder_ref": fs[0].Ref,
		"machine": fs[0].Machine, "prompt": "hello", "isolate": true})
	if code/100 != 2 || st.Session == "" {
		t.Fatalf("POST /api/v0/turns: %d %+v", code, st)
	}
	waitFor(t, "the agent's report", func() bool {
		_, err := os.Stat(report)
		return err == nil
	})
	env := envOf(t, report)
	// The OpenRouter key's variable holds control's stand-in, never the key.
	if env["AB_TEST_OR_KEY"] == "test-key-value-env" {
		t.Errorf("the agent got the runner's OpenRouter key")
	}
	for k := range secrets {
		if v, ok := env[k]; ok {
			t.Errorf("the agent got the runner's %s=%q", k, v)
		}
	}
	// What every program needs, what -pass-env named, and the turn's own.
	if env["LANG"] != "C.UTF-8" || env["PATH"] == "" {
		t.Errorf("the agent lost the base variables: LANG=%q PATH=%q", env["LANG"], env["PATH"])
	}
	// The test's runners name every ABTEST_ variable in -pass-env
	// (withPassEnv).
	if env["ABTEST_TOOL_HOME"] != "/opt/tool" {
		t.Errorf("-pass-env did not keep ABTEST_TOOL_HOME: %q", env["ABTEST_TOOL_HOME"])
	}
	if env["AGENTBUS_TOKEN"] == "" || env["CLAUDE_CONFIG_DIR"] == "" {
		t.Errorf("the agent lost the turn's own variables: %v", env)
	}
}
