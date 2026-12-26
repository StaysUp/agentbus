//go:build integration && linux

package wall

import (
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// Through the real wall, "git add -A" and "git stash -u" take what the turn
// made and none of the names a wall put there, in a project that has none of
// the names srt protects. This turn's are devices, git refused the first and
// staged nothing (found 2026-12-26 on 0.7.4). Those of another turn, one that
// runs in the folder too or was killed there, are empty files, which git adds.
// The project's own .mcp.json, which the wall covers too, is still added.
func TestRealSrtGitAddsAll(t *testing.T) {
	w, here := realWall(t)
	if !here {
		return
	}
	for name, before := range map[string]func(t *testing.T, repo string, env []string, turn func(script string) *exec.Cmd){
		"alone": func(t *testing.T, repo string, env []string, _ func(string) *exec.Cmd) {
			gitIn(t, env, repo, "init", "-q")
		},
		"in a repo the turn makes": func(*testing.T, string, []string, func(string) *exec.Cmd) {},
		"beside another turn": func(t *testing.T, repo string, env []string, turn func(string) *exec.Cmd) {
			gitIn(t, env, repo, "init", "-q")
			other := turn("echo up; cat")
			end, err := other.StdinPipe()
			if err != nil {
				t.Fatal(err)
			}
			up, err := other.StdoutPipe()
			if err != nil {
				t.Fatal(err)
			}
			if err := other.Start(); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				end.Close()
				if err := other.Wait(); err != nil {
					t.Errorf("the other turn: %v", err)
				}
			})
			if _, err := io.ReadFull(up, make([]byte, len("up\n"))); err != nil {
				t.Fatalf("the other turn did not start: %v", err)
			}
			if _, err := os.Lstat(filepath.Join(repo, ".vscode")); err != nil {
				t.Fatalf("the other turn's wall left no name in the folder: %v", err)
			}
		},
		"after a turn killed there": func(t *testing.T, repo string, env []string, _ func(string) *exec.Cmd) {
			gitIn(t, env, repo, "init", "-q")
			put(t, repo, ".vscode", ".bashrc")
			for _, name := range []string{".vscode", ".bashrc"} {
				if err := os.Chmod(filepath.Join(repo, name), 0o444); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.Mkdir(filepath.Join(repo, ".claude"), 0o755); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			dir := realTemp(t)
			repo, tmp := filepath.Join(dir, "repo"), filepath.Join(dir, "tmp")
			if err := os.Mkdir(tmp, 0o700); err != nil {
				t.Fatal(err)
			}
			put(t, repo, "a.txt", ".mcp.json")
			env := append(without(os.Environ(), "TMPDIR"), "TMPDIR="+tmp)
			turn := func(script string) *exec.Cmd {
				t.Helper()
				args, _, err := w.Command(filepath.Join(t.TempDir(), "wall"), Spec{Level: Copy, Dir: repo, Keep: []string{tmp}}, []string{"/bin/sh", "-c", script})
				if err != nil {
					t.Fatal(err)
				}
				cmd := exec.Command(args[0], args[1:]...)
				cmd.Dir, cmd.Env = repo, Environ(env)
				return cmd
			}
			before(t, repo, env, turn)
			out, err := turn(`{ test -d .git || git init -q; } && git add -A && git diff --cached --name-only && ` +
				`git -c user.name=t -c user.email=t@t commit -qm m && ` +
				`echo x > b.txt && git -c user.name=t -c user.email=t@t stash -u -q && git status --short && echo stashed`).CombinedOutput()
			if err != nil || string(out) != ".mcp.json\na.txt\nstashed\n" {
				t.Errorf("git in the wall: %v\n%s", err, out)
			}
		})
	}
}
