//go:build unix

// Package testchild makes a hung test diagnosable when the hang is in a
// process the test started, such as a control or a runner.
//
// When a test binary reaches its -timeout, Go prints the goroutines of the
// test binary only, and the lines a child wrote through t.Logf are lost with
// the test that never ended. So a hang inside a child left no trace (CI run
// 49647979417, 2026-12-15: 35 minutes in one test, and the dump showed only
// the test process). This package keeps a list of the children a test
// started. Shortly before the -timeout (Watch), or when a test that failed
// stops its children (Child.Quit), each child gets SIGQUIT. Go's runtime then
// writes every goroutine's stack to the child's stderr and ends it. While
// the timeout dump runs, Log writes a child's lines straight to stderr, so
// they reach the log even though the test that owns them never ends.
//
// Prepare starts a child in a process group of its own and with
// GOTRACEBACK=all, so the signal reaches every process in that group. On
// Linux, up and runner start themselves again inside a user namespace, and
// that child stays in the group; the parent alone would only print its own
// small wait.
//
// Only tests use it. It uses nothing of the module, so every package's tests
// may use it.
package testchild

import (
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

// Child is one process a test started and has not stopped yet.
type Child struct {
	tag     string
	pid     int
	drained <-chan struct{}
	log     string
	quit    sync.Once
}

var (
	mu       sync.Mutex
	children = map[*Child]struct{}{}
	// dumping is set once Dump starts: Log then writes to out.
	dumping atomic.Bool
	// out is where Dump and Log write; a test of this package sets it.
	out io.Writer = os.Stderr
	// outMu keeps lines from two children whole.
	outMu sync.Mutex
)

// Prepare readies cmd, before Start: a process group of its own, so a
// signal reaches the processes it starts in that group too, and
// GOTRACEBACK=all in its environment (os.Environ when cmd.Env is nil).
func Prepare(cmd *exec.Cmd) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.Setpgid = true
	if cmd.Env == nil {
		cmd.Env = os.Environ()
	}
	cmd.Env = append(cmd.Env, "GOTRACEBACK=all")
}

// Add lists a child started from a command Prepare readied. drained closes
// once everything the child writes has been read: its stderr reached EOF,
// or it exited when it writes to log, a file. log is "" when the child's
// lines go through Log. Remove the child once it has stopped.
func Add(tag string, pid int, drained <-chan struct{}, log string) *Child {
	c := &Child{tag: tag, pid: pid, drained: drained, log: log}
	mu.Lock()
	children[c] = struct{}{}
	mu.Unlock()
	return c
}

// Remove takes the child off the list.
func (c *Child) Remove() {
	mu.Lock()
	delete(children, c)
	mu.Unlock()
}

// Quit sends SIGQUIT to the child's process group: each Go process in it
// writes every goroutine's stack to its stderr and ends. A test that failed
// stops its children this way, so its log shows where they were. Only the
// first call signals.
func (c *Child) Quit() {
	c.quit.Do(func() {
		// Only a real process's group: 0 or 1 would reach this test's own
		// group or every process the user may signal.
		if c.pid > 1 {
			_ = syscall.Kill(-c.pid, syscall.SIGQUIT)
		}
	})
}

// Log writes one line a child wrote: through logf (a test's t.Logf), or,
// once Dump has started, straight to stderr, as the test that owns it may
// never end to print its log.
func Log(logf func(string, ...any), tag, line string) {
	if dumping.Load() {
		outMu.Lock()
		fmt.Fprintf(out, "[%s] %s\n", tag, line)
		outMu.Unlock()
		return
	}
	logf("[%s] %s", tag, line)
}

// Dump sends SIGQUIT to every child still listed and waits until each has
// written all it had. A child that writes to a file has the file copied out
// once it has exited. why says what led to the dump.
func Dump(why string) {
	dumping.Store(true)
	mu.Lock()
	list := make([]*Child, 0, len(children))
	for c := range children {
		list = append(list, c)
	}
	mu.Unlock()
	say := func(format string, a ...any) {
		outMu.Lock()
		fmt.Fprintf(out, format, a...)
		outMu.Unlock()
	}
	say("testchild: %s: SIGQUIT to %d child process(es), for their goroutine stacks\n", why, len(list))
	for _, c := range list {
		say("testchild: %s, pid %d\n", c.tag, c.pid)
		c.Quit()
	}
	for _, c := range list {
		<-c.drained
		if c.log != "" {
			b, _ := os.ReadFile(c.log)
			say("testchild: %s (pid %d) wrote to %s:\n%s\n", c.tag, c.pid, c.log, b)
		}
		say("testchild: %s (pid %d) has ended\n", c.tag, c.pid)
	}
}

// Watch arms Dump to run a little before the test binary's -timeout, as Go
// itself then prints only the test binary's stacks. Call it in TestMain,
// after flag.Parse, before m.Run. With no -timeout it does nothing.
//
// It is the one wall-clock timer of a test run, and it has a cost: SIGQUIT
// ends the children, so a run that would have ended in its last Lead
// seconds fails instead. Go gives no later moment: its -timeout panics and
// exits at once, and a Go process has no signal that prints its stacks and
// goes on. So the lead is kept short, at most 15 seconds of a 40-minute
// run; a run that close to its -timeout is a failure waiting to happen.
func Watch() {
	f := flag.Lookup("test.timeout")
	if f == nil {
		return
	}
	g, ok := f.Value.(flag.Getter)
	if !ok {
		return
	}
	d, _ := g.Get().(time.Duration)
	if d <= 0 {
		return
	}
	lead := Lead(d)
	time.AfterFunc(d-lead, func() {
		Dump(fmt.Sprintf("the test binary's -timeout of %v ends the run in %v", d, lead))
	})
}

// Lead is how long before a -timeout of d Watch dumps: a hundredth of it,
// at least 5 seconds and at most 15, and never more than half of d. The
// dump itself takes a second or two: SIGQUIT, then each child's stacks (10
// seconds was ample for a control and a runner, 2026-12-16).
func Lead(d time.Duration) time.Duration {
	lead := min(max(d/100, 5*time.Second), 15*time.Second)
	return min(lead, d/2)
}
