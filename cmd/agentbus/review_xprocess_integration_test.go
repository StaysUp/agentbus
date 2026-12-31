//go:build integration

package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/testwait"
)

// A real server, runner and isolated stand-in. The second commit in the same
// session must queue as a turn even when the first is still running.
func TestXProcReviewCommit(t *testing.T) {
	t.Parallel()
	if runtime.GOOS != "linux" {
		t.Skip("Linux review isolation")
	}
	if _, err := exec.LookPath("bwrap"); err != nil {
		t.Skip("bubblewrap is not installed")
	}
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
	if err := os.WriteFile(filepath.Join(repo, "file"), []byte("dirty"), 0600); err != nil {
		t.Fatal(err)
	}
	x := startServerEnv(t, nil, "codex", "agy")
	x.setModelKey("openai", "sk-fake-openai-0123456789abcdef")
	x.setModelKey("gemini", "AIzaFakeKeyForTheTest0123456789abcdef")
	x.setAgentEnv("ABTEST_FAKE_REVIEW="+repo, "REVIEW_PRIVATE=not-for-the-agent")
	x.addRunner("one", repo)
	agent := agentOf(t, x, map[string]any{"name": "Reader", "harness": "codex", "access": "api", "home": "agent", "description": "Find mistakes."})
	ref := x.folders()[0].Ref
	start := func(session, sha string) turnStart {
		t.Helper()
		body := map[string]any{"agent": agent, "prompt": "review", "repository": ref, "commit": sha}
		if session != "" {
			body["session"] = session
		}
		code, raw := x.post("/api/v0/turns", body)
		var st turnStart
		if code != 202 || json.Unmarshal(raw, &st) != nil || st.Turn == "" || st.State == "pending" || session != "" && st.Session != session {
			t.Fatalf("review submission: status %d", code)
		}
		return st
	}
	type live struct {
		turnStart
		sha, scratch, dir string
	}
	ready := func(st turnStart, sha string) live {
		t.Helper()
		scratch, _ := scratchOn(x, "one", st.Session)
		var dir string
		waitFor(t, "review in the checkout", func() bool {
			data, err := os.ReadFile(filepath.Join(scratch, sha+".ready"))
			if err == nil && len(data) > 0 {
				dir = string(data)
				return true
			}
			if state, why := x.turnOf(st.Turn); state != "" && state != queue.TurnSubmitted && state != queue.TurnWorking {
				t.Fatalf("premature end: %s %s", state, why)
			}
			return false
		})
		return live{st, sha, scratch, dir}
	}
	release := func(r live, other string) {
		t.Helper()
		path := filepath.Join(r.scratch, r.sha+".go")
		if err := os.WriteFile(path+".tmp", []byte(other), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(path+".tmp", path); err != nil {
			t.Fatal(err)
		}
	}
	ended := func(r live, want string) {
		t.Helper()
		if state, why := waitEndedState(t, x, r.Turn); state != want {
			t.Fatalf("%s: %s %s", r.Turn, state, why)
		}
		code, data := x.get("/api/v0/turns/" + r.Turn)
		var v struct {
			Turn struct{ Session, Repository, Commit string }
		}
		if code != 200 || json.Unmarshal(data, &v) != nil || v.Turn.Session != r.Session || v.Turn.Repository != ref || v.Turn.Commit != r.sha {
			t.Fatalf("wrong record: status %d", code)
		}
		waitFor(t, "checkout removed", func() bool { _, err := os.Lstat(r.dir); return errors.Is(err, os.ErrNotExist) })
	}

	first := ready(start("", a), a)
	other := ready(start("", b), b)
	if first.dir == other.dir || first.scratch == other.scratch {
		t.Fatal("reviews shared a folder")
	}
	next := start(first.Session, b)
	release(first, other.dir)
	release(other, first.dir)
	ended(first, queue.TurnCompleted)
	ended(other, queue.TurnCompleted)
	again := ready(next, b)
	if again.scratch != first.scratch || again.dir == first.dir {
		t.Fatal("wrong session or checkout on repeat")
	}
	if _, err := os.Stat(filepath.Join(again.scratch, a+".ready")); err != nil {
		t.Fatal("test files disappeared")
	}
	release(again, repo)
	ended(again, queue.TurnCompleted)
	stopped := ready(start("", a), a)
	if code, _ := x.post("/api/v0/turns/"+stopped.Turn+"/stop", nil); code != 202 {
		t.Fatalf("stop: status %d", code)
	}
	ended(stopped, queue.TurnCanceled)
	bad := start("", strings.Repeat("0", 40))
	if state, _ := waitEndedState(t, x, bad.Turn); state != queue.TurnFailed {
		t.Fatalf("missing SHA: %s", state)
	}
	code, data := x.get("/api/v0/turns/" + bad.Turn)
	var rejected struct {
		Turn struct{ Session, Repository, Commit string }
	}
	if code != 200 || json.Unmarshal(data, &rejected) != nil || rejected.Turn.Session != bad.Session || rejected.Turn.Commit != "" || rejected.Turn.Repository != "" {
		t.Fatalf("refused checkout reported a verified revision or missing session (status %d)", code)
	}
	if data, err := os.ReadFile(filepath.Join(repo, "file")); err != nil || string(data) != "dirty" {
		t.Fatal("source changed")
	}
	gitRun(t, repo, "diff-index", "--cached", "--quiet", b, "--")

	// Agy keeps a conversation in its home. A review gets a new home
	// even on the same agent in the same session. Once back in ordinary
	// scratch, only another ordinary turn can resume that conversation.
	agy := agyOnKey(t, x)
	session := ""
	for _, step := range []struct{ prompt, commit, want string }{
		{"ordinary first", "", ""},
		{"first review", a, "transcript"},
		{"next review", b, "transcript"},
		{"ordinary again", "", "transcript"},
		{"ordinary resume", "", "resume"},
	} {
		body := map[string]any{"agent": agy, "prompt": step.prompt}
		if session != "" {
			body["session"] = session
		} else {
			body["scratch"] = "own"
			body["on"] = "one"
		}
		if step.commit != "" {
			body["repository"] = ref
			body["commit"] = step.commit
		}
		code, st := x.startTurnX(body)
		if code != 202 || st.Turn == "" || st.Session == "" || session != "" && st.Session != session {
			t.Fatalf("agy %s: submission status %d", step.prompt, code)
		}
		session = st.Session
		if state, why := waitEndedState(t, x, st.Turn); state != queue.TurnCompleted {
			t.Fatalf("agy %s: %s %s", step.prompt, state, why)
		}
		found := false
		for _, e := range x.sessionEvents(session) {
			if e.Turn == st.Turn && e.Kind == event.TurnStarted {
				found = true
				if e.Continuity != step.want || e.Commit != step.commit {
					t.Fatalf("agy %s: continuity %q, want %q; commit %q", step.prompt, e.Continuity, step.want, e.Commit)
				}
			}
		}
		if !found {
			t.Fatal("missing agy turn")
		}
	}
}

// The real child proves what its view allows before reporting readiness.
// The controller sends the live sibling's path through this session's scratch.
func fakeReview(repo, scratch string) {
	fail := func(why string) { fmt.Fprintln(os.Stderr, why); os.Exit(1) }
	dir, err := os.Getwd()
	if err != nil || dir == scratch || dir == repo || os.Getenv("REVIEW_PRIVATE") != "" {
		fail("unexpected review environment")
	}
	if _, err := os.Stat(repo); !errors.Is(err, os.ErrNotExist) {
		fail("source accessible")
	}
	git := func(args ...string) string {
		raw, err := exec.Command("git", args...).Output()
		if err != nil {
			fail("git failed in checkout")
		}
		return strings.TrimSpace(string(raw))
	}
	sha := git("rev-parse", "HEAD")
	file, err := os.ReadFile("file")
	if err != nil || string(file) != git("show", "HEAD:file") || git("status", "--porcelain") != "" {
		fail("not the exact clean tree")
	}
	if os.Chmod("file", 0600) == nil || os.WriteFile("file", nil, 0600) == nil || os.WriteFile(".git/HEAD", nil, 0600) == nil || os.WriteFile("new", nil, 0600) == nil {
		fail("checkout writable")
	}
	ready := filepath.Join(scratch, sha+".ready")
	if os.WriteFile(ready+".tmp", []byte(dir), 0600) != nil || os.Rename(ready+".tmp", ready) != nil {
		fail("scratch not writable")
	}
	goFile := filepath.Join(scratch, sha+".go")
	testwait.Until(reviewChild{}, "the probe", func() bool {
		_, err := os.Stat(goFile)
		return err == nil
	})
	other, err := os.ReadFile(goFile)
	if err != nil {
		fail("missing probe")
	}
	if _, err := os.Stat(string(other)); !errors.Is(err, os.ErrNotExist) {
		fail("another checkout visible")
	}
}

// In the PID namespace the parent is PID 1, which ForFile treats as
// the parent having exited. Bubblewrap ends this child with the runner.
type reviewChild struct{}

func (reviewChild) Name() string { return "review child" }
func (reviewChild) Helper()      {}
