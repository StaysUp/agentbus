//go:build integration

package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/staysup/agentbus/proctag"
	"github.com/staysup/agentbus/racetest"
)

// The launch fake records the environment its launcher gave it, before
// TestMain's racetest.Setenv adds the race setting. Started with no GORACE,
// its report holds none, so TestLaunchGolden's check of each fake still
// sees a launcher that dropped it.
func TestLaunchFakeReportsEnvironmentAsGiven(t *testing.T) {
	t.Parallel()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	cmd := exec.Command(self, "-p", "hello")
	cmd.Env = append([]string{"PATH=/usr/bin:/bin", "HOME=" + t.TempDir(), launchDirEnv + "=" + dir}, proctag.From(ownEnv(t).Environ())...)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("the launch fake: %v\n%s", err, out)
	}
	b, err := os.ReadFile(filepath.Join(dir, "0.json"))
	if err != nil {
		t.Fatal(err)
	}
	var rep fakeReport
	if err := json.Unmarshal(b, &rep); err != nil {
		t.Fatal(err)
	}
	for _, kv := range rep.Env {
		if strings.HasPrefix(kv, racetest.Var+"=") {
			t.Errorf("the fake was started with no %s, and reported %q", racetest.Var, kv)
		}
	}
}
