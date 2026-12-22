package proctest

import (
	"bytes"
	"encoding/binary"

	"golang.org/x/sys/unix"
)

// of reads pid's kinfo_proc by sysctl (kern.proc.pid.<pid>). A pid with no
// process gives no record, which x/sys/unix returns as an error. p_stat SZOMB
// is a zombie (sys/proc.h).
func of(pid int) State {
	k, err := unix.SysctlKinfoProc("kern.proc.pid", pid)
	if err != nil || k == nil || int(k.Proc.P_pid) != pid {
		return Gone
	}
	if k.Proc.P_stat == szomb {
		return Zombie
	}
	return Running
}

// szomb is p_stat of a process that ended and was not reaped (sys/proc.h).
const szomb = 5

// args reads pid's command line by sysctl (kern.procargs2.<pid>, the bytes
// ps reads; allowed in a Copy turn's wall, macOS 13, 2026-12-20): argc as a
// 32-bit int, the executable's path, NUL padding, then argc arguments, each
// NUL-ended.
// A process in its exec is not told apart here: macOS has no reading of it
// in this package yet.
func args(pid int) ([]string, Reading) {
	b, err := unix.SysctlRaw("kern.procargs2", pid)
	if err != nil {
		return nil, NotRead
	}
	if a, ok := fromProcargs(b); ok {
		return a, Read
	}
	return nil, NotRead
}

// fromProcargs is the arguments of a kern.procargs2 buffer.
func fromProcargs(b []byte) ([]string, bool) {
	if len(b) < 4 {
		return nil, false
	}
	argc := int(binary.LittleEndian.Uint32(b))
	rest := b[4:]
	i := bytes.IndexByte(rest, 0) // the end of the executable's path
	if i < 0 {
		return nil, false
	}
	rest = bytes.TrimLeft(rest[i:], "\x00")
	out := make([]string, 0, argc)
	for len(out) < argc {
		j := bytes.IndexByte(rest, 0)
		if j < 0 {
			return nil, false
		}
		out = append(out, string(rest[:j]))
		rest = rest[j+1:]
	}
	return out, true
}
