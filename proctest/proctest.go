//go:build darwin || linux

// Package proctest reads a process's state for tests: running, a zombie, or
// gone. It reads the kernel directly (sysctl KERN_PROC on macOS, /proc on
// Linux) and never runs ps, which a Copy turn's wall does not allow, so the
// tests that use it pass inside the wall as outside it. It uses nothing of
// the module, so every package's tests may use it.
package proctest

// State is what the kernel says of a process.
type State int

const (
	// Gone: no process has the pid (it ended and was reaped).
	Gone State = iota
	// Running: the process exists and has not ended.
	Running
	// Zombie: the process ended and its parent has not reaped it yet.
	Zombie
)

func (s State) String() string {
	switch s {
	case Running:
		return "running"
	case Zombie:
		return "zombie"
	}
	return "gone"
}

// Of is pid's state. A pid the kernel cannot be asked about reads as gone.
func Of(pid int) State {
	if pid <= 0 {
		return Gone
	}
	return of(pid)
}

// Alive says pid names a process that has not ended: running, not a zombie
// and not gone.
func Alive(pid int) bool { return Of(pid) == Running }

// Args is the command line pid started with, and false when it cannot be
// read (the process is gone, or another user's). A test uses it to tell a
// process it started from another that took the same pid later. Not the
// environment: macOS leaves another process's environment out of what it
// gives (kern.procargs2, macOS 13, 2026-12-20). On Linux a process in the
// middle of exec reads as false for a moment, before its arguments are set,
// even after Go's Start has returned.
func Args(pid int) ([]string, bool) {
	if pid <= 0 {
		return nil, false
	}
	return args(pid)
}
