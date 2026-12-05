//go:build integration

package harness

import (
	"os"
	"path/filepath"
	"testing"
)

// The probe's login has three answers, from the status command's exit code
// alone: 0 yes, 1 no, anything else unknown. An entry with no status command
// reads unknown; a program not there is not installed, with no login.
func TestProbeLoginThreeValues(t *testing.T) {
	dir := t.TempDir()
	prog := filepath.Join(dir, "tool")
	if err := os.WriteFile(prog, []byte("#!/bin/sh\n[ \"$1\" = --version ] && { echo 'tool 1.2.3'; exit 0; }\nexit \"$STATUS\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	for status, want := range map[string]LoginState{"0": LoginYes, "1": LoginNo, "3": LoginUnknown} {
		env := func() []string { return []string{"STATUS=" + status} }
		r := Probe(t.Context(), Info{Name: "tool", Program: prog, StatusArgs: []string{"auth", "status"}}, nil, env)
		if !r.Installed || r.Version != "1.2.3" || r.Login != want {
			t.Errorf("status exit %s: %+v, want login %s", status, r, want)
		}
	}
	if r := Probe(t.Context(), Info{Name: "tool", Program: prog}, nil, nil); !r.Installed || r.Login != LoginUnknown {
		t.Errorf("no status command: %+v", r)
	}
	if r := Probe(t.Context(), Info{Name: "tool", Program: filepath.Join(dir, "none")}, nil, nil); r.Installed || r.Login != "" || r.Version != "" {
		t.Errorf("not installed: %+v", r)
	}
}
