//go:build darwin

package proctag

import (
	"encoding/binary"
	"os"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

// list reads kern.proc.all for each process's user, start time and state,
// then kern.procargs2 for the environment of each of this user's processes.
// The kernel answers procargs2 only for the caller's own user's processes
// (or for root), and the user is checked here too.
func list() ([]Proc, error) {
	kps, err := unix.SysctlKinfoProcSlice("kern.proc.all")
	if err != nil {
		return nil, ErrUnsupported
	}
	uid := uint32(os.Getuid())
	var out []Proc
	for i := range kps {
		k := &kps[i]
		if k.Eproc.Pcred.P_ruid != uid || k.Proc.P_stat == szomb {
			continue
		}
		pid := int(k.Proc.P_pid)
		b, err := unix.SysctlRaw("kern.procargs2", pid)
		if err != nil {
			continue
		}
		args, env := procArgs(b)
		turn, ws := tagOf(env)
		if turn == "" && ws == "" {
			continue
		}
		start := int64(k.Proc.P_starttime.Sec)*1e6 + int64(k.Proc.P_starttime.Usec)
		out = append(out, Proc{PID: pid, Start: start, Turn: turn, Workspace: ws, Within: withinOf(env), Args: args, Started: time.UnixMicro(start)})
	}
	return out, nil
}

// szomb is p_stat of a process that ended and was not reaped (sys/proc.h).
const szomb = 5

// procArgsEnv is the environment in a KERN_PROCARGS2 buffer (procArgs).
func procArgsEnv(b []byte) []string {
	_, env := procArgs(b)
	return env
}

// procArgs is the arguments and the environment in a KERN_PROCARGS2
// buffer: argc (a 32-bit int), the executable's path and NUL padding, argc
// arguments, then the environment, each NUL-terminated, up to an empty
// string or the end.
func procArgs(b []byte) (args, env []string) {
	if len(b) < 4 {
		return nil, nil
	}
	argc := int(binary.LittleEndian.Uint32(b))
	b = b[4:]
	next := func() (string, bool) {
		for i, c := range b {
			if c == 0 {
				s := string(b[:i])
				b = b[i+1:]
				return s, true
			}
		}
		return "", false
	}
	if _, ok := next(); !ok { // the executable's path
		return nil, nil
	}
	for len(b) > 0 && b[0] == 0 {
		b = b[1:]
	}
	for range argc {
		a, ok := next()
		if !ok {
			return nil, nil
		}
		args = append(args, a)
	}
	for {
		s, ok := next()
		if !ok || s == "" {
			return args, env
		}
		env = append(env, s)
	}
}

// signalAt sends sig to pid only while it still has start, its start time
// when it was read, read again right before kill: macOS has no pidfd, so
// only the moment between the two is left.
func signalAt(pid int, start int64, sig syscall.Signal) error {
	k, err := unix.SysctlKinfoProc("kern.proc.pid", pid)
	if err != nil || k.Proc.P_pid != int32(pid) || k.Proc.P_stat == szomb ||
		int64(k.Proc.P_starttime.Sec)*1e6+int64(k.Proc.P_starttime.Usec) != start {
		return errGone
	}
	return syscall.Kill(pid, sig)
}
