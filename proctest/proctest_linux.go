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
		return Zombie
	case "X", "x":
		return Gone
	}
	return Running
}

// args reads pid's command line from /proc/<pid>/cmdline: NUL-ended
// arguments (proc(5)). A zombie's reads empty.
func args(pid int) ([]string, bool) {
	b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/cmdline")
	if err != nil || len(b) == 0 {
		return nil, false
	}
	return strings.Split(strings.TrimSuffix(string(b), "\x00"), "\x00"), true
}
