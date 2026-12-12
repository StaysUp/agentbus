//go:build integration

package main

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/staysup/agentbus/wall"
)

// The command itself, as a person runs it: on Linux it starts itself again
// in a user namespace, as up does, and says nothing of that on stderr. It
// runs claude's status command for its login line, fails on the wall it
// cannot build with no srt on PATH, and leaves nothing beside the data
// folder it did not make. A doctor that hangs is ended by the test binary's
// -timeout (testwait).
func TestDoctorProcess(t *testing.T) {
	bin := agentbusBinary(t)
	path := t.TempDir()
	if err := os.WriteFile(filepath.Join(path, "claude"), []byte("#!/bin/sh\nexit 0\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	parent := t.TempDir()
	home := filepath.Join(parent, "agentbus")
	cmd := exec.Command(bin, "doctor")
	cmd.Env = []string{"PATH=" + path, "HOME=" + t.TempDir(), "AGENTBUS_HOME=" + home}
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	err := cmd.Run()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 1 {
		t.Fatalf("%v, stderr %q:\n%s", err, errb.String(), out.String())
	}
	if errb.Len() != 0 {
		t.Fatalf("stderr: %q", errb.String())
	}
	for _, want := range []string{
		"ok    claude is on PATH: " + filepath.Join(path, "claude"),
		"ok    Claude Code is logged in here",
		"Copy ",
		"fail  a Copy turn (a new session's default) or a Sandbox turn cannot run here: " + wall.NotInstalled,
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("no %q in:\n%s", want, out.String())
		}
	}
	if entries, _ := os.ReadDir(parent); len(entries) != 0 {
		t.Fatalf("doctor left %v", entries)
	}
}
