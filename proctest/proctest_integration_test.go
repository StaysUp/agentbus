//go:build integration && (darwin || linux)

package proctest

import (
	"os/exec"
	"slices"
	"testing"

	"github.com/staysup/agentbus/testwait"
)

// A child reads running while it runs, a zombie once it ended and before it
// is reaped, and gone once reaped: the three states the tree tests tell
// apart, read with no ps.
func TestOfChildLifecycle(t *testing.T) {
	c := exec.Command("cat")
	in, err := c.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	pid := c.Process.Pid
	if s := Of(pid); s != Running {
		t.Errorf("a running child reads %s", s)
	}
	in.Close() // cat ends; nothing reaps it until Wait
	testwait.Until(t, "the child to be a zombie", func() bool { return Of(pid) == Zombie })
	if Alive(pid) {
		t.Error("a zombie reads as alive")
	}
	c.Wait()
	if s := Of(pid); s != Gone {
		t.Errorf("a reaped child reads %s", s)
	}
}

// Args reads the command line a child started with, and nothing once it is
// gone. cat reads a pipe the test holds, so it ends with the test.
func TestArgsOfChild(t *testing.T) {
	// "-" is standard input: cat reads the pipe, and runs until it closes.
	c := exec.Command("cat", "-u", "-")
	in, err := c.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { in.Close(); c.Wait() })
	if args, ok := Args(c.Process.Pid); !ok || !slices.Equal(args, c.Args) {
		t.Fatalf("Args = %q, %v; want %q", args, ok, c.Args)
	}
	in.Close()
	c.Wait()
	if args, ok := Args(c.Process.Pid); ok && slices.Equal(args, c.Args) {
		t.Fatalf("a reaped child's command line still reads %q", args)
	}
}
