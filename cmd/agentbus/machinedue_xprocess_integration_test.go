//go:build integration

package main

import (
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/staysup/agentbus/event"
)

// A client that only follows the stream learns of the machines as the Machines
// page shows them, across control and a separate runner process: one joined, its
// runner gone, and back when it asks again. None carries a code or a token.
func TestXProcStreamTellsOfMachines(t *testing.T) {
	t.Parallel()
	clock := filepath.Join(t.TempDir(), "clock")
	x := startServerEnv(t, []string{"AGENTBUS_TEST_CLOCK_SKEW_FILE=" + clock})
	heard := x.follow()

	home, folder := t.TempDir(), t.TempDir()
	box := x.startRunnerAt(x.base, "box", home, folder)
	f := x.folders()[0]
	tok := savedToken(t, home)

	// told is what the stream said of the machine, each as one line.
	told := func() []string {
		var out []string
		for _, e := range heard() {
			switch e.Kind {
			case event.RunnerEnrolled, event.RunnerGone, event.RunnerBack:
				if e.Runner != f.Machine {
					t.Errorf("%s names %q, want %s", e.Kind, e.Runner, f.Machine)
				}
				out = append(out, string(e.Kind))
			}
		}
		return out
	}
	want := []string{"runner.enrolled"}
	is := func(what string) {
		t.Helper()
		waitFor(t, what, func() bool { return len(told()) >= len(want) })
		if got := told(); !slices.Equal(got, want) {
			t.Fatalf("%s: the stream said %q, want %q", what, got, want)
		}
	}
	is("the machine joined")
	_ = box.Process.Signal(syscall.SIGTERM)
	_, _ = box.Process.Wait()
	moveClockOn(t, clock, 17*time.Minute)
	want = append(want, "runner.gone")
	is("the runner gone")
	// It runs again: back.
	x.runRunnerAt(x.base, "box", home, folder)
	want = append(want, "runner.back")
	is("the runner back")
	for _, e := range heard() {
		if b, _ := json.Marshal(e); strings.Contains(string(b), tok) || strings.Contains(string(b), "abe_") {
			t.Errorf("%s carries a code or a token", e.Kind)
		}
	}
}
