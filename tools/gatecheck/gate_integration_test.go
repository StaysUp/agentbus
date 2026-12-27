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

// fastRaceSkip are the only packages make gate-fast leaves out of the race
// detector: SQLite's own code and its C library. Ours stay checked.
var fastRaceSkip = []string{"-gcflags=modernc.org/sqlite/...=-race=0", "-gcflags=modernc.org/libc/...=-race=0"}

// dryRun is what make would run for target and its variables, as make -n prints it.
func dryRun(t *testing.T, target ...string) []string {
	t.Helper()
	cmd := exec.Command("make", append([]string{"-n", "--no-print-directory"}, target...)...)
	cmd.Dir = filepath.Join("..", "..")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("make -n %s: %v\n%s", strings.Join(target, " "), err, out)
	}
	return strings.Split(strings.TrimSpace(string(out)), "\n")
}

// make gate-fast is make gate, but for SQLite's own code left out of the race
// detector in its one go test -race: every other command is the same, and the
// packages left out are exactly the two named. CI's Linux gate keeps the full
// check: ci.yml never runs gate-fast or leaves a package out, and the targets
// it runs do not read the skip.
func TestGateFastLeavesOnlySQLiteOut(t *testing.T) {
	if _, err := exec.LookPath("make"); err != nil {
		t.Skip("make is not installed")
	}
	gate, fast := dryRun(t, "gate"), dryRun(t, "gate-fast")
	if len(gate) != len(fast) {
		t.Fatalf("make gate runs %d commands and make gate-fast %d:\n%s\n---\n%s", len(gate), len(fast), strings.Join(gate, "\n"), strings.Join(fast, "\n"))
	}
	differ := 0
	for i := range gate {
		g, f := strings.Fields(gate[i]), strings.Fields(fast[i])
		if strings.Join(g, " ") == strings.Join(f, " ") {
			continue
		}
		differ++
		var skipped, rest []string
		for _, w := range f {
			if strings.Contains(w, "-race=0") || strings.HasPrefix(w, "-gcflags") {
				skipped = append(skipped, w)
			} else {
				rest = append(rest, w)
			}
		}
		if len(g) < 3 || g[0] != "go" || g[1] != "test" || g[2] != "-race" || strings.Join(rest, " ") != strings.Join(g, " ") {
			t.Errorf("make gate-fast changes more than the race test's skip:\n%s\n%s", gate[i], fast[i])
		}
		if strings.Join(skipped, " ") != strings.Join(fastRaceSkip, " ") {
			t.Errorf("make gate-fast leaves out %q, want only %q", skipped, fastRaceSkip)
		}
	}
	if differ != 1 {
		t.Errorf("%d commands of make gate-fast differ from make gate's, want the one go test -race", differ)
	}

	ci, err := os.ReadFile(filepath.Join("..", "..", ".github", "workflows", "ci.yml"))
	if err != nil {
		t.Fatal(err)
	}
	for _, word := range []string{"gate-fast", "RACE_SKIP", "-race=0", "gcflags", "GOFLAGS"} {
		if strings.Contains(string(ci), word) {
			t.Errorf("ci.yml names %s: CI keeps the full race check", word)
		}
	}
	for _, target := range [][]string{{"gate-rest"}, {"gate-group", "G=1"}} {
		if out := strings.Join(dryRun(t, target...), "\n"); !strings.Contains(out, "go test -race") || strings.Contains(out, "gcflags") {
			t.Errorf("make %s, which CI runs, must run the full race check:\n%s", strings.Join(target, " "), out)
		}
	}
	makefile, err := os.ReadFile(filepath.Join("..", "..", "Makefile"))
	if err != nil {
		t.Fatal(err)
	}
	for _, target := range []string{"gate-rest", "gate-group"} {
		_, recipe, ok := strings.Cut(string(makefile), "\n"+target+":\n")
		if !ok {
			t.Fatalf("the Makefile has no %s target", target)
		}
		if end := strings.Index(recipe, "\n\n"); end >= 0 {
			recipe = recipe[:end]
		}
		if strings.Contains(recipe, "RACE_SKIP") || strings.Contains(recipe, "-race=0") {
			t.Errorf("make %s, which CI runs, leaves packages out of the race detector:\n%s", target, recipe)
		}
	}
}
