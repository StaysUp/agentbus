//go:build integration

package wall

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
)

// gitIn runs git in dir with env and answers what it said.
func gitIn(t *testing.T, env []string, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir, cmd.Env = dir, env
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %q in %s: %v: %s", args, dir, err, out)
	}
	return strings.TrimSpace(string(out))
}

// gitWorld is a repo to ignore names in, an env with a home and a temp
// folder of its own, and one git setting there already, as srt leaves one.
func gitWorld(t *testing.T) (repo, home string, env []string) {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	repo, home = filepath.Join(root, "repo"), filepath.Join(root, "home")
	tmp := filepath.Join(root, "tmp")
	for _, d := range []string{repo, home, tmp} {
		if err := os.Mkdir(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + home, "TMPDIR=" + tmp, "GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_PARAMETERS='user.name=srt'"}
	gitIn(t, env, repo, "init", "-q")
	return repo, home, env
}

// git ignores the names in the turn's folder and nothing else: not the same
// name deeper in the repo, nor in another repo the turn works in. The setting
// that was there stays. Plain files stand in for the wall's devices here;
// TestRealSrtGitAddsAll has the devices.
func TestIgnoreInGitOnlyTheNames(t *testing.T) {
	repo, _, env := gitWorld(t)
	put(t, repo, ".vscode", ".claude/agents", "a.txt", "sub/.vscode")
	other := filepath.Join(filepath.Dir(repo), "other")
	put(t, other, ".vscode")
	gitIn(t, env, other, "init", "-q")

	got := ignoreInGit(env, repo, []string{".claude/agents", ".vscode"})
	if s := gitIn(t, got, repo, "status", "--short", "-uall"); s != "?? a.txt\n?? sub/.vscode" {
		t.Errorf("in the turn's repo git sees %q, want a.txt and sub/.vscode", s)
	}
	if s := gitIn(t, got, other, "status", "--short", "-uall"); s != "?? .vscode" {
		t.Errorf("in another repo git sees %q, want its .vscode", s)
	}
	if s := gitIn(t, got, repo, "config", "user.name"); s != "srt" {
		t.Errorf("the setting that was there is %q, want srt", s)
	}
}

// A project in a folder of a larger repo: the names are ignored in that
// folder, and the repo's own top keeps its files of the same names. A
// folder's name is matched as it is, though it reads as a pattern.
func TestIgnoreInGitBelowTheTop(t *testing.T) {
	repo, _, env := gitWorld(t)
	put(t, repo, ".vscode", "packages/web/.vscode", "packages/web/a.txt")
	got := ignoreInGit(env, filepath.Join(repo, "packages/web"), []string{".vscode"})
	if s := gitIn(t, got, repo, "status", "--short", "-uall"); s != "?? .vscode\n?? packages/web/a.txt" {
		t.Errorf("git sees %q, want the top's .vscode and a.txt", s)
	}
	put(t, repo, "[x]/.vscode", "x/.vscode")
	got = ignoreInGit(env, filepath.Join(repo, "[x]"), []string{".vscode"})
	if s := gitIn(t, got, repo, "status", "--short", "-uall", "--", ":(literal)[x]", "x"); s != "?? x/.vscode" {
		t.Errorf("git sees %q, want x/.vscode alone", s)
	}
}

// The person's own excludes file still holds, wherever they keep it.
func TestIgnoreInGitKeepsThePersonsRules(t *testing.T) {
	for name, set := range map[string]func(t *testing.T, repo, home string, env []string){
		"git's default": func(t *testing.T, repo, home string, env []string) {
			writeRule(t, filepath.Join(home, ".config/git/ignore"))
		},
		"the person's config": func(t *testing.T, repo, home string, env []string) {
			writeRule(t, filepath.Join(home, "mine"))
			gitIn(t, env, repo, "config", "--global", "core.excludesFile", "~/mine")
		},
		"the repo's config, from its top": func(t *testing.T, repo, home string, env []string) {
			writeRule(t, filepath.Join(repo, ".git/mine"))
			gitIn(t, env, repo, "config", "core.excludesFile", ".git/mine")
		},
	} {
		t.Run(name, func(t *testing.T) {
			repo, home, env := gitWorld(t)
			set(t, repo, home, env)
			put(t, repo, ".vscode", "a.txt", "b.log")
			got := ignoreInGit(env, repo, []string{".vscode"})
			if s := gitIn(t, got, repo, "status", "--short", "-uall"); s != "?? a.txt" {
				t.Errorf("git sees %q, want a.txt alone", s)
			}
		})
	}
}

// writeRule writes an excludes file that ignores logs, with no line break
// at its end.
func writeRule(t *testing.T, file string) {
	t.Helper()
	put(t, filepath.Dir(file), filepath.Base(file))
	if err := os.WriteFile(file, []byte("*.log"), 0o600); err != nil {
		t.Fatal(err)
	}
}

// Where nothing can be done, the command's environment is left as it was.
func TestIgnoreInGitLeavesTheRest(t *testing.T) {
	repo, home, env := gitWorld(t)
	quote := filepath.Join(home, "it's")
	put(t, quote, "x")
	lines := filepath.Join(repo, "x\na.txt\ny")
	put(t, lines, "x")
	for name, got := range map[string][]string{
		"no names":       ignoreInGit(env, repo, nil),
		"no repo":        ignoreInGit(env, filepath.Dir(repo), []string{".vscode"}),
		"a quote":        ignoreInGit(append(without(env, "TMPDIR"), "TMPDIR="+quote), repo, []string{".vscode"}),
		"a line break":   ignoreInGit(env, lines, []string{".vscode"}),
		"no temp folder": ignoreInGit(without(env, "TMPDIR"), repo, []string{".vscode"}),
	} {
		if slices.ContainsFunc(got, func(kv string) bool { return strings.Contains(kv, "includeIf") }) {
			t.Errorf("%s: %q", name, got)
		}
	}
}

// An agent may keep every variable with KEY in its name from its commands, as
// codex does with ignore_default_excludes = false. git still works there.
func TestIgnoreInGitWithoutTheKeys(t *testing.T) {
	repo, _, env := gitWorld(t)
	put(t, repo, ".vscode", "a.txt")
	got := slices.DeleteFunc(ignoreInGit(env, repo, []string{".vscode"}), func(kv string) bool {
		name, _, _ := strings.Cut(kv, "=")
		return strings.Contains(name, "KEY")
	})
	if s := gitIn(t, got, repo, "status", "--short", "-uall"); s != "?? a.txt" {
		t.Errorf("git sees %q, want a.txt alone", s)
	}
}

// An excludes file that is a pipe would hold the turn's start up for good, so
// it is not read. /dev/null is what a person sets for no rules at all.
func TestIgnoreInGitReadsNoPipe(t *testing.T) {
	repo, home, env := gitWorld(t)
	pipe := filepath.Join(home, "pipe")
	if err := syscall.Mkfifo(pipe, 0o600); err != nil {
		t.Fatal(err)
	}
	for file, want := range map[string]bool{pipe: false, os.DevNull: true} {
		gitIn(t, env, repo, "config", "core.excludesFile", file)
		got := slices.ContainsFunc(ignoreInGit(env, repo, []string{".vscode"}), func(kv string) bool { return strings.Contains(kv, "includeIf") })
		if got != want {
			t.Errorf("with %s: ignored %v, want %v", file, got, want)
		}
	}
}

// Through the real wall, "git add -A" and "git stash -u" work in a project
// that has none of the names srt protects. On Linux they are devices in the
// wall, git refused the first and staged nothing (found 2026-12-26 on 0.7.4).
// The project's own .mcp.json, which the wall covers too, is still added.
func TestRealSrtGitAddsAll(t *testing.T) {
	w, here := realWall(t)
	if !here {
		return
	}
	dir := realTemp(t)
	repo, tmp := filepath.Join(dir, "repo"), filepath.Join(dir, "tmp")
	if err := os.Mkdir(tmp, 0o700); err != nil {
		t.Fatal(err)
	}
	put(t, repo, "a.txt", ".mcp.json")
	env := append(without(os.Environ(), "TMPDIR"), "TMPDIR="+tmp)
	gitIn(t, env, repo, "init", "-q")
	script := `git add -A && git diff --cached --name-only && git -c user.name=t -c user.email=t@t commit -qm m && ` +
		`echo x > b.txt && git -c user.name=t -c user.email=t@t stash -u -q && git status --short && echo stashed`
	args, _, err := w.Command(filepath.Join(dir, "wall"), Spec{Level: Copy, Dir: repo, Keep: []string{tmp}}, []string{"/bin/sh", "-c", script})
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(args[0], args[1:]...)
	cmd.Dir, cmd.Env = repo, Environ(env)
	out, err := cmd.CombinedOutput()
	if err != nil || string(out) != ".mcp.json\na.txt\nstashed\n" {
		t.Errorf("git in the wall: %v\n%s", err, out)
	}
}
