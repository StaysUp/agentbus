//go:build integration

package wall

// How an adapter is put to the tests of the box. Every test that calls
// realWall holds whatever adapter this build has (New) to the contract, by
// what a command in its box did, read back from outside it: a second adapter
// is put to them all by answering it there.

import (
	"context"
	"os"
	"os/exec"
	"runtime"
	"testing"

	"github.com/staysup/agentbus/wall/walltest"
)

// box is an adapter with the one probe its boxes are built from.
type box struct {
	Adapter
	tested Result
}

// wrap builds the box of s, with its files in the folder files, as the runner
// does: env is the turn's own environment. The command is ready to start, and
// the handle is closed as the test ends.
func (b box) wrap(t *testing.T, files string, s Spec, env, argv []string) (Handle, *exec.Cmd) {
	t.Helper()
	if err := os.MkdirAll(files, 0o700); err != nil {
		t.Fatal(err)
	}
	s.Files, s.Network = files, NetworkOpen
	h, err := b.Wrap(b.tested, s, env, argv)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { h.Close() })
	args, env, dir := h.Command()
	cmd := exec.Command(args[0], args[1:]...)
	cmd.Env, cmd.Dir = env, dir
	return h, cmd
}

// realWall is the box as it is on this machine: skipped where srt is missing
// or cannot wall (a sandboxed shell refuses a nested one), unless
// AGENTBUS_WALL_REQUIRED is set.
func realWall(t *testing.T) (box, bool) {
	t.Helper()
	if !walltest.Beside(t) {
		return box{}, false
	}
	platformTools(t)
	required := os.Getenv("AGENTBUS_WALL_REQUIRED") != ""
	look := realLook(t)
	if _, err := exec.LookPath(Engine); err != nil && walltest.Root() == "" {
		if required {
			t.Fatal("srt is not on PATH")
		}
		t.Skip("srt is not on PATH")
	}
	a := New(look)
	probed := a.Probe(context.Background(), os.Environ())
	if probed.Problem != "" {
		if required {
			t.Fatalf("srt on %s: %+v", runtime.GOOS, probed)
		}
		t.Skipf("srt on %s: %s (a sandboxed shell refuses a nested one)", runtime.GOOS, probed.Problem)
	}
	w, err := Find(look)
	if err != nil {
		t.Fatal(err)
	}
	if !walltest.From(w.Root) {
		t.Fatalf("the wall is from %q, want a bundle in %q", w.Root, walltest.Root())
	}
	return box{a, probed}, true
}
