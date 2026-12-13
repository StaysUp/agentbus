package proctest

import "golang.org/x/sys/unix"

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
