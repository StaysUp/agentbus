//go:build integration

package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/staysup/agentbus/folders"
	"github.com/staysup/agentbus/queue"
)

// GET /api/v0/folders lists a folder in what an earlier release left of a copy as it
// lists any other one used lately, and the runner's start changes nothing there.
func TestFoldersListOneInAnOldCopy(t *testing.T) {
	t.Parallel()
	home, mine := t.TempDir(), t.TempDir()
	if err := os.MkdirAll(upRunnerState(home), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(upRunnerRoot(home)) })
	fr, err := folders.Open(filepath.Join(upRunnerState(home), "folders.json"))
	if err != nil {
		t.Fatal(err)
	}
	copies := []string{filepath.Join(copiesIn(workOf(upRunnerRoot(home))), "ses_0123456789abcdef")}
	for _, f := range copies {
		if err := os.MkdirAll(filepath.Join(f, "work"), 0o700); err != nil {
			t.Fatal(err)
		}
		if _, err := fr.Register(f); err != nil {
			t.Fatal(err)
		}
	}
	loginFake(t)
	svc, err := startT(t, config{listen: "127.0.0.1:0", home: home, upstream: mustURL("http://127.0.0.1:1"),
		chatgpt: mustURL("http://127.0.0.1:1"), logf: t.Logf, noReplay: true, folders: []string{mine},
		heartbeat: 100 * time.Millisecond, turnWait: time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(svc.stop)
	tok := readToken(t, home)
	var raw string
	waitFor(t, "the folder list", func() bool {
		var fl struct {
			Folders []queue.RunnerFolder `json:"folders"`
		}
		var code int
		code, raw = getAPI(t, svc, tok, "/api/v0/folders")
		return code == 200 && json.Unmarshal([]byte(raw), &fl) == nil && len(fl.Folders) > 0
	})
	if !strings.Contains(raw, folders.Ref(mine)) {
		t.Fatalf("the person's folder is not listed: %s", raw)
	}
	for _, f := range copies {
		if !strings.Contains(raw, folders.Ref(f)) {
			t.Errorf("%s is not listed: %s", f, raw)
		}
		if _, err := os.Stat(filepath.Join(f, "work")); err != nil {
			t.Errorf("what was in it: %v", err)
		}
		// Still in folders.json, which the runner owns: control never opens it.
		again, err := folders.Open(filepath.Join(upRunnerState(home), "folders.json"))
		if err != nil {
			t.Fatal(err)
		}
		if got, ok := again.Path(folders.Ref(f)); !ok || got != f {
			t.Errorf("%s is no longer registered", f)
		}
	}
}
