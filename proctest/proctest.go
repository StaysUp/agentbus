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

// Reading says how far Args could read a command line.
type Reading int

const (
	// NotRead: no command line, now or later: the process is gone, a
	// zombie, exiting or a kernel thread, or (on macOS) another user's.
	NotRead Reading = iota
	// Read: the command line the process runs with.
	Read
	// InExec: the process may be in the middle of an exec, so what was read
	// may be its parent's command line, or nothing, and not yet its own.
	// exec.Cmd.Start can return that early (CI, 2026-12-20). It is also what
	// a process that forked and never exec'd reads as, for as long as it
	// runs: what /proc shows cannot tell the two apart (Codex review,
	// 2026-12-20). Args never waits on it; a caller that started the process
	// with exec.Cmd waits for another reading, and a caller that did not
	// decides what an unsure reading means to it.
	InExec
)

func (r Reading) String() string {
	switch r {
	case Read:
		return "read"
	case InExec:
		return "in exec"
	}
	return "not read"
}

// Args is pid's command line and how far it could be read. It reads once
// and never waits. A test uses it to tell a process it started from another
// that took the same pid later. Not the environment: macOS leaves another
// process's environment out of what it gives (kern.procargs2, macOS 13,
// 2026-12-20).
func Args(pid int) ([]string, Reading) {
	if pid <= 0 {
		return nil, NotRead
	}
	return args(pid)
}
