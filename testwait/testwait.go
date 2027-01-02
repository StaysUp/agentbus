// Package testwait is the one way a test waits: for a condition or a
// channel, never for a span of wall-clock time.
//
// The rule (his ruling, 2026-12-05: a flaky test is a bug, and a longer
// timeout is not a fix): no test decides pass or fail by how long something
// took. A test waits for an event (a file, a record event, a channel, a
// condition it can read) and has no deadline of its own. A wait that never
// ends is ended by the test binary's -timeout, whose panic names the test.
// Time a test needs to move is a clock it controls, handed to the code it
// tests. TestNoWallClockWaits holds every test file to this.
package testwait

import (
	"fmt"
	"os"
	"time"
)

// NoServer is the address of a server that is not there: every connection is
// refused. Nothing listens on port 1, and the system never gives it out, while
// the port of a server a test closed may go to the next one opened.
const NoServer = "http://127.0.0.1:1"

// TB is the part of testing.TB the waits use.
type TB interface {
	Helper()
	Name() string
}

// tick is how often Until reads its condition. It sets how soon a wait sees
// the condition, never whether the test passes.
const tick = 10 * time.Millisecond

// say is how often a long wait writes that it still waits, to stderr, so a
// run that ends at -timeout says what it waited for. It decides nothing.
const say = 30 * time.Second

// Until reads cond until it holds. It has no deadline.
func Until(t TB, what string, cond func() bool) {
	t.Helper()
	next := time.Now().Add(say)
	for !cond() {
		time.Sleep(tick)
		if time.Now().After(next) {
			fmt.Fprintf(os.Stderr, "%s: still waiting for %s\n", t.Name(), what)
			next = time.Now().Add(say)
		}
	}
}

// ForFile waits until something exists at path. A fake agent, a child
// process with no test of its own, waits for the test's release this way.
// It has no deadline: the test ends the fake when it ends, and a fake whose
// parent has gone (a runner the test stopped hard) stops waiting.
func ForFile(path string) {
	RepeatUntilFile(path, tick, func() {})
}

// parent is the process that started this one, read once as it starts: a
// wait that read it later, after that parent had gone, would read pid 1
// and never see it go.
var parent = os.Getppid()

// RepeatUntilFile calls f, then again every pace, until something exists at
// path, as a fake agent's tool loop goes on until the test lets it end. pace
// sets how often, never how long. Like ForFile, it stops once the parent
// process has gone.
func RepeatUntilFile(path string, pace time.Duration, f func()) {
	for {
		f()
		if _, err := os.Lstat(path); err == nil || parent <= 1 || os.Getppid() != parent {
			return
		}
		time.Sleep(pace)
	}
}

// Past waits until the wall clock has passed at: an instant the code under
// test set on the real clock, such as a deadline on a connection, which the
// kernel keeps and no test can move. It is never a span the test chose.
func Past(t TB, what string, at time.Time) {
	t.Helper()
	Until(t, what, func() bool { return time.Now().After(at) })
}

// Recv waits for a value from ch, or its close, and returns it. It has no
// deadline.
func Recv[T any](t TB, what string, ch <-chan T) T {
	t.Helper()
	v, _ := Recv2(t, what, ch)
	return v
}

// Recv2 is Recv that also says whether the value came from a send (true) or
// from the channel's close (false).
func Recv2[T any](t TB, what string, ch <-chan T) (T, bool) {
	t.Helper()
	tm := time.NewTicker(say)
	defer tm.Stop()
	for {
		select {
		case v, ok := <-ch:
			return v, ok
		case <-tm.C:
			fmt.Fprintf(os.Stderr, "%s: still waiting for %s\n", t.Name(), what)
		}
	}
}
