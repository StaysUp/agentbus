// Package racetest takes the race detector's exit pause out of the
// processes a test starts.
//
// A race-built program sleeps atexit_sleep_ms (1000 ms by default) when it
// exits with code 0. The gate runs with -race, and its fake agents, fake
// harnesses and stand-ins are the race-built test binary itself, so every
// one of them paused a second as it ended: about a third of cmd/agentbus's
// run (2026-12-09 tests and gate audit). Setenv sets atexit_sleep_ms=0 in
// GORACE and keeps every other option already there, so race checking stays
// on and a race in a child still ends it with the race exit code.
//
// Only tests use it: a package calls Setenv first in its TestMain, so every
// child that inherits the test's environment gets it, and Env adds it to an
// environment a test builds by hand. No product code reads or sets GORACE
// (TestOnlyTestsUseRacetest, cmd/agentbus/layers_test.go). It uses nothing of
// the module, so every package's tests may use it.
package racetest

import (
	"os"
	"strconv"
	"strings"
)

// Var is the race runtime's options variable.
const Var = "GORACE"

// option is the pause at a clean exit, in milliseconds.
const option = "atexit_sleep_ms"

// Value is the GORACE value v with atexit_sleep_ms=0 in place of any
// setting of its own. Every other option stays as written, in its order.
func Value(v string) string {
	var out []string
	for _, o := range options(v) {
		if o.name == option {
			continue
		}
		out = append(out, o.raw)
	}
	return strings.Join(append(out, option+"=0"), " ")
}

// Off says the GORACE value v turns the exit pause off: its last setting of
// atexit_sleep_ms, the one the runtime keeps, reads as the number 0.
func Off(v string) bool {
	off := false
	for _, o := range options(v) {
		if o.name == option {
			n, err := strconv.ParseInt(o.value, 10, 64)
			off = err == nil && n == 0
		}
	}
	return off
}

// opt is one option of a GORACE value: its text as written, its name, and
// its value without quotes.
type opt struct{ raw, name, value string }

// options splits a GORACE value as the race runtime's flag parser does
// (sanitizer_common's FlagParser, which tsan uses for GORACE): options are
// name=value, apart by any of space, comma, colon, tab, newline or carriage
// return; a value that starts with ' or " runs to the same quote and may
// hold separators. Text the runtime would refuse (a name with no =, an open
// quote) is kept as one option, so Value passes it on unchanged.
func options(v string) []opt {
	sep := func(c byte) bool {
		return c == ' ' || c == ',' || c == ':' || c == '\t' || c == '\n' || c == '\r'
	}
	var out []opt
	i := 0
	for {
		for i < len(v) && sep(v[i]) {
			i++
		}
		if i == len(v) {
			return out
		}
		start := i
		for i < len(v) && v[i] != '=' && !sep(v[i]) {
			i++
		}
		o := opt{name: v[start:i]}
		if i < len(v) && v[i] == '=' {
			i++
			if i < len(v) && (v[i] == '\'' || v[i] == '"') {
				q := v[i]
				if end := strings.IndexByte(v[i+1:], q); end >= 0 {
					o.value = v[i+1 : i+1+end]
					i += end + 2
				} else {
					o.value = v[i:]
					i = len(v)
				}
			} else {
				vs := i
				for i < len(v) && !sep(v[i]) {
					i++
				}
				o.value = v[vs:i]
			}
		}
		o.raw = v[start:i]
		out = append(out, o)
	}
}

// Setenv sets GORACE in this process's environment to Value of what it
// holds. This process keeps the setting it started with (the runtime reads
// GORACE once, at start); every child that inherits the environment gets the
// new one. Call it first in TestMain.
func Setenv() {
	os.Setenv(Var, Value(os.Getenv(Var)))
}

// Env is env with its GORACE set to Value of its own, or of this process's
// when env has none. It is for a child given an environment the test built
// by hand, which inherits nothing.
func Env(env []string) []string {
	cur := os.Getenv(Var)
	out := make([]string, 0, len(env)+1)
	for _, kv := range env {
		if k, v, _ := strings.Cut(kv, "="); k == Var {
			cur = v
			continue
		}
		out = append(out, kv)
	}
	return append(out, Var+"="+Value(cur))
}
