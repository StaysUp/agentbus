//go:build darwin

package proctag

import (
	"encoding/binary"
	"os"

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
		turn, ws := tagOf(procArgsEnv(b))
		if turn == "" && ws == "" {
			continue
		}
		start := int64(k.Proc.P_starttime.Sec)*1e6 + int64(k.Proc.P_starttime.Usec)
		out = append(out, Proc{PID: pid, Start: start, Turn: turn, Workspace: ws})
	}
	return out, nil
}

// szomb is p_stat of a process that ended and was not reaped (sys/proc.h).
const szomb = 5

// procArgsEnv is the environment in a KERN_PROCARGS2 buffer: argc (a 32-bit
// int), the executable's path and NUL padding, argc arguments, then the
// environment, each NUL-terminated, up to an empty string or the end.
func procArgsEnv(b []byte) []string {
	if len(b) < 4 {
		return nil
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
		return nil
	}
	for len(b) > 0 && b[0] == 0 {
		b = b[1:]
	}
	for range argc {
		if _, ok := next(); !ok {
			return nil
		}
	}
	var env []string
	for {
		s, ok := next()
		if !ok || s == "" {
			return env
		}
		env = append(env, s)
	}
}
