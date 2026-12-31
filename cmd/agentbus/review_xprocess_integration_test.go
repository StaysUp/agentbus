//go:build integration

package main

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/staysup/agentbus/queue"
)

// Control and a separate runner, with the usual stand-ins for the agent
// and srt. A new review sent while the first is running cannot be a note.
func TestXProcReviewCommit(t *testing.T) {
	t.Parallel()
	repo := realTemp(t)
	gitRun(t, repo, "init", "-q")
	commit := func(text string) string {
		t.Helper()
		if err := os.WriteFile(filepath.Join(repo, "file"), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		gitRun(t, repo, "add", "file")
		gitRun(t, repo, "commit", "-qm", text)
		cmd := exec.Command("git", "-C", repo, "rev-parse", "HEAD")
		cmd.Env = ownEnv(t).Environ()
		out, err := cmd.Output()
		if err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(string(out))
	}
	a, b := commit("one"), commit("two")
	log, release := filepath.Join(t.TempDir(), "walls.jsonl"), filepath.Join(t.TempDir(), "go")
	x := startServerEnv(t, nil, "claude")
	x.setAgentEnv("ABTEST_FAKE_WAIT="+release, "ABTEST_FAKE_WALL_LOG="+log)
	x.addRunner("one", repo)
	agent, ref := boxAgent(t, x, "Reader", ""), x.folders()[0].Ref
	start := func(session, sha string) turnStart {
		t.Helper()
		body := map[string]any{"agent": agent, "prompt": "review", "repository": ref, "commit": sha}
		if session != "" {
			body["session"] = session
		}
		code, raw := x.post("/api/v0/turns", body)
		var st turnStart
		if code != 202 || json.Unmarshal(raw, &st) != nil || st.Turn == "" || st.State == "pending" {
			t.Fatalf("review: %d %s", code, raw)
		}
		return st
	}
	first := start("", a)
	waitFor(t, "review running", func() bool { return len(wallLines(t, log)) == 1 })
	dir := wallLines(t, log)[0].In
	next := start(first.Session, b)
	if got, err := os.ReadFile(filepath.Join(dir, "file")); err != nil || string(got) != "one" {
		t.Fatalf("first review moved: %q %v", got, err)
	}
	if err := os.WriteFile(release, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for st, sha := range map[turnStart]string{first: a, next: b} {
		if state, why := waitEndedState(t, x, st.Turn); state != queue.TurnCompleted {
			t.Fatalf("%s: %s %s", st.Turn, state, why)
		}
		code, data := x.get("/api/v0/turns/" + st.Turn)
		var v struct {
			Turn struct{ Session, Repository, Commit string }
		}
		if code != 200 || json.Unmarshal(data, &v) != nil || v.Turn.Session != first.Session || v.Turn.Repository != ref || v.Turn.Commit != sha {
			t.Errorf("wrong record: %d %s", code, data)
		}
	}
	lines := wallLines(t, log)
	if len(lines) != 2 || lines[0].In == lines[1].In || lines[1].In == "" {
		t.Fatalf("want two separate checkouts, got %d walls", len(lines))
	}
	for _, line := range lines {
		waitFor(t, "checkout removed", func() bool {
			_, err := os.Lstat(line.In)
			return errors.Is(err, os.ErrNotExist)
		})
	}
}
