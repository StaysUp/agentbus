//go:build integration

package wall

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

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
