//go:build darwin

package run

import (
	"strconv"

	"golang.org/x/sys/unix"
)

// szomb is p_stat of a process that ended and was not reaped (sys/proc.h).
const szomb = 5

// readProcs reads macOS's process table from the kern.proc.all sysctl. Start
// times are microseconds since the epoch. A session id is a getsid call, so
// only processes started at minStart or later get one.
func readProcs(minStart int64) ([]proc, error) {
	kps, err := unix.SysctlKinfoProcSlice("kern.proc.all")
	if err != nil {
		return nil, err
	}
	out := make([]proc, 0, len(kps))
	for i := range kps {
		k := &kps[i]
		p := proc{pid: int(k.Proc.P_pid), ppid: int(k.Eproc.Ppid), sid: -1,
			start: int64(k.Proc.P_starttime.Sec)*1e6 + int64(k.Proc.P_starttime.Usec),
			ended: k.Proc.P_stat == szomb}
		if p.start >= minStart {
			if sid, err := unix.Getsid(p.pid); err == nil {
				p.sid = sid
			}
		}
		out = append(out, p)
	}
	return out, nil
}

// bootID names this boot of the system, for a saved tree (treefile.go): the
// start time of launchd, pid 1, which starts once per boot and keeps the
// time it was given when the clock changes. Read from the process table, as
// the tree is: a runner inside a turn in the box, up to 0.7.8, could not read
// kern.boottime or kern.bootsessionuuid (refused in a Copy wall, macOS 13,
// 2026-12-19). ""
// when it cannot be read; nothing is saved or matched then.
func bootID() string {
	k, err := unix.SysctlKinfoProc("kern.proc.pid", 1)
	if err != nil || k.Proc.P_pid != 1 {
		return ""
	}
	return strconv.FormatInt(int64(k.Proc.P_starttime.Sec)*1e6+int64(k.Proc.P_starttime.Usec), 10)
}
