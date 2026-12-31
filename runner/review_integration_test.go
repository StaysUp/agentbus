//go:build integration

package runner

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/staysup/agentbus/folders"
	"github.com/staysup/agentbus/queue"
)

// Exercise the real runner's folder resolution, scratch lifetime and
// checkout acquisition without a control or record store.
func TestReviewRunner(t *testing.T) {
	t.Parallel()
	reg, err := folders.Open(filepath.Join(t.TempDir(), "folders.json"))
	if err != nil {
		t.Fatal(err)
	}
	repo := t.TempDir()
	ref, err := reg.Register(repo)
	if err != nil {
		t.Fatal(err)
	}
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = repo
		cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "GIT_CONFIG_GLOBAL=" + os.DevNull, "GIT_CONFIG_NOSYSTEM=1"}
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("git %v: %v", args, err)
		}
		return strings.TrimSpace(string(out))
	}
	git("init", "--template=")
	commit := func(text string) string {
		t.Helper()
		if err := os.WriteFile(filepath.Join(repo, "file"), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		git("add", "file")
		git("-c", "user.name=Test", "-c", "user.email=test@example.invalid", "commit", "-m", text)
		return git("rev-parse", "HEAD")
	}
	a := commit("one")
	if err := os.Mkdir(filepath.Join(repo, ".codex"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, ".codex", "config.toml"), []byte("developer_instructions = 'mine'\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	git("add", ".codex/config.toml")
	b := commit("two")
	r := &Runner{cfg: Config{Scratch: t.TempDir(), Folders: reg, Logf: t.Logf}}
	at := &attempt{job: queue.Job{Kind: queue.KindTurn, Spec: queue.Spec{Session: "s1", Scratch: "s1", ScratchOwn: true, ScratchBoxed: true, Machine: reg.Machine(), Repository: ref}}}
	scratch := filepath.Join(r.cfg.Scratch, "s1")
	check := func(id, text string) {
		t.Helper()
		at.job.Spec.Harness = "codex"
		at.job.Spec.Commit = id
		if no := r.prepare(at); no != nil {
			t.Fatal(no.Refused)
		}
		rev, release, no := r.review(t.Context(), at)
		if no != nil {
			t.Fatal(no.Refused)
		}
		if at.folder != scratch || rev.Ref != ref || rev.Commit != id || rev.Dir == scratch || rev.ProjectConfig != (id == b) {
			t.Fatalf("wrong review or session folder: %+v %s", rev, at.folder)
		}
		if got, err := os.ReadFile(filepath.Join(rev.Dir, "file")); err != nil || string(got) != text {
			t.Fatalf("got %q %v", got, err)
		}
		at.reviewRelease = release
		if r.setupStopped(t.Context(), at) {
			t.Fatal("unexpected stop")
		}
		if _, err := os.Stat(rev.Dir); err != nil {
			t.Fatal("removed before launch")
		}
		if id == a {
			at.stoppedSetupResult()
		} else {
			at.refusedStart(errors.New("failed to start"))
		}
		if at.reviewCleanupFailed || at.reviewRelease != nil {
			t.Fatal("checkout was not released")
		}
		if _, err := os.Lstat(rev.Dir); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("checkout left behind: %v", err)
		}
	}
	check(a, "one")
	test := filepath.Join(scratch, "test")
	if err := os.WriteFile(test, []byte("mine"), 0o600); err != nil {
		t.Fatal(err)
	}
	check(b, "two")
	for _, spec := range []queue.Spec{
		{Session: "s1", Scratch: "s1", ScratchOwn: true, ScratchBoxed: true, Machine: reg.Machine(), Repository: ref, Commit: strings.Repeat("0", 40)},
		{Session: "s1", Scratch: "s1", ScratchOwn: true, Machine: reg.Machine(), Repository: ref, Commit: a, AgentBox: "none"},
		{Session: "s1", Scratch: "s1", ScratchOwn: true, ScratchBoxed: true, Machine: "elsewhere", Repository: ref, Commit: a},
		{Session: "s1", Scratch: "s2", ScratchOwn: true, ScratchBoxed: true, Machine: reg.Machine(), Repository: ref, Commit: a},
	} {
		at.job.Spec = spec
		if rev, _, no := r.review(t.Context(), at); rev != nil || no == nil {
			t.Fatalf("unexpected checkout for %+v", spec)
		}
	}
	if got, err := os.ReadFile(test); err != nil || string(got) != "mine" || git("rev-parse", "HEAD") != b || git("status", "--porcelain") != "" {
		t.Errorf("scratch or source changed: %q %v", got, err)
	}
}
