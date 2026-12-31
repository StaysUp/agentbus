//go:build integration && linux

package reviewbox

import (
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// Each harness blocks on its own pipe until both are inside their mounts.
// The checkouts have deliberately writable modes on the host.
func TestReviewBoxParallel(t *testing.T) {
	t.Parallel()
	if bubblewrap() == "" {
		t.Skip("requires bubblewrap")
	}
	data, source, bin := t.TempDir(), t.TempDir(), t.TempDir()
	cli := filepath.Join(bin, "agent")
	if err := os.Symlink("/bin/sh", cli); err != nil {
		t.Fatal(err)
	}
	put := func(dir, text string) {
		if err := os.WriteFile(filepath.Join(dir, "marker"), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, dir := range []string{source, data, bin} {
		put(dir, "private")
	}
	var checkout, scratch [2]string
	for i := range checkout {
		path, err := os.MkdirTemp(data, "checkout-")
		if err != nil {
			t.Fatal(err)
		}
		checkout[i], scratch[i] = path, t.TempDir()
		put(path, []string{"first", "second"}[i])
		if err := os.Symlink(source, filepath.Join(path, "original")); err != nil {
			t.Fatal(err)
		}
	}
	var cmds [2]*exec.Cmd
	var gates [2]io.WriteCloser
	for i, path := range checkout {
		cmd := exec.CommandContext(t.Context(), cli, "-ec", `
			test "$PWD" = "$1"
			printf ready
			read -r go
			test ! -e "$2"
			test ! -e "$3"
			test ! -e "$4/marker"
			test ! -e "$5/marker"
			test ! -e original/marker
			test ! -e "/proc/1/root$4/marker"
			test ! -e "/proc/self/root$2"
			test ! -e /sys/class
			test ! -e /dev/mem
			if (echo changed > marker) 2>/dev/null; then exit 31; fi
			if (echo new > new-file) 2>/dev/null; then exit 32; fi
			if chmod 777 marker 2>/dev/null; then exit 33; fi
			cp marker "$6/result"
		`, "review", path, checkout[1-i], scratch[1-i], data, bin, scratch[i])
		cmd.Dir, cmd.Env = path, []string{"PATH=/bin:/usr/bin"}
		if err := Wrap(cmd, Spec{Scratch: scratch[i], Source: source, Protected: []string{data + "/marker"}}); err != nil {
			t.Fatal(err)
		}
		gate, err := cmd.StdinPipe()
		if err != nil {
			t.Fatal(err)
		}
		out, err := cmd.StdoutPipe()
		if err != nil {
			t.Fatal(err)
		}
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		cmds[i], gates[i] = cmd, gate
		t.Cleanup(func() {
			if cmd.ProcessState == nil {
				_ = gate.Close()
				_ = cmd.Wait()
			}
		})
		if _, err := io.ReadFull(out, make([]byte, len("ready"))); err != nil {
			t.Fatal("review did not reach the checkout")
		}
	}
	for _, gate := range gates {
		if _, err := io.WriteString(gate, "go\n"); err != nil {
			t.Fatal(err)
		}
		_ = gate.Close()
	}
	for i, cmd := range cmds {
		if err := cmd.Wait(); err != nil {
			t.Fatal(err)
		}
		for _, path := range []string{checkout[i] + "/marker", scratch[i] + "/result"} {
			got, err := os.ReadFile(path)
			if err != nil || string(got) != []string{"first", "second"}[i] {
				t.Fatal("review read or changed the wrong checkout")
			}
		}
	}
}
