//go:build integration

package racetest

import (
	"fmt"
	"os"
	"os/exec"
	"testing"
)

// childEnv makes the test binary a child of this package's tests: "report"
// prints the GORACE it was given, "race" runs a data race and exits 0.
const childEnv = "ABTEST_RACETEST_CHILD"

func TestMain(m *testing.M) {
	switch os.Getenv(childEnv) {
	case "report":
		fmt.Print(os.Getenv(Var))
		os.Exit(0)
	case "race":
		racy()
		os.Exit(0)
	}
	Setenv()
	os.Exit(m.Run())
}

// racy writes one variable from two goroutines with nothing ordering them.
func racy() {
	x := 0
	done := make(chan struct{})
	go func() {
		x++
		close(done)
	}()
	x++
	<-done
	_ = x
}

// A child that inherits the environment Setenv set, and one handed an
// environment built by hand through Env, both get atexit_sleep_ms=0 with
// this process's other options.
func TestChildGetsTheSetting(t *testing.T) {
	want := os.Getenv(Var)
	if !Off(want) {
		t.Fatalf("TestMain's Setenv left GORACE=%q", want)
	}
	for name, env := range map[string][]string{
		"inherited": append(os.Environ(), childEnv+"=report"),
		"by hand":   Env([]string{childEnv + "=report"}),
	} {
		cmd := exec.Command(os.Args[0])
		cmd.Env = env
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if string(out) != want {
			t.Errorf("%s: the child got GORACE=%q, want %q", name, out, want)
		}
	}
}
