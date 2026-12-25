package harness

import (
	"math"
	"slices"
	"strconv"
	"testing"
)

func TestVersionToken(t *testing.T) {
	for in, want := range map[string]string{
		"2.1.318 (Claude Code)\n": "2.1.318",
		"codex-cli 0.164.0\n":     "0.164.0",
		"tool v1.2.3-beta.1":      "1.2.3-beta.1",
		"no version here":         "",
		"":                        "",
	} {
		if got := VersionToken(in); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
}

func TestProbeWithoutLookPathFindsNothing(t *testing.T) {
	for _, r := range ProbeAll(t.Context(), nil, nil) {
		if h, _ := Get(r.Name); h.Info().Program != "" {
			continue // found at its own path, not on PATH
		}
		if r.Installed || r.Version != "" || r.Login != "" {
			t.Fatalf("%+v", r)
		}
	}
}

// A probe of every harness in the registry, each command to its timeout,
// still ends within one probe interval, so a runner beats at least once per
// interval while its CLIs hang, and control never reads a healthy runner's
// report stale (queue.StaleAfter). A harness added past this needs the
// probe's commands run side by side, or a longer interval.
func TestProbeWorstFitsTheInterval(t *testing.T) {
	if w := ProbeWorst(); w >= ProbeEvery {
		t.Fatalf("the slowest probe takes %v, not less than the interval %v", w, ProbeEvery)
	}
}

func TestCleanModelIDsBoundsAndDeduplicatesRunnerReports(t *testing.T) {
	got := cleanModelIDs([]string{" gpt-6.3-astra ", "gpt-6.3-astra", "bad id", "", "grok-4.7"})
	if !slices.Equal(got, []string{"gpt-6.3-astra", "grok-4.7"}) {
		t.Fatalf("clean model IDs: %v", got)
	}
	many := make([]string, MaxReportedModels+5)
	for i := range many {
		many[i] = "model-" + strconv.Itoa(i)
	}
	if got := cleanModelIDs(many); len(got) != MaxReportedModels || got[0] != "model-0" || got[len(got)-1] != "model-499" {
		t.Fatalf("runner report is not bounded to %d IDs: len=%d last=%v", MaxReportedModels, len(got), got[len(got)-1])
	}
}

// A status command's readings that a report row could not carry are
// dropped one by one, so the runner's report is never refused for them.
func TestCleanPlan(t *testing.T) {
	var many []PlanReading
	for i := range MaxPlanReadings + 3 {
		many = append(many, PlanReading{Window: "w" + strconv.Itoa(i)})
	}
	got := cleanPlan(append([]PlanReading{
		{Window: "a", UsedPercent: 5}, {Window: "a", UsedPercent: 6}, {Window: "a b"}, {Window: "n", UsedPercent: math.NaN()},
		{Window: "big", UsedPercent: 1001}, {Window: "long", WindowMinutes: 366*24*60 + 1},
	}, many...))
	if len(got) != MaxPlanReadings || got[0].Window != "a" || got[0].UsedPercent != 5 || got[1].Window != "w0" {
		t.Fatalf("%+v", got)
	}
}

// A program is too old only when its harness names an oldest version and the
// program's own answer reads older. An answer that cannot be read refuses
// nothing, nor does a preview build's 0.0.0-<channel>-<n>.
func TestTooOld(t *testing.T) {
	oc, _ := Get("opencode")
	cl, _ := Get("claude")
	for _, tc := range []struct {
		info    Info
		version string
		want    bool
	}{
		{oc.Info(), "1.19.6", true},
		{oc.Info(), "2.0.0", false},
		{oc.Info(), "2.1.1", false},
		{oc.Info(), "10.0.0", false},
		{oc.Info(), "", false},
		{oc.Info(), "x.1", false},
		{oc.Info(), "0.0.0-beta-19507", false},
		{oc.Info(), "0.0.0-dev-1439", false},
		{oc.Info(), "0.0.0-beta-17236.2", false},
		{oc.Info(), "0.0.0", true},
		{cl.Info(), "1.0.0", false},
	} {
		if got := TooOld(tc.info, tc.version); got != tc.want {
			t.Errorf("TooOld(%s, %q) = %v, want %v", tc.info.Name, tc.version, got, tc.want)
		}
	}
}
