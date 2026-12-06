//go:build integration

package main

// The wall probe through the stand-in, as a runner runs it at its start.
// The probe must hold on the machine that runs the test, whoever runs it.
// The stand-in holds the probe's denied folder by moving the folder aside
// while the probe's command runs (wall_standin_test.go). A folder mode
// does not refuse a write by root, so a test run as root once said each
// wall leaked, and the runner refused every Copy turn of the started
// process (issue 202, found 2026-12-05).

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/staysup/agentbus/wall"
)

func TestProbeHoldsWithTheStandIn(t *testing.T) {
	bins := standInDir(t)
	look := func(name string) (string, error) {
		p := filepath.Join(bins, name)
		if _, err := os.Stat(p); err == nil {
			return p, nil
		}
		return exec.LookPath(name)
	}
	env := append(os.Environ(), "PATH="+bins+string(os.PathListSeparator)+os.Getenv("PATH"))
	r := wall.Probe(context.Background(), look, env)
	if r.Problem != "" {
		t.Fatalf("the probe with the stand-in: %s", r.Problem)
	}
	if len(r.Levels) == 0 {
		t.Fatalf("the probe with the stand-in holds no level: %+v", r)
	}
}
