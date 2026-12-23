package proctest

import (
	"os"
	"strconv"
	"strings"
)

// of reads pid's state letter from /proc/<pid>/stat: the field after the
// command name, which is in parentheses and may itself hold spaces and
// parentheses, so the last ")" ends it (proc(5)). Z is a zombie; X (dead)
// is a process on its way out, as good as gone.
func of(pid int) State {
	b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return Gone
	}
	return fromStat(string(b))
}

// fromStat is the state a /proc/<pid>/stat line says.
func fromStat(s string) State {
	i := strings.LastIndexByte(s, ')')
	if i < 0 {
		return Gone
	}
	f := strings.Fields(s[i+1:])
	if len(f) == 0 {
		return Gone
	}
	switch f[0] {
	case "Z":
		// The main thread's state: while the process has another thread
		// it has not ended (the rule of proctag.StatEnded, which this
		// package cannot import: proctag's own tests use it).
		if len(f) > 17 && f[17] != "0" && f[17] != "1" {
			return Running
		}
		return Zombie
	case "X", "x":
		return Gone
	}
	return Running
}

// args reads pid's command line from /proc/<pid>/cmdline: NUL-ended
// arguments (proc(5)).
func args(pid int) ([]string, Reading) {
	dir := "/proc/" + strconv.Itoa(pid) + "/"
	return argsFrom(func(name string) ([]byte, error) { return os.ReadFile(dir + name) })
}

// argsFrom reads one pid's command line through read (its "cmdline" and
// "stat" files), between two stats. exec.Cmd.Start can return before the
// child's exec is through (CI, 2026-12-20; Go 1.27, Linux 5.15): the child
// may still read as its parent, whose memory it shared as a vfork child,
// then read empty until load_elf_binary sets its arguments. On Linux 5.15
// stable, under load, a read right after Start found the parent 2775 times in
// 3000 and nothing 35 times. Read alone, the one looked like another process
// and the other like a gone one. The cmdline is taken as read only when
// neither stat says an exec may be under way and it is not empty: an exec
// may start and end between the reads, and an empty cmdline of a live
// process is either the middle of one or, before Linux 5.18, an exec with no
// argv, which nothing here starts.
func argsFrom(read func(name string) ([]byte, error)) ([]string, Reading) {
	phase := func() phase {
		b, err := read("stat")
		if err != nil {
			return noArgs
		}
		return phaseOf(string(b))
	}
	before := phase()
	if before == noArgs {
		return nil, NotRead
	}
	b, err := read("cmdline")
	if err != nil {
		return nil, NotRead
	}
	after := phase()
	if after == noArgs {
		return nil, NotRead
	}
	var a []string
	if len(b) > 0 {
		a = strings.Split(strings.TrimSuffix(string(b), "\x00"), "\x00")
	}
	if before == execing || after == execing || len(b) == 0 {
		return a, InExec
	}
	return a, Read
}

// What a process's stat says of its command line.
type phase int

const (
	// noArgs: gone, a zombie, exiting, or a kernel thread.
	noArgs phase = iota
	// execing: it may be in an exec that has not made its new image yet.
	execing
	// settled: no exec under way.
	settled
)

// Linux's task flags (include/linux/sched.h) and the stat fields read
// (proc(5), numbered from 1; fields after the command name, from the state
// at 3, are split off the last ")").
const (
	pfExiting     = 0x4        // PF_EXITING: on its way out, its memory going
	pfForkNoExec  = 0x40       // PF_FORKNOEXEC: forked, not exec'd yet
	pfKthread     = 0x00200000 // PF_KTHREAD: a kernel thread, which has no memory of its own
	statFlags     = 9
	statStartCode = 26
	statEndCode   = 27
)

// phaseOf reads a stat line. A kernel thread and an exiting process have no
// command line. A process forked and not exec'd yet (PF_FORKNOEXEC, which
// begin_new_exec clears only after it has given the process its new memory)
// may be in an exec, as is one whose startcode and endcode are still 0: a new
// image has them set by load_elf_binary only after create_elf_tables set its
// arguments (Linux 5.15 and 6.x). A process whose memory this user may not see
// has them read 1 (do_task_stat), and its flags still read.
func phaseOf(line string) phase {
	if fromStat(line) != Running {
		return noArgs
	}
	f := strings.Fields(line[strings.LastIndexByte(line, ')')+1:])
	field := func(n int) (uint64, bool) {
		if len(f) <= n-3 {
			return 0, false
		}
		v, err := strconv.ParseUint(f[n-3], 10, 64)
		return v, err == nil
	}
	flags, ok1 := field(statFlags)
	start, ok2 := field(statStartCode)
	end, ok3 := field(statEndCode)
	switch {
	case !ok1 || !ok2 || !ok3:
		return noArgs
	case flags&(pfExiting|pfKthread) != 0:
		return noArgs
	case flags&pfForkNoExec != 0, start == 0 && end == 0:
		return execing
	}
	return settled
}
