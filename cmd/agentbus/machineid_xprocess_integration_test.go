//go:build integration

package main

// One id per machine, across two processes: a real agentbus server and a
// real agentbus runner. The machine is named by the id it keeps in its data
// folder (con_...): its row, turns at once and remove take that id, and its
// runner's sign-in id (run_...) answers 404. Signed in again with the same
// data folder, it keeps its one row and its turns at once.

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/staysup/agentbus/runner"
)

func TestXProcOneIDPerMachine(t *testing.T) {
	t.Parallel()
	clock := filepath.Join(t.TempDir(), "clock")
	x := startServerEnv(t, []string{"AGENTBUS_TEST_CLOCK_SKEW_FILE=" + clock})
	home, folder := t.TempDir(), t.TempDir()
	type row struct {
		ID          string `json:"id"`
		Machine     string `json:"machine"`
		Name        string `json:"name"`
		Online      bool   `json:"online"`
		Capacity    int    `json:"capacity"`
		CapacitySet bool   `json:"capacity_set"`
		Folders     []struct {
			Runner string `json:"runner"`
		} `json:"folders"`
	}
	list := func() ([]row, string) {
		t.Helper()
		code, b := x.get("/api/v0/runners")
		var l struct {
			Runners []row `json:"runners"`
		}
		if code != 200 || json.Unmarshal(b, &l) != nil {
			t.Fatalf("GET /api/v0/runners: %d %s", code, b)
		}
		return l.Runners, string(b)
	}
	// stop ends a runner process and waits for it; its cleanup then finds
	// it ended.
	stop := func(cmd *exec.Cmd) {
		t.Helper()
		_ = cmd.Process.Signal(syscall.SIGTERM)
		_, _ = cmd.Process.Wait()
	}

	first := x.startRunnerAt(x.base, "box", home, folder)
	firstID := runner.SavedID(filepath.Join(stateOf(home), runnerState))
	rows, raw := list()
	if len(rows) != 1 || !strings.HasPrefix(rows[0].ID, "con_") || rows[0].Machine != rows[0].ID || len(rows[0].Folders) != 1 || rows[0].Folders[0].Runner != rows[0].ID {
		t.Fatalf("the machine: %s", raw)
	}
	machine := rows[0].ID
	if !strings.HasPrefix(firstID, "run_") || strings.Contains(raw, firstID) {
		t.Fatalf("sign-in id %q; the list: %s", firstID, raw)
	}
	if code, b := x.get("/api/v0/runners/" + machine); code != 200 {
		t.Fatalf("GET by the machine id: %d %s", code, b)
	}
	if code, b := x.do("PUT", "/api/v0/runners/"+machine+"/turns-at-once", map[string]any{"turns_at_once": 3}); code != 200 {
		t.Fatalf("turns at once by the machine id: %d %s", code, b)
	}
	for _, c := range []struct{ method, path string }{
		{"GET", "/api/v0/runners/" + firstID},
		{"PUT", "/api/v0/runners/" + firstID + "/turns-at-once"},
		{"POST", "/api/v0/runners/" + firstID + "/remove"},
	} {
		var body any
		if c.method == "PUT" {
			body = map[string]any{"turns_at_once": 2}
		}
		if code, b := x.do(c.method, c.path, body); code != 404 {
			t.Errorf("%s %s: %d %s, want 404", c.method, c.path, code, b)
		}
	}

	// Signed in again with the same data folder.
	stop(first)
	// As agentbus join does: the identity there is kept aside, and the
	// data folder, with the machine's id, stays.
	if err := os.Rename(filepath.Join(stateOf(home), runnerState), filepath.Join(home, runnerState+".replaced")); err != nil {
		t.Fatal(err)
	}
	second := x.startRunnerAt(x.base, "box", home, folder)
	secondID := runner.SavedID(filepath.Join(stateOf(home), runnerState))
	if secondID == firstID || secondID == "" {
		t.Fatalf("not signed in again: %q", secondID)
	}
	waitFor(t, "the machine listed once, by the new sign-in", func() bool {
		rows, _ := list()
		return len(rows) == 1 && rows[0].ID == machine && rows[0].Online && len(rows[0].Folders) == 1
	})
	rows, raw = list()
	if r := rows[0]; r.Capacity != 3 || !r.CapacitySet || strings.Contains(raw, firstID) || strings.Contains(raw, secondID) {
		t.Fatalf("after signing in again: %s, want one row of %s with its turns at once 3", raw, machine)
	}

	// Offline, it is removed by its machine id.
	if code, b := x.do("POST", "/api/v0/runners/"+machine+"/remove", nil); code != 409 {
		t.Fatalf("remove online: %d %s", code, b)
	}
	stop(second)
	moveClockOn(t, clock, 2*time.Minute)
	if code, b := x.do("POST", "/api/v0/runners/"+machine+"/remove", nil); code != 204 {
		t.Fatalf("remove by the machine id: %d %s", code, b)
	}
	if rows, raw := list(); len(rows) != 0 {
		t.Fatalf("after remove: %s", raw)
	}
}
