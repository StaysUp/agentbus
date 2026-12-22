//go:build integration

package main

import (
	"errors"
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/staysup/agentbus/proctag"
)

// The test binary started as an agent with none of the fake's instructions
// fails at once, saying why, rather than run the package's tests as the
// turn's agent (12-07: a test that named the fake's settings with the
// AGENTBUS_ prefix, which a turn drops, held its turn 33 minutes).
func TestFakeAgentWithNoInstructionsFailsFast(t *testing.T) {
	t.Parallel()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(self, "-p", "--output-format", "json", "hello")
	cmd.Env = append([]string{"PATH=" + os.Getenv("PATH"), "HOME=" + t.TempDir(), guardChildEnv + "=1"}, proctag.From(ownEnv(t).Environ())...)
	out, err := cmd.CombinedOutput()
	var ee *exec.ExitError
	if !errors.As(err, &ee) || ee.ExitCode() != 3 || !strings.Contains(string(out), "ABTEST_FAKE_AGENT") {
		t.Fatalf("the fake with no instructions: %v\n%s\nwant exit 3 naming ABTEST_FAKE_AGENT", err, out)
	}
	// The test binary's own flags are still a test run.
	for _, args := range [][]string{{"-test.run=X", "-test.v"}, {"-test.count", "1", "-update-launch"}, {}} {
		if !testRunArgs(args) {
			t.Errorf("%q read as an agent's arguments", args)
		}
	}
	for _, args := range [][]string{{"-p", "hi"}, {"exec", "--json"}, {"-test.v", "prompt"}} {
		if testRunArgs(args) {
			t.Errorf("%q read as a test run", args)
		}
	}
}
