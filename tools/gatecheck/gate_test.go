package gatecheck

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The gate runs the launch golden a second time with the temp folder at /tmp,
// as it is on Linux, so a mask of the temp folder that differs there fails on
// a Mac too (c86277a: the golden passed on the Mac and failed in CI). CI runs
// the gate in parts, and gate-rest is the part that runs it there.
func TestGateRunsTheLaunchGoldenAtTmp(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "..", "Makefile"))
	if err != nil {
		t.Fatal(err)
	}
	for _, target := range []string{"gate", "gate-rest"} {
		_, recipe, ok := strings.Cut(string(b), "\n"+target+":\n")
		if !ok {
			t.Errorf("the Makefile has no %s target", target)
			continue
		}
		if end := strings.Index(recipe, "\n\n"); end >= 0 {
			recipe = recipe[:end]
		}
		if !runsGoldenAtTmp(recipe) {
			t.Errorf("make %s does not run TestLaunchGolden with TMPDIR=/tmp:\n%s", target, recipe)
		}
	}
}

func runsGoldenAtTmp(recipe string) bool {
	for _, line := range strings.Split(recipe, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "TMPDIR=/tmp go test") && strings.Contains(line, "TestLaunchGolden") && strings.Contains(line, "./cmd/agentbus") {
			return true
		}
	}
	return false
}
