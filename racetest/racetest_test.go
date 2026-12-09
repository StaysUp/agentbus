package racetest

import (
	"slices"
	"testing"
)

func TestValueKeepsOtherOptions(t *testing.T) {
	for _, c := range []struct{ in, want string }{
		{"", "atexit_sleep_ms=0"},
		{"halt_on_error=1", "halt_on_error=1 atexit_sleep_ms=0"},
		{"log_path=/tmp/r atexit_sleep_ms=1000 exitcode=9", "log_path=/tmp/r exitcode=9 atexit_sleep_ms=0"},
		{"  atexit_sleep_ms=5   atexit_sleep_ms=7 ", "atexit_sleep_ms=0"},
		{"atexit_sleep_ms=0", "atexit_sleep_ms=0"},
		// The runtime also splits on : and , (sanitizer FlagParser).
		{"atexit_sleep_ms=1000:exitcode=23", "exitcode=23 atexit_sleep_ms=0"},
		{"halt_on_error=1,atexit_sleep_ms=5", "halt_on_error=1 atexit_sleep_ms=0"},
		// A quoted value keeps its separators as written.
		{`log_path='a  b:c' atexit_sleep_ms=9`, `log_path='a  b:c' atexit_sleep_ms=0`},
		{`log_path="x,y"`, `log_path="x,y" atexit_sleep_ms=0`},
	} {
		got := Value(c.in)
		if got != c.want {
			t.Errorf("Value(%q) = %q, want %q", c.in, got, c.want)
		}
		if !Off(got) {
			t.Errorf("Off(Value(%q)) is false", c.in)
		}
	}
}

func TestOffReadsTheLastSetting(t *testing.T) {
	for v, want := range map[string]bool{
		"":                                    false,
		"atexit_sleep_ms=0":                   true,
		"atexit_sleep_ms=0 atexit_sleep_ms=1": false,
		"atexit_sleep_ms=1 atexit_sleep_ms=0": true,
		"atexit_sleep_ms=00":                  true, // the runtime reads a number
		"atexit_sleep_ms=0x":                  false,
		"halt_on_error=1":                     false,
		"atexit_sleep_ms=0:exitcode=23":       true,
		"atexit_sleep_ms=0,exitcode=23":       true,
		"exitcode=23:atexit_sleep_ms=1000":    false,
		"atexit_sleep_ms='0'":                 true,
	} {
		if got := Off(v); got != want {
			t.Errorf("Off(%q) = %v, want %v", v, got, want)
		}
	}
}

func TestEnvMergesTheChildsOwnOrThisProcesss(t *testing.T) {
	t.Setenv(Var, "halt_on_error=1")
	got := Env([]string{"PATH=/bin", "HOME=/h"})
	want := []string{"PATH=/bin", "HOME=/h", "GORACE=halt_on_error=1 atexit_sleep_ms=0"}
	if !slices.Equal(got, want) {
		t.Errorf("no GORACE of its own: %q, want %q", got, want)
	}
	got = Env([]string{"GORACE=exitcode=9 atexit_sleep_ms=1000", "PATH=/bin"})
	want = []string{"PATH=/bin", "GORACE=exitcode=9 atexit_sleep_ms=0"}
	if !slices.Equal(got, want) {
		t.Errorf("its own GORACE: %q, want %q", got, want)
	}
}
