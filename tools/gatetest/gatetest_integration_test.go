//go:build integration

package main

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// The built command against a module of its own: go test's exit status comes
// through, the events are kept, and the job summary is written.
func TestGatetestRunsGoTest(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "gatetest")
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	mod := filepath.Join(dir, "m")
	write := func(name, body string) {
		t.Helper()
		p := filepath.Join(mod, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("go.mod", "module example.com/m\n\ngo 1.27\n")
	write("ok/ok_test.go", "package ok\n\nimport \"testing\"\n\nfunc TestFine(t *testing.T) {}\n")

	run := func(args ...string) (string, int) {
		t.Helper()
		cmd := exec.Command(bin, args...)
		cmd.Dir = mod
		cmd.Env = append(os.Environ(), "GITHUB_STEP_SUMMARY="+filepath.Join(dir, "summary.md"))
		out, err := cmd.CombinedOutput()
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			return string(out), exit.ExitCode()
		}
		if err != nil {
			t.Fatal(err)
		}
		return string(out), 0
	}

	events := filepath.Join(dir, "events.json")
	out, code := run("test", "-json", events, "--", "-count=1", "./...")
	if code != 0 || !strings.Contains(out, "ok  \texample.com/m/ok\t") || !strings.Contains(out, "ok  TestFine") {
		t.Fatalf("a passing run: exit %d\n%s", code, out)
	}
	if b, err := os.ReadFile(events); err != nil || !strings.Contains(string(b), `"Test":"TestFine"`) {
		t.Fatalf("events not kept: %v\n%s", err, b)
	}

	write("bad/bad_test.go", "package bad\n\nimport \"testing\"\n\nfunc TestWrong(t *testing.T) { t.Fatal(\"no\") }\n")
	out, code = run("test", "--", "-count=1", "./...")
	if code != 1 || !strings.Contains(out, "bad_test.go:5: no") || !strings.Contains(out, "FAIL\texample.com/m/bad\t") {
		t.Fatalf("a failing run: exit %d, want 1\n%s", code, out)
	}
	summary, err := os.ReadFile(filepath.Join(dir, "summary.md"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(summary), "### Tests: 1 passed") || !strings.Contains(string(summary), "<code>TestWrong</code> in <code>bad</code>") {
		t.Errorf("summary:\n%s", summary)
	}

	// A package that does not build fails the run and says why.
	write("bad/bad_test.go", "package bad\n\nfunc broken() { undefined() }\n")
	out, code = run("test", "--", "-count=1", "./...")
	if code == 0 || !strings.Contains(out, "undefined") {
		t.Fatalf("a build failure: exit %d\n%s", code, out)
	}
}

// changed against a repo of its own: the step output for a Markdown-only
// change, and a rename read as its delete and add, so a file a test reads
// cannot be moved out of the way to skip the tests. Two revisions it cannot
// read fail, which CI reads as "run the tests".
func TestChangedReadsTheDiff(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "gatetest")
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	repo := filepath.Join(dir, "repo")
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@t", "-c", "commit.gpgsign=false"}, args...)...)
		cmd.Dir = repo
		cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	if err := os.MkdirAll(filepath.Join(repo, "docs"), 0o755); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{"README.md": "read by a test\n", "CHANGELOG.md": "log\n", "docs/guide.md": "guide\n"} {
		if err := os.WriteFile(filepath.Join(repo, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	git("init", "-q")
	git("add", ".")
	git("commit", "-qm", "base")
	base := git("rev-parse", "HEAD")
	changed := func(to string) (string, int) {
		t.Helper()
		cmd := exec.Command(bin, "changed", base, to)
		cmd.Dir = repo
		var stdout strings.Builder
		cmd.Stdout = &stdout
		err := cmd.Run()
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			return stdout.String(), exit.ExitCode()
		}
		if err != nil {
			t.Fatal(err)
		}
		return stdout.String(), 0
	}

	if err := os.WriteFile(filepath.Join(repo, "CHANGELOG.md"), []byte("log 2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git("commit", "-qam", "markdown only")
	if out, code := changed(git("rev-parse", "HEAD")); code != 0 || out != "tests=false\n" {
		t.Fatalf("a Markdown-only change: exit %d, %q", code, out)
	}

	// git diff --name-only alone prints only NOTES.md for this rename.
	git("mv", "README.md", "NOTES.md")
	git("commit", "-qm", "rename")
	if out, code := changed(git("rev-parse", "HEAD")); code != 0 || out != "tests=true\n" {
		t.Fatalf("README.md renamed away: exit %d, %q", code, out)
	}

	if out, code := changed("no-such-revision"); code == 0 || out != "" {
		t.Fatalf("an unknown revision: exit %d, %q", code, out)
	}
}
