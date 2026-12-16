//go:build integration

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/staysup/agentbus/logfile"
	"github.com/staysup/agentbus/testwait"
)

// Just after up comes back from another build, the built-in runner's last
// agent can end before any call to control has been answered. Then control
// still reads away (the takes that failed while up was gone) and a new build
// is on disk, both at once. The runner retires for the new build: that is
// the fact. Away is only what the failed takes left. (CI, 2026-12-12: it
// logged control_away, and TestRestartUpNewBuild waited for new_build until
// the binary's timeout.)
func TestRetireNamesTheNewBuildWhileControlStillReadsAway(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	if err := os.MkdirAll(filepath.Join(home, builtinDir), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, builtinDir, buildFile), []byte("new"), 0o600); err != nil {
		t.Fatal(err)
	}
	logPath := filepath.Join(home, "runner.log")
	lg, err := logfile.Open(logPath, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer lg.Close()
	s := &service{log: lg}
	c := config{home: home, builtin: &builtinRunner{build: "old", process: true}}
	retire := make(chan struct{})
	none := func() int { return 0 }
	away := func() time.Duration { return time.Second }
	go s.watchRetire(c, none, none, away, retire)
	testwait.Recv2(t, "the runner retires", retire)
	b, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), "runner.retiring why=new_build") {
		t.Fatalf("the runner retired, but not for the new build:\n%s", b)
	}
}
