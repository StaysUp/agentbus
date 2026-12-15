package main

import (
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
)

// A test's own environment. Go refuses t.Parallel in a test that calls
// t.Setenv, since a process has one environment. So a test sets its
// variables here, and hands them on itself: to a service it starts in this
// process through config.getenv and config.environ (runServiceVendors), and
// to a process it starts through its exec.Cmd.Env (ownEnv(t).Environ()). The
// process's own environment is never changed, so tests that set different
// values run at the same time.
type testEnv struct {
	mu  sync.Mutex
	set map[string]string
}

// testEnvs holds each test's environment, by its *testing.T, from its first
// ownEnv to its end.
var testEnvs sync.Map

// ownEnv is t's own environment: the process's, with what t set over it.
// A subtest has its own, which starts empty: a subtest that sets a variable
// for a service its parent started sets it in its parent's.
func ownEnv(t testing.TB) *testEnv {
	t.Helper()
	if e, ok := testEnvs.Load(t); ok {
		return e.(*testEnv)
	}
	e, loaded := testEnvs.LoadOrStore(t, &testEnv{set: map[string]string{}})
	if !loaded {
		t.Cleanup(func() { testEnvs.Delete(t) })
	}
	return e.(*testEnv)
}

// Setenv sets k to v in this test's environment, as t.Setenv would in the
// process's: an empty v is a variable set to "", not one unset. A service
// already started reads the new value at its next read (a turn's start).
func (e *testEnv) Setenv(k, v string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.set[k] = v
}

// Getenv is os.Getenv over this test's environment.
func (e *testEnv) Getenv(k string) string {
	e.mu.Lock()
	v, ok := e.set[k]
	e.mu.Unlock()
	if ok {
		return v
	}
	return os.Getenv(k)
}

// Environ is os.Environ over this test's environment: the process's
// variables with each one this test set replaced, then those the process
// has not, in name order.
func (e *testEnv) Environ() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := slices.DeleteFunc(os.Environ(), func(kv string) bool {
		k, _, _ := strings.Cut(kv, "=")
		_, ok := e.set[k]
		return ok
	})
	keys := make([]string, 0, len(e.set))
	for k := range e.set {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		out = append(out, k+"="+e.set[k])
	}
	return out
}

// startT is start for a test: a service in this process that reads t's own
// environment (ownEnv) where c names none of its own.
func startT(t testing.TB, c config) (*service, error) {
	t.Helper()
	if c.getenv == nil {
		c.getenv = ownEnv(t).Getenv
	}
	if c.environ == nil {
		c.environ = ownEnv(t).Environ
	}
	return start(c)
}
