package gatecheck

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The gate runs the launch golden a second time with the temp folder at /tmp,
// as it is on Linux, so a mask of the temp folder that differs there fails on
// a Mac too (c86277a: the golden passed on the Mac and failed in CI).
func TestGateRunsTheLaunchGoldenAtTmp(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "..", "Makefile"))
	if err != nil {
		t.Fatal(err)
	}
	_, gate, ok := strings.Cut(string(b), "\ngate:\n")
	if !ok {
		t.Fatal("the Makefile has no gate target")
	}
	if end := strings.Index(gate, "\n\n"); end >= 0 {
		gate = gate[:end]
	}
	for _, line := range strings.Split(gate, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "TMPDIR=/tmp go test") && strings.Contains(line, "TestLaunchGolden") && strings.Contains(line, "./cmd/agentbus") {
			return
		}
	}
	t.Errorf("make gate does not run TestLaunchGolden with TMPDIR=/tmp:\n%s", gate)
}
