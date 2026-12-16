//go:build integration

package main

// The models agy takes on a Gemini API key, from agy's own listing run on
// control with a placeholder key. Control runs no CLI for a plan's models
// since 0.6.11: codex app-server and agy models on a stored login are gone.

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/staysup/agentbus/proctest"
	"github.com/staysup/agentbus/testwait"
)

// fakeAgyModels is agy models as agy 1.5.9 printed it on 2026-11-14 with the
// gemini provider and a placeholder key: "Fetching available models..." to
// stderr and one "slug<TAB>label" a line to stdout, and nothing on stdout
// without GEMINI_API_KEY. What it saw goes to ABTEST_FAKE_AGY_MODELS as
// JSON.
//
// With ABTEST_FAKE_AGY_LEFT, a FIFO the test holds open, it first starts a
// helper that keeps its output open and outlives it: cat on that FIFO, in a
// session of its own, where a signal to agy's process group does not reach
// it. With ABTEST_FAKE_AGY_STAY=1 it then prints nothing and stays until it
// is stopped.
func fakeAgyModels() {
	entries, _ := os.ReadDir(os.Getenv("HOME"))
	var helper *exec.Cmd
	left := 0
	if hold := os.Getenv("ABTEST_FAKE_AGY_LEFT"); hold != "" {
		helper = exec.Command("cat", hold)
		helper.Stdout = os.Stdout
		helper.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
		if helper.Start() == nil {
			left = helper.Process.Pid
		}
	}
	b, _ := json.Marshal(map[string]any{"pid": os.Getpid(), "args": os.Args[1:], "home": os.Getenv("HOME"), "home_empty": len(entries) == 0,
		"key": os.Getenv("GEMINI_API_KEY"), "base": os.Getenv("GOOGLE_GEMINI_BASE_URL"), "left": left})
	os.WriteFile(os.Getenv("ABTEST_FAKE_AGY_MODELS"), b, 0o600)
	if left > 0 && os.Getenv("ABTEST_FAKE_AGY_STAY") == "1" {
		helper.Wait()
	}
	os.Stderr.WriteString("Fetching available models...\n")
	if os.Getenv("GEMINI_API_KEY") == "" {
		os.Stderr.WriteString("no key\n")
		os.Exit(1)
	}
	os.Stdout.WriteString("gemini-4-argon-medium\tGemini 4 Argon (Medium)\ngemini-3.8-flash-low\tGemini 3.8 Flash (Low)\n")
	os.Exit(0)
}

// agy on a Gemini API key lists the models agy takes as --model, from agy's
// own listing, not the Gemini API's catalogue (0.5.7 offered
// gemini-2.5-flash-preview-tts, which agy refused): control runs agy models
// unmodified in a clean home of its own with a placeholder key, never the
// person's, and keeps only the model lines.
func TestAgyAPIKeyModelsFromItsOwnListing(t *testing.T) {
	t.Parallel()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(t.TempDir(), "agy.json")
	ownEnv(t).Setenv("ABTEST_FAKE_AGY_MODELS", out)
	// The person's own key in control's environment never reaches agy.
	ownEnv(t).Setenv("GEMINI_API_KEY", "AIzaPersonsOwnKeyNeverPassed000000000")
	gemini := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("the Gemini API was asked %s", r.URL.Path)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	t.Cleanup(gemini.Close)
	home := t.TempDir()
	svc, err := startT(t, config{mode: modeServer, listen: "127.0.0.1:0", home: home, upstream: mustURL("http://127.0.0.1:1"),
		openrouter: mustURL("http://127.0.0.1:1"), getenv: ownEnv(t).Getenv, lookPath: func(string) (string, error) { return self, nil },
		logf: t.Logf, heartbeat: 100 * time.Millisecond, apiKeys: map[string]*url.URL{"agy": mustURL(gemini.URL)}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(svc.stop)
	tok := readToken(t, home)
	path := "/api/v0/harnesses/agy/models?access=api"
	// No key set in Settings: no run, and why.
	if code, raw := getAPI(t, svc, tok, path); code != http.StatusOK || !strings.Contains(raw, "set your Gemini API key in Settings") {
		t.Fatalf("no key: %d %s", code, raw)
	}
	if _, err := os.Stat(out); err == nil {
		t.Fatal("agy ran with no key set")
	}
	if code, _ := sendAPI(t, svc, tok, "PUT", "/api/v0/subscriptions/gemini/key", map[string]any{"key": "AIzaFakeSettingsKey000011112222333344"}); code != http.StatusNoContent {
		t.Fatalf("set the key: %d", code)
	}
	code, raw := getAPI(t, svc, tok, path)
	if code != http.StatusOK || !strings.Contains(raw, `"models":[{"id":"gemini-4-argon-medium","label":"Gemini 4 Argon (Medium)"},{"id":"gemini-3.8-flash-low","label":"Gemini 3.8 Flash (Low)"}]`) ||
		!strings.Contains(raw, `"source":"command"`) || strings.Contains(raw, "Fetching") {
		t.Fatalf("listed: %d %s", code, raw)
	}
	var seen struct {
		PID       int      `json:"pid"`
		Args      []string `json:"args"`
		Home      string   `json:"home"`
		HomeEmpty bool     `json:"home_empty"`
		Key       string   `json:"key"`
		Base      string   `json:"base"`
	}
	b, _ := os.ReadFile(out)
	json.Unmarshal(b, &seen)
	if !strings.HasPrefix(seen.Home, filepath.Join(home, modelHomesDir)+string(filepath.Separator)) || !seen.HomeEmpty ||
		seen.Key != keyListingPlaceholder || !strings.HasPrefix(seen.Base, "http://127.0.0.1:") ||
		strings.Join(seen.Args, " ") != `--settings {"modelProvider":"gemini"} models` {
		t.Fatalf("agy saw %s", b)
	}
	if left, _ := os.ReadDir(filepath.Join(home, modelHomesDir)); len(left) != 0 {
		t.Fatalf("homes left: %v", left)
	}
}

// A listing does not wait for what agy left running. os/exec waits for every
// holder of a command's output, not only the command, so a helper agy
// started and left with its output open held the listing until the helper
// ended: the request for the models never returned, its clean home stayed,
// and every later request for the list waited behind it (models.Cache).
// That held past the listing's limit too: the kill there reaches agy's
// process group, and the helper here has left it.
func TestKeyListingDoesNotWaitForWhatAgyLeftRunning(t *testing.T) {
	t.Parallel()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		// stay: agy does not end on its own, and the listing is stopped.
		stay bool
	}{
		{"agy exited", false},
		{"agy was stopped", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out := filepath.Join(t.TempDir(), "agy.json")
			ownEnv(t).Setenv("ABTEST_FAKE_AGY_MODELS", out)
			// The helper reads a FIFO this test holds open for writing: it
			// ends when the test does, and never on its own.
			hold := filepath.Join(t.TempDir(), "hold")
			if err := syscall.Mkfifo(hold, 0o600); err != nil {
				t.Fatal(err)
			}
			held, err := os.OpenFile(hold, os.O_RDWR, 0)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { held.Close() })
			ownEnv(t).Setenv("ABTEST_FAKE_AGY_LEFT", hold)
			ownEnv(t).Setenv("ABTEST_FAKE_AGY_STAY", map[bool]string{true: "1"}[tc.stay])
			home := t.TempDir()
			list := keyModelLister(config{home: home, environ: ownEnv(t).Environ, lookPath: func(string) (string, error) { return self, nil }})
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			type listing struct {
				out []byte
				err error
			}
			done := make(chan listing, 1)
			go func() {
				b, err := list(ctx, "agy")
				done <- listing{b, err}
			}()
			var seen struct {
				Left int `json:"left"`
			}
			waitFor(t, "agy to start its helper", func() bool {
				b, err := os.ReadFile(out)
				return err == nil && json.Unmarshal(b, &seen) == nil && seen.Left > 0
			})
			t.Cleanup(func() { syscall.Kill(seen.Left, syscall.SIGKILL) })
			if tc.stay {
				cancel()
			}
			got := testwait.Recv(t, "the listing to end", done)
			// The helper still runs, with the listing's output open: the
			// listing ended without it.
			if !proctest.Alive(seen.Left) {
				t.Fatalf("the helper (pid %d) is %s: it did not outlive the listing", seen.Left, proctest.Of(seen.Left))
			}
			if tc.stay {
				if got.err == nil {
					t.Fatalf("a stopped listing gave %q", got.out)
				}
			} else if want := "gemini-4-argon-medium\tGemini 4 Argon (Medium)\ngemini-3.8-flash-low\tGemini 3.8 Flash (Low)\n"; got.err != nil || string(got.out) != want {
				t.Fatalf("listed %q, %v", got.out, got.err)
			}
			if left, _ := os.ReadDir(filepath.Join(home, modelHomesDir)); len(left) != 0 {
				t.Fatalf("homes left: %v", left)
			}
		})
	}
}
