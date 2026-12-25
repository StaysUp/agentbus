//go:build integration

package main

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// agentbus is the wall's starter (wall.Start): run as "agentbus wall-start
// <command> [args...]" with the runner's stdout and stderr as descriptors 3
// and 4 and a pipe as 5, it puts them on its own, says so on the pipe and
// becomes the command; what it had as stdout and stderr gets nothing. A file
// execve refuses is one fixed line, and is never run by a shell. Without
// the descriptors it starts nothing and says nothing.
func TestAgentbusIsTheWallsStarter(t *testing.T) {
	t.Parallel()
	bin := agentbusBinary(t)
	dir := t.TempDir()
	type result struct {
		out, errOut, own, told string
		code                   int
	}
	run := func(handed bool, argv ...string) result {
		cmd := exec.Command(bin, append([]string{"wall-start"}, argv...)...)
		env := slices.DeleteFunc(ownEnv(t).Environ(), func(kv string) bool {
			return strings.HasPrefix(kv, "NODE_OPTIONS=") || strings.HasPrefix(kv, "AGENTBUS_WALL_ENV_NODE_OPTIONS=")
		})
		cmd.Env = append(env, "AGENTBUS_WALL_ENV_NODE_OPTIONS=--kept")
		var own bytes.Buffer
		cmd.Stdout, cmd.Stderr = &own, &own
		files := map[string]string{}
		if handed {
			for _, name := range []string{"out", "err", "told"} {
				f, err := os.Create(filepath.Join(dir, name))
				if err != nil {
					t.Fatal(err)
				}
				defer f.Close()
				files[name] = f.Name()
				cmd.ExtraFiles = append(cmd.ExtraFiles, f)
			}
		}
		err := cmd.Run()
		var exit *exec.ExitError
		res := result{own: own.String()}
		if errors.As(err, &exit) {
			res.code = exit.ExitCode()
		} else if err != nil {
			t.Fatal(err)
		}
		read := func(name string) string {
			b, _ := os.ReadFile(files[name])
			return string(b)
		}
		if handed {
			res.out, res.errOut, res.told = read("out"), read("err"), read("told")
		}
		return res
	}
	got := run(true, "/bin/sh", "-c", `echo "out $NODE_OPTIONS ${AGENTBUS_WALL_ENV_NODE_OPTIONS-unset}"; echo own words >&2; exit 5`)
	if got.out != "out --kept unset\n" || got.errOut != "own words\n" || got.own != "" || got.told != "\x01" || got.code != 5 {
		t.Errorf("a command that runs: %+v", got)
	}
	ran := filepath.Join(dir, "ran-by-a-shell")
	bad := filepath.Join(dir, "harness")
	if err := os.WriteFile(bad, []byte("echo ran > "+ran+"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	const fixed = "agentbus wall: the command could not start in the wall\n"
	if got = run(true, bad); got.out != "" || got.errOut != fixed || got.own != "" || got.code != 126 {
		t.Errorf("a file execve refuses: %+v", got)
	}
	if _, err := os.Stat(ran); !errors.Is(err, os.ErrNotExist) {
		t.Error("a file execve refuses was run by a shell")
	}
	if got = run(true, filepath.Join(dir, "gone")); got.errOut != fixed || got.own != "" || got.code != 127 {
		t.Errorf("a file that is not there: %+v", got)
	}
	never := filepath.Join(dir, "never")
	if got = run(false, "/bin/sh", "-c", ": > "+never); got.own != "" || got.code != 126 {
		t.Errorf("not handed the runner's output: %+v", got)
	}
	if _, err := os.Stat(never); !errors.Is(err, os.ErrNotExist) {
		t.Error("the command ran without the runner's output")
	}
}
