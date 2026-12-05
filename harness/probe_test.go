package harness

import (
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
