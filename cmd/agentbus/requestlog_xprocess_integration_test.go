//go:build integration

package main

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// An agent's file's own path is in no line of the service log, however a request
// spells the address: one that reaches the file's route, one refused for its
// spelling, and one with no key.
func TestXProcRequestLogHidesAFilesPath(t *testing.T) {
	t.Parallel()
	x := startServer(t)
	agent := x.saveAgent(map[string]any{"name": "Builder", "harness": "claude", "access": "subscription"})
	n := 0
	put := func(path, key string) int {
		t.Helper()
		req, err := http.NewRequest("PUT", x.base+path, strings.NewReader("text"))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+key)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		n++
		return resp.StatusCode
	}
	at := "/api/v0/agents/" + agent
	for path, want := range map[string]int{
		at + "/files/MARKWORD.md":                          200,
		at + "/%66iles/MARKWORD.md":                        200,
		"/api/v0/%61gents/" + agent + "/files/MARKWORD.md": 200,
		at + "/files/%4dARKWORD.md":                        200,
		at + "/files%2fMARKWORD.md":                        400,
		at + "/files/skills%2FMARKWORD.md":                 400,
		at + "//files//MARKWORD.md":                        400,
		"/api/v0//agents/" + agent + "/files/MARKWORD.md":  400,
	} {
		if got := put(path, x.tok); got != want {
			t.Errorf("PUT %s: %d, want %d", path, got, want)
		}
	}
	if got := put(at+"/%66iles/MARKWORD.md", "none"); got != 401 {
		t.Errorf("with no key: %d", got)
	}
	var log string
	waitFor(t, "a log line of each request", func() bool {
		b, err := os.ReadFile(filepath.Join(x.serverHome, "logs", "service.log"))
		log = string(b)
		return err == nil && strings.Count(log, "method=PUT") == n
	})
	for line := range strings.Lines(log) {
		if strings.Contains(strings.ToLower(line), "arkword") {
			t.Errorf("the log holds the file's path: %s", line)
		}
	}
	// Two are of no route, with doubled slashes and a dot part: their lines name no agent.
	named, other := strings.Count(log, " path="+at+"/files/... "), strings.Count(log, " path=/api/v0/agents/.../files/... ")
	if named != n-2 || other != 2 {
		t.Errorf("%d lines name the agent and hide the file, and %d hide both, want %d and 2", named, other, n-2)
	}
}
