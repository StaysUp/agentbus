//go:build integration

package gatecheck

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Outside a git repository `git ls-files` lists nothing, and a `gofmt -l` with no
// files reads standard input. The gate must fail at once with a message instead.
// Standard input is empty here, so a gate that went on past the check fails
// later with other words: the test reads the words, not a time.
func TestGateFailsOutsideGitCheckout(t *testing.T) {
	if _, err := exec.LookPath("make"); err != nil {
		t.Skip("make is not installed")
	}
	makefile, err := os.ReadFile(filepath.Join("..", "..", "Makefile"))
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "Makefile"), makefile, 0o644); err != nil {
		t.Fatal(err)
	}

	cmd := exec.Command("make", "gate")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_CEILING_DIRECTORIES="+filepath.Dir(dir))
	out, err := cmd.CombinedOutput()

	var exit *exec.ExitError
	if !errors.As(err, &exit) {
		t.Fatalf("make gate should exit non-zero outside a git checkout, got %v:\n%s", err, out)
	}
	if !strings.Contains(string(out), "inside a git checkout") {
		t.Fatalf("make gate should say to run it inside a git checkout:\n%s", out)
	}
}
