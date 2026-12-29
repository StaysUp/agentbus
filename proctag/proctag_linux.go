//go:build linux

package proctag

import (
	"bytes"
	"errors"
	"os"
	"strconv"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

// list reads /proc: the owner of /proc/<pid> is the process's user, its
// environ is the environment it was started with (NUL-separated), and field
// 22 of its stat is its start time in clock ticks after boot (proc(5)).
func list() ([]Proc, error) {
	ents, err := os.ReadDir("/proc")
	if err != nil {
		return nil, ErrUnsupported
	}
	uid := uint32(os.Getuid())
	btime := bootTime()
	var out []Proc
	for _, e := range ents {
		pid, err := strconv.Atoi(e.Name())
		if err != nil {
			continue
		}
		dir := "/proc/" + e.Name()
		var st syscall.Stat_t
		if syscall.Stat(dir, &st) != nil || st.Uid != uid {
			continue
		}
		// The start time is read before and after the environment and the
		// command line, and the process is kept only when both agree: a
		// pid another process took between the reads is never given the
		// tag of the one that had it.
		start, ok := startAt(dir)
		if !ok {
			continue
		}
		from := dir
		b, err := os.ReadFile(from + "/environ")
		if err != nil || len(b) == 0 {
			if from = liveThread(dir); from == "" {
				continue // ended, or not this user's to read
			}
			if b, err = os.ReadFile(from + "/environ"); err != nil || len(b) == 0 {
				continue
			}
		}
		env := nulSplit(b)
		turn, ws := tagOf(env)
		if turn == "" && ws == "" {
			continue
		}
		cmdline, _ := os.ReadFile(from + "/cmdline")
		if again, ok := startAt(dir); !ok || again != start {
			continue
		}
		p := Proc{PID: pid, Start: start, Turn: turn, Workspace: ws, Within: withinOf(env), Args: nulSplit(cmdline)}
		if btime > 0 {
			p.Started = time.Unix(btime, 0).Add(time.Duration(start) * time.Second / userHZ)
		}
		out = append(out, p)
	}
	return out, nil
}

// userHZ is the unit of the start time in /proc/<pid>/stat: USER_HZ, which
// the kernel fixes at 100 for what it shows user space (proc(5),
// sysconf(_SC_CLK_TCK)).
const userHZ = 100

// bootTime is when the system booted, in seconds after the epoch: the
// btime line of /proc/stat. 0 when it cannot be read.
func bootTime() int64 {
	b, err := os.ReadFile("/proc/stat")
	if err != nil {
		return 0
	}
	for _, line := range strings.Split(string(b), "\n") {
		if v, ok := strings.CutPrefix(line, "btime "); ok {
			n, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64)
			if err == nil {
				return n
			}
		}
	}
	return 0
}

// liveThread is the folder of a thread of the process at dir that still runs
// where its main thread has exited, or "" where the main thread runs or none
// does. The kernel shows a process's environment and command line through
// its main thread, so once that one is gone only another thread's own files
// hold them (seen on Linux 5.15, 2026-12-23: /proc/<pid>/environ answers EACCES).
func liveThread(dir string) string {
	if state(dir) != "Z" {
		return ""
	}
	tasks, _ := os.ReadDir(dir + "/task")
	for _, e := range tasks {
		t := dir + "/task/" + e.Name()
		if s := state(t); s != "" && !strings.Contains("ZXx", s) {
			return t
		}
	}
	return ""
}

// state is the state letter in dir's stat, or "" when it cannot be read.
func state(dir string) string {
	b, err := os.ReadFile(dir + "/stat")
	if err != nil {
		return ""
	}
	i := strings.LastIndexByte(string(b), ')')
	f := strings.Fields(string(b[i+1:]))
	if i < 0 || len(f) == 0 {
		return ""
	}
	return f[0]
}

// startAt is the start time of the process at dir (/proc/<pid>), or false
// when it ended (StatEnded).
func startAt(dir string) (int64, bool) {
	stat, err := os.ReadFile(dir + "/stat")
	if err != nil {
		return 0, false
	}
	return startOf(string(stat))
}

// nulSplit is b's NUL-terminated strings: an environ or a cmdline.
func nulSplit(b []byte) []string {
	b = bytes.TrimRight(b, "\x00")
	if len(b) == 0 {
		return nil
	}
	return strings.Split(string(b), "\x00")
}

// startOf reads the start time, field 22, of a /proc/<pid>/stat line. The
// command sits in parentheses and may hold spaces or ')', so fields are
// counted after the last ')'. One that has ended (StatEnded)
// reads as not running.
func startOf(line string) (int64, bool) {
	i := strings.LastIndexByte(line, ')')
	if i < 0 {
		return 0, false
	}
	f := strings.Fields(line[i+1:])
	if len(f) < 20 || StatEnded(f[0], f[17]) {
		return 0, false
	}
	n, err := strconv.ParseInt(f[19], 10, 64)
	return n, err == nil
}

// signalAt sends sig to pid only while it still has start, its start time
// when it was read. A pidfd opened first holds the process: the start time
// read after it is that process's, and the signal through it reaches that
// process or none. Where pidfd_open is refused (before Linux 5.3, or by a
// seccomp filter), the start time is read again right before kill, which
// leaves only the moment between the two.
func signalAt(pid int, start int64, sig syscall.Signal) error {
	dir := "/proc/" + strconv.Itoa(pid)
	fd, err := unix.PidfdOpen(pid, 0)
	if err == nil {
		defer unix.Close(fd)
		if s, ok := startAt(dir); !ok || s != start {
			return errGone
		}
		return unix.PidfdSendSignal(fd, sig, nil, 0)
	}
	if errors.Is(err, unix.ESRCH) {
		return errGone
	}
	if s, ok := startAt(dir); !ok || s != start {
		return errGone
	}
	return syscall.Kill(pid, sig)
}
