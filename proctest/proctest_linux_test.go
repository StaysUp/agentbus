package proctest

import (
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// The state letter follows the last ")": a command name may hold spaces and
// parentheses of its own.
func TestFromStat(t *testing.T) {
	for _, c := range []struct {
		line string
		want State
	}{
		{"42 (cat) S 1 42 42 0 -1", Running},
		{"42 (cat) R 1 42 42 0 -1", Running},
		{"42 (cat) Z 1 42 42 0 -1", Zombie},
		{"42 (cat) X 1 42 42 0 -1", Gone},
		{"42 (a) Z (b) S 1 42 42 0 -1", Running},
		{"42 (a) S (b) Z 1 42 42 0 -1", Zombie},
		{"42 (cat", Gone},
		{"", Gone},
	} {
		if got := fromStat(c.line); got != c.want {
			t.Errorf("%q: %s, want %s", c.line, got, c.want)
		}
	}
}

// stat is a /proc/<pid>/stat line of a running process with the given
// flags, startcode and endcode, 52 fields in all. The field numbers are
// proc(5)'s, written out here rather than taken from the code under test.
func stat(flags, startCode, endCode string) string {
	f := []string{"42", "(c a)t)", "S"} // a command name with ")" and a space
	for n := 4; n <= 52; n++ {
		switch n {
		case 9:
			f = append(f, flags)
		case 26:
			f = append(f, startCode)
		case 27:
			f = append(f, endCode)
		default:
			f = append(f, strconv.Itoa(n)) // never 0 or 1, never a flag above
		}
	}
	return strings.Join(f, " ")
}

// readings feeds argsFrom one pid's files: each read takes the next reading,
// which must be of the file it names. A read past the last, or of the other
// file, fails the test.
type readings struct {
	t     *testing.T
	steps []reading
	n     int
}

// A reading of a file: "cmdline" or "stat", and what it holds, or none for a
// file that cannot be read.
type reading struct {
	file, text string
	none       bool
}

func (r *readings) read(name string) ([]byte, error) {
	if r.n >= len(r.steps) {
		r.t.Fatalf("read %s past the %d readings", name, len(r.steps))
	}
	s := r.steps[r.n]
	r.n++
	if s.file != name {
		r.t.Fatalf("reading %d: read %s, want %s", r.n, name, s.file)
	}
	if s.none {
		return nil, os.ErrNotExist
	}
	return []byte(s.text), nil
}

// The command line is read once, between two stats, and never waited on. It
// is read only when neither stat says an exec may be under way and it is not
// empty. exec.Cmd.Start can return in the middle of an exec (TestArgsOfChild
// on CI, 2026-12-20): a vfork child that still reads as its parent
// (PF_FORKNOEXEC), a new memory whose flag is not cleared yet, a new image
// with no arguments yet (cmdline empty, code fields 0), and an exec that
// starts and ends between the two stats. Each reads in exec, with what was
// read, never as read or gone. A fork that never execs reads in exec too: its
// stat is a vfork child's (Codex review, 2026-12-20). What has no command
// line reads not read: a zombie, a gone process, an exiting one, a kernel
// thread. Another user's process (code fields 1) is read as it is.
func TestArgsFromExec(t *testing.T) {
	const cat, parent = "cat\x00-u\x00-\x00", "agentbus\x00up\x00"
	st := func(s string) reading { return reading{file: "stat", text: s} }
	cmd := func(s string) reading { return reading{file: "cmdline", text: s} }
	loaded := st(stat("4194304", "187650781675520", "187650781700000"))
	forked := st(stat("4194368", "187650781675520", "187650781700000")) // PF_FORKNOEXEC
	newMemory := st(stat("4194368", "0", "0"))
	newImage := st(stat("4194304", "0", "0"))
	hidden := st(stat("4194304", "1", "1"))
	gone := reading{file: "stat", none: true}
	catArgs, parentArgs := []string{"cat", "-u", "-"}, []string{"agentbus", "up"}
	for _, c := range []struct {
		name  string
		steps []reading
		want  []string
		r     Reading
	}{
		{"loaded", []reading{loaded, cmd(cat), loaded}, catArgs, Read},
		{"vfork child", []reading{forked, cmd(parent), forked}, parentArgs, InExec},
		{"vfork child, image made after", []reading{forked, cmd(parent), loaded}, parentArgs, InExec},
		{"new memory, flag set", []reading{newMemory, cmd(""), newMemory}, nil, InExec},
		{"new image", []reading{newImage, cmd(""), newImage}, nil, InExec},
		{"image made between the reads", []reading{newImage, cmd(cat), loaded}, catArgs, InExec},
		{"exec between the stats", []reading{loaded, cmd(""), loaded}, nil, InExec},
		{"exec under way then gone", []reading{newImage, cmd(""), gone}, nil, NotRead},
		{"gone", []reading{gone}, nil, NotRead},
		{"gone before the cmdline", []reading{loaded, {file: "cmdline", none: true}}, nil, NotRead},
		{"zombie", []reading{st("42 (cat) Z 1 42 42 0 -1")}, nil, NotRead},
		{"exiting", []reading{st(stat("4194308", "0", "0"))}, nil, NotRead},
		{"kernel thread", []reading{st(stat("2129984", "0", "0"))}, nil, NotRead},
		{"short stat", []reading{st("42 (cat) S 1 42 42 0 -1")}, nil, NotRead},
		{"another user's", []reading{hidden, cmd(cat), hidden}, catArgs, Read},
		{"another user's, empty", []reading{hidden, cmd(""), hidden}, nil, InExec},
	} {
		r := &readings{t: t, steps: c.steps}
		got, rd := argsFrom(r.read)
		if rd != c.r || !slices.Equal(got, c.want) {
			t.Errorf("%s: argsFrom = %q, %s; want %q, %s", c.name, got, rd, c.want, c.r)
		}
		if r.n != len(c.steps) {
			t.Errorf("%s: read %d of %d readings", c.name, r.n, len(c.steps))
		}
	}
}

// This test's own process reads as read, with the command line it started
// with: the stat fields are where phaseOf reads them on this kernel.
func TestArgsOfSelf(t *testing.T) {
	if args, r := Args(os.Getpid()); r != Read || !slices.Equal(args, os.Args) {
		t.Errorf("Args(self) = %q, %s; want %q, read", args, r, os.Args)
	}
	for _, pid := range []int{0, -1, 1 << 30} {
		if args, r := Args(pid); r != NotRead || args != nil {
			t.Errorf("Args(%d) = %q, %s; want not read", pid, args, r)
		}
	}
}
