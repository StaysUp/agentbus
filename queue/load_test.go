package queue

import (
	"testing"
	"time"

	"github.com/staysup/agentbus/harness"
)

func TestLoadReportCheck(t *testing.T) {
	n := func(v int64) *int64 { return &v }
	f := func(v float64) *float64 { return &v }
	for _, c := range []struct {
		name string
		load *LoadReport
		ok   bool
	}{
		{"none", nil, true},
		{"only a scope", &LoadReport{Scope: LoadHost}, true},
		{"all", &LoadReport{Scope: LoadCgroup, MemoryLimit: n(2), MemoryAvailable: n(0), CPUUtilization: f(1), MemoryStalled: f(0), CPUStalled: f(0.5)}, true},
		{"no scope", &LoadReport{MemoryLimit: n(2)}, false},
		{"another scope", &LoadReport{Scope: "pod"}, false},
		{"negative bytes", &LoadReport{Scope: LoadHost, MemoryAvailable: n(-1)}, false},
		{"a share over 1", &LoadReport{Scope: LoadHost, CPUUtilization: f(1.01)}, false},
		{"a share under 0", &LoadReport{Scope: LoadHost, MemoryStalled: f(-0.1)}, false},
	} {
		if msg := (Capabilities{Load: c.load}).Check(); (msg == "") != c.ok {
			t.Errorf("%s: %q, want ok %v", c.name, msg, c.ok)
		}
	}
}

// A newer load takes the last one's place, and is no change a client is told
// of (BeatAnswer.Changed, which records runner.reported). A report with none
// leaves none.
func TestLoadIsReplacedAndTellsNobody(t *testing.T) {
	q, _ := open(t)
	r := capsRunner(t, q, nil, &Capabilities{OS: "linux"})
	for i, available := range []int64{300, 200, 0} {
		c := &Capabilities{OS: "linux", CLIs: []harness.Report{row("claude", harness.LoginYes)}}
		if available > 0 {
			c.Load = &LoadReport{Scope: LoadHost, MemoryAvailable: &available}
		}
		a, err := q.RunnerBeat(r.ID, Beat{Generation: int64(i + 1), Report: c, Probed: true, ProbeEvery: time.Minute})
		if err != nil {
			t.Fatal(err)
		}
		if first := i == 0; a.Changed != first {
			t.Errorf("report %d: changed %v, want %v", i+1, a.Changed, first)
		}
		got := a.Runner.Caps.Load
		if (got != nil) != (available > 0) || (got != nil && *got.MemoryAvailable != available) {
			t.Errorf("report %d: control holds load %+v, want %d available (0: none)", i+1, got, available)
		}
	}
}
