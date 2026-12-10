//go:build integration && race

package racetest

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// The exit pause goes, race checking stays: a race in a child started with
// the setting still ends it with the race exit code (66 unless GORACE's
// exitcode says otherwise), so the test that started it fails.
func TestRaceInAChildStillFails(t *testing.T) {
	if !Off(os.Getenv(Var)) {
		t.Fatalf("TestMain's Setenv left GORACE=%q", os.Getenv(Var))
	}
	// As this process's GORACE comes, and with a log_path of its own (as a
	// CI might set one), which would send the report to a file.
	for name, gorace := range map[string]string{
		"as given": os.Getenv(Var),
		"log_path": os.Getenv(Var) + " log_path=" + filepath.Join(t.TempDir(), "race"),
	} {
		cmd := exec.Command(os.Args[0])
		cmd.Env = racyChildEnv(gorace)
		out, err := cmd.CombinedOutput()
		var exit *exec.ExitError
		if !errors.As(err, &exit) || exit.ExitCode() == 0 {
			t.Fatalf("%s: the racy child ended with %v, want a non-zero exit\n%s", name, err, out)
		}
		if !strings.Contains(string(out), "WARNING: DATA RACE") {
			t.Errorf("%s: the racy child reported no race:\n%s", name, out)
		}
	}
}

// racyChildEnv is the racy child's environment with GORACE gorace, its
// report sent to stderr whatever log_path gorace names: the runtime keeps
// an option's last setting.
func racyChildEnv(gorace string) []string {
	return Env(append(os.Environ(), childEnv+"=race", Var+"="+gorace+" log_path=stderr"))
}
