//go:build integration

package harness

import (
	"os"
	"path/filepath"
	"strings"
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

// An entry that reads its status command (ReadStatus) gets both streams
// and the exit code, and its timeout is its own: the reading's login wins,
// and its plan readings stay only on a login of yes, cleaned.
func TestProbeReadStatus(t *testing.T) {
	dir := t.TempDir()
	prog := filepath.Join(dir, "tool")
	if err := os.WriteFile(prog, []byte("#!/bin/sh\n[ \"$1\" = --version ] && { echo 'tool 1.2.3'; exit 0; }\necho out; echo \"$ERR\" >&2; exit \"$STATUS\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	var seen []StatusOutput
	read := func(o StatusOutput) StatusReading {
		seen = append(seen, o)
		if strings.Contains(o.Stderr, "refused") {
			return StatusReading{Login: LoginIneligible, Plan: []PlanReading{{Window: "w"}}}
		}
		return StatusReading{Login: LoginYes, Plan: []PlanReading{{Window: "w", UsedPercent: 5}, {Window: "w", UsedPercent: 6}}}
	}
	info := Info{Name: "tool", Program: prog, StatusArgs: []string{"usage"}, ReadStatus: read, StatusTimeout: 2 * ProbeTimeout}
	r := Probe(t.Context(), info, nil, func() []string { return []string{"STATUS=1", "ERR=refused"} })
	if r.Login != LoginIneligible || r.Plan != nil {
		t.Fatalf("ineligible: %+v", r)
	}
	if len(seen) != 1 || seen[0] != (StatusOutput{Stdout: "out\n", Stderr: "refused\n", Code: 1}) {
		t.Fatalf("status output: %+v", seen)
	}
	r = Probe(t.Context(), info, nil, func() []string { return []string{"STATUS=0", "ERR="} })
	if r.Login != LoginYes || len(r.Plan) != 1 || r.Plan[0].UsedPercent != 5 {
		t.Fatalf("yes: %+v", r)
	}
}

// A status command's JSON reply longer than 4 KiB (many quota groups, long
// descriptions) reaches ReadStatus whole, so its readings are not lost.
func TestProbeStatusLongReply(t *testing.T) {
	dir := t.TempDir()
	prog := filepath.Join(dir, "tool")
	long := `{"command":{"data":{"description":"` + strings.Repeat("x", 6<<10) + `","groups":[{"buckets":[{"id":"gemini-weekly","window":"weekly","remaining_fraction":0.5}]}]}}}`
	if err := os.WriteFile(prog, []byte("#!/bin/sh\n[ \"$1\" = --version ] && { echo 'tool 1.2.3'; exit 0; }\nprintf '%s' \"$OUT\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	info := Info{Name: "tool", Program: prog, StatusArgs: []string{"usage", "--json"}, ReadStatus: readAgyUsage}
	r := Probe(t.Context(), info, nil, func() []string { return []string{"OUT=" + long} })
	if r.Login != LoginYes || len(r.Plan) != 1 || r.Plan[0].UsedPercent != 50 {
		t.Fatalf("%+v", r)
	}
}

// The probe keeps at most the bound of a command's stdout, however much it
// prints: os/exec copies with io.Copy, which skips Write when the writer
// has a ReadFrom.
func TestRunProbeCapsOutput(t *testing.T) {
	prog := filepath.Join(t.TempDir(), "tool")
	if err := os.WriteFile(prog, []byte("#!/bin/sh\nprintf '%s' \"$OUT\"\nprintf '%s' \"$OUT\" >&2\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	long := strings.Repeat("x", 6<<10)
	o := runProbe(t.Context(), func() []string { return []string{"OUT=" + long} }, ProbeTimeout, 4<<10, prog)
	if o.Code != 0 || len(o.Stdout) != 4<<10 || len(o.Stderr) != 4<<10 {
		t.Fatalf("stdout %d, stderr %d, code %d", len(o.Stdout), len(o.Stderr), o.Code)
	}
}
