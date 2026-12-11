//go:build linux

package proctag

import (
	"bytes"
	"os"
	"strconv"
	"strings"
	"syscall"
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
		b, err := os.ReadFile(dir + "/environ")
		if err != nil || len(b) == 0 {
			continue // ended, a zombie, or not this user's to read
		}
		turn, ws := tagOf(strings.Split(string(bytes.TrimRight(b, "\x00")), "\x00"))
		if turn == "" && ws == "" {
			continue
		}
		stat, err := os.ReadFile(dir + "/stat")
		if err != nil {
			continue
		}
		start, ok := startOf(string(stat))
		if !ok {
			continue
		}
		out = append(out, Proc{PID: pid, Start: start, Turn: turn, Workspace: ws})
	}
	return out, nil
}

// startOf reads the start time, field 22, of a /proc/<pid>/stat line. The
// command sits in parentheses and may hold spaces or ')', so fields are
// counted after the last ')'. A zombie, or a process on its way out (X),
// reads as not running.
func startOf(line string) (int64, bool) {
	i := strings.LastIndexByte(line, ')')
	if i < 0 {
		return 0, false
	}
	f := strings.Fields(line[i+1:])
	if len(f) < 20 || f[0] == "Z" || f[0] == "X" || f[0] == "x" {
		return 0, false
	}
	n, err := strconv.ParseInt(f[19], 10, 64)
	return n, err == nil
}
