//go:build integration

package main

// A machine's labels set through the API, across two processes: a real
// agentbus server and a real agentbus runner. A label set through the API
// stays when a beat replaces the runner's -labels, and when the runner
// restarts with other -labels, and the record says who set it.

import (
	"bytes"
	"encoding/json"
	"net/http"
	"path/filepath"
	"slices"
	"syscall"
	"testing"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/jobs"
	"github.com/staysup/agentbus/runner"
)

func TestXProcLabelSetThroughTheAPIOutlivesBeatsAndARestart(t *testing.T) {
	t.Parallel()
	x := startServer(t)
	heard := x.follow()
	home := t.TempDir()
	x.runnerArgs = []string{"-labels", "agentbus,first"}
	first := x.startRunnerAt(x.base, "box", home)

	type row struct {
		ID        string   `json:"id"`
		Labels    []string `json:"labels"`
		LabelsSet []string `json:"labels_set"`
	}
	list := func() []row {
		t.Helper()
		code, b := x.get("/api/v0/runners")
		var l struct {
			Runners []row `json:"runners"`
		}
		if code != 200 || json.Unmarshal(b, &l) != nil {
			t.Fatalf("GET /api/v0/runners: %d %s", code, b)
		}
		return l.Runners
	}
	var machine string
	waitFor(t, "the machine listed with its runner's labels", func() bool {
		rows := list()
		if len(rows) == 1 && slices.Equal(rows[0].Labels, []string{"agentbus", "first"}) {
			machine = rows[0].ID
			return true
		}
		return false
	})

	if code, b := x.do("PUT", "/api/v0/runners/"+machine+"/labels/claude@2.1.358", nil); code != 200 {
		t.Fatalf("set the label: %d %s", code, b)
	}

	// A beat, with the runner's own token, that carries other labels: what
	// a runner restarted with other -labels sends.
	_, tok, ok := runner.SavedIdentity(filepath.Join(stateOf(home), runnerState))
	if !ok {
		t.Fatal("no saved runner identity")
	}
	beat, _ := json.Marshal(jobs.RunnerBeat{Labels: []string{"beaten"}, Protocol: jobs.ProtocolVersion})
	req, _ := http.NewRequest("POST", x.base+"/api/v0/runner/heartbeat", bytes.NewReader(beat))
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("the beat: %v %v", resp, err)
	}
	resp.Body.Close()
	// The runner's own beats go on meanwhile, so the flag's part of labels
	// is whichever beat came last.
	if r := list()[0]; !slices.Contains(r.Labels, "claude@2.1.358") || !slices.Equal(r.LabelsSet, []string{"claude@2.1.358"}) {
		t.Fatalf("after a beat: %+v", r)
	}

	// The runner restarts, with other -labels; its first beat replaces them.
	_ = first.Process.Signal(syscall.SIGTERM)
	_, _ = first.Process.Wait()
	x.runnerArgs = []string{"-labels", "agentbus,second"}
	x.runRunnerAt(x.base, "box", home)
	waitFor(t, "the restarted runner's labels", func() bool {
		return slices.Contains(list()[0].Labels, "second")
	})
	if r := list()[0]; r.ID != machine || !slices.Equal(r.Labels, []string{"agentbus", "claude@2.1.358", "second"}) || !slices.Equal(r.LabelsSet, []string{"claude@2.1.358"}) {
		t.Fatalf("after the restart: %+v", r)
	}

	// Who set it.
	var set []event.Event
	waitFor(t, "runner.label_set in the record", func() bool {
		set = nil
		for _, e := range heard() {
			if e.Kind == event.RunnerLabelSet {
				set = append(set, e)
			}
		}
		return len(set) > 0
	})
	if len(set) != 1 || set[0].Runner != machine || set[0].Label != "claude@2.1.358" || set[0].By == nil || set[0].By.Kind != event.ByPerson || set[0].By.KeyID == "" {
		t.Fatalf("runner.label_set: %+v by %+v", set, set[0].By)
	}
}
