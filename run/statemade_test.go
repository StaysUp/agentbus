package run

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/staysup/agentbus/harness"
)

// Before a walled turn, the runner makes codex's installation_id and
// thread-writer-locks in the person's ~/.codex when they are missing: a
// walled codex fails at start without them, and on Linux the wall allows a
// state path only when it is there (t_456a96ac89f07f19, 2026-12-20). It
// never makes ~/.codex itself, never goes through a link, and leaves what is
// there as it is.
func TestMakeStateMakesWhatCodexNeedsToStart(t *testing.T) {
	home := t.TempDir()
	env := []string{"HOME=" + home}
	codex := filepath.Join(home, ".codex")
	made := func() []string { return makeState(harness.StateMade(env), harness.State(env)) }

	if got := made(); len(got) != 0 {
		t.Fatalf("made %q with no ~/.codex", got)
	}
	if _, err := os.Lstat(codex); err == nil {
		t.Fatal("~/.codex was made")
	}

	if err := os.Mkdir(codex, 0o700); err != nil {
		t.Fatal(err)
	}
	got := made()
	for _, want := range []string{".codex/installation_id", ".codex/thread-writer-locks"} {
		if !slices.Contains(got, want) {
			t.Errorf("did not make %s: %q", want, got)
		}
	}
	if fi, err := os.Lstat(filepath.Join(codex, "installation_id")); err != nil || !fi.Mode().IsRegular() || fi.Size() != 0 {
		t.Errorf("installation_id is not an empty file: %v %v", fi, err)
	}
	if fi, err := os.Lstat(filepath.Join(codex, "thread-writer-locks")); err != nil || !fi.IsDir() {
		t.Errorf("thread-writer-locks is not a folder: %v %v", fi, err)
	}

	// What is there stays as it is, and is not made again.
	if err := os.WriteFile(filepath.Join(codex, "installation_id"), []byte("theirs\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := made(); len(got) != 0 {
		t.Errorf("made %q again", got)
	}
	if b, _ := os.ReadFile(filepath.Join(codex, "installation_id")); string(b) != "theirs\n" {
		t.Errorf("installation_id was changed: %q", b)
	}

	// A link where the file goes is not followed.
	if err := os.Remove(filepath.Join(codex, "installation_id")); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(t.TempDir(), "elsewhere")
	if err := os.Symlink(target, filepath.Join(codex, "installation_id")); err != nil {
		t.Fatal(err)
	}
	made()
	if _, err := os.Lstat(target); err == nil {
		t.Error("made a file through a link")
	}

	// A ~/.codex that is a link gets nothing.
	home2 := t.TempDir()
	real := t.TempDir()
	if err := os.Symlink(real, filepath.Join(home2, ".codex")); err != nil {
		t.Fatal(err)
	}
	env2 := []string{"HOME=" + home2}
	if got := makeState(harness.StateMade(env2), harness.State(env2)); len(got) != 0 {
		t.Errorf("made %q through a linked ~/.codex", got)
	}

	// Nothing the wall's list does not hold: a turn of codex in its agent's
	// own home writes none of the person's ~/.codex (harness.StateOutside).
	home3 := t.TempDir()
	if err := os.Mkdir(filepath.Join(home3, ".codex"), 0o700); err != nil {
		t.Fatal(err)
	}
	env3 := []string{"HOME=" + home3}
	cx, _ := harness.Get("codex")
	if got := makeState(harness.StateMade(env3), harness.StateOutside(env3, cx.Info())); len(got) != 0 {
		t.Errorf("made %q outside the wall's list", got)
	}
}
