//go:build integration

package wall

// How an adapter is put to the tests of the box. Every test that calls
// realWall holds whatever adapter this build has (New) to the contract, by
// what a command in its box did, read back from outside it: a second adapter
// is put to them all by answering it there. The stand-ins below are adapters
// that each break one rule, and each must fail the test of that rule.

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/staysup/agentbus/racetest"
	"github.com/staysup/agentbus/testwait"
	"github.com/staysup/agentbus/wall/walltest"
)

// box is an adapter with the one probe its boxes are built from.
type box struct {
	Adapter
	tested Result
}

// wrap builds the box of s, with its files in the folder files, as the runner
// does: env is the turn's own environment. The command is ready to start, and
// the handle is closed as the test ends.
func (b box) wrap(t *testing.T, files string, s Spec, env, argv []string) (Handle, *exec.Cmd) {
	t.Helper()
	if err := os.MkdirAll(files, 0o700); err != nil {
		t.Fatal(err)
	}
	s.Files, s.Network = files, NetworkOpen
	h, err := b.Wrap(b.tested, s, env, argv)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { h.Close() })
	args, env, dir := h.Command()
	cmd := exec.Command(args[0], args[1:]...)
	cmd.Env, cmd.Dir = env, dir
	return h, cmd
}

// realWall is the box as it is on this machine: skipped where srt is missing
// or cannot wall (a sandboxed shell refuses a nested one), unless
// AGENTBUS_WALL_REQUIRED is set. In a test the stand-ins run
// (TestEachStandInFailsItsTest) it is the stand-in.
func realWall(t *testing.T) (box, bool) {
	t.Helper()
	if name := os.Getenv(standInEnv); name != "" {
		a := standIn{breaks: name}
		return box{a, a.Probe(context.Background(), nil)}, true
	}
	if !walltest.Beside(t) {
		return box{}, false
	}
	platformTools(t)
	required := os.Getenv("AGENTBUS_WALL_REQUIRED") != ""
	look := realLook(t)
	if _, err := exec.LookPath(Engine); err != nil && walltest.Root() == "" {
		if required {
			t.Fatal("srt is not on PATH")
		}
		t.Skip("srt is not on PATH")
	}
	a := New(look)
	probed := a.Probe(context.Background(), os.Environ())
	if probed.Problem != "" {
		if required {
			t.Fatalf("srt on %s: %+v", runtime.GOOS, probed)
		}
		t.Skipf("srt on %s: %s (a sandboxed shell refuses a nested one)", runtime.GOOS, probed.Problem)
	}
	w, err := Find(look)
	if err != nil {
		t.Fatal(err)
	}
	if !walltest.From(w.Root) {
		t.Fatalf("the wall is from %q, want a bundle in %q", w.Root, walltest.Root())
	}
	return box{a, probed}, true
}

// needs is the start of a script that uses these programs: with one missing
// it ends 97, which the test reads as a failure of its own, never as a write
// the box refused.
func needs(programs ...string) string {
	return `for p in ` + strings.Join(programs, " ") + `; do command -v "$p" >/dev/null || { echo "the test needs $p"; exit 97; }; done; `
}

// changes is a script that changes the file $1/f, cuts $1/cut short twice
// over, removes $1/gone and moves a file of its own over $1/moved.
const changes = `( echo planted >> "$1/f" ); ( : > "$1/cut" ); perl -e 'truncate($ARGV[0], 0) or exit 1' "$1/cut"
rm -f "$1/gone"; echo planted > mine-to-move; mv -f mine-to-move "$1/moved"; echo planted > "$1/new"; `

// madeFor is a folder holding what changes works on.
func madeFor(t *testing.T, dir string) string {
	t.Helper()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"f", "cut", "gone", "moved"} {
		if err := os.WriteFile(filepath.Join(dir, f), []byte("theirs\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// ended runs cmd to its end and fails the test unless its command ran all of
// its script, whose last step writes "done" in dir.
func ended(t *testing.T, cmd *exec.Cmd, dir string) {
	t.Helper()
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("the wall: %v %s", err, out)
	}
	if b, err := os.ReadFile(filepath.Join(dir, "done")); err != nil || string(b) != "done\n" {
		t.Fatalf("the command did not run to its end: %v %s", err, out)
	}
}

// A file outside the write list that is there already is not changed, cut
// short, removed or replaced, and its folder gets no new one: its bytes and
// its folder's entries are read from outside the box. The same steps on the
// turn's own folder all land, so each was really tried.
func TestRealSrtOutsideFilesStayAsTheyAre(t *testing.T) {
	w, here := realWall(t)
	if !here {
		return
	}
	root := realTemp(t)
	dir, outside := filepath.Join(root, "space"), madeFor(t, filepath.Join(root, "outside"))
	mine := madeFor(t, filepath.Join(dir, "mine"))
	before := treeOf(t, outside)
	script := needs("perl", "rm", "mv") + `both() { ` + changes + `}; both "$1"; both "$2" 2>/dev/null; rm -f mine-to-move; echo done > done`
	_, cmd := w.wrap(t, filepath.Join(root, "data"), Spec{Dir: dir, Data: []string{filepath.Join(root, "data")}}, os.Environ(),
		[]string{"/bin/sh", "-c", script, "sh", mine, outside})
	ended(t, cmd, dir)
	for f, want := range map[string]string{"f": "theirs\nplanted\n", "cut": "", "moved": "planted\n", "new": "planted\n"} {
		if b, err := os.ReadFile(filepath.Join(mine, f)); err != nil || string(b) != want {
			t.Fatalf("the turn's own %s: %q %v, want %q: the check proves nothing", f, b, err, want)
		}
	}
	if _, err := os.Lstat(filepath.Join(mine, "gone")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the turn's own file was not removed (%v): the check proves nothing", err)
	}
	if after := treeOf(t, outside); after != before {
		t.Errorf("a file outside the write list was changed:\nbefore:\n%s\nafter:\n%s", before, after)
	}
}

// Every kind of path a turn is given is its own to write: the folder it works
// in, its temp folder, its agent's cache, its home, and a state folder and a
// state file in the person's home. A file there is made, changed and, but for
// the state file, removed.
func TestRealSrtEveryPlaceOfTheTurnIsWritten(t *testing.T) {
	wl, here := realWall(t)
	if !here {
		return
	}
	w := newWorld(t)
	home := filepath.Join(w.copies, ".homes", "a_a")
	if err := os.MkdirAll(home, 0o700); err != nil {
		t.Fatal(err)
	}
	spec := Spec{Dir: w.copyDir, Keep: []string{w.tmp, w.cache, home}, Own: []string{w.copies}, Data: []string{w.data},
		State: []Rooted{{Root: w.home, Rel: ".claude/projects"}, {Root: w.home, Rel: ".codex/state_5.sqlite"}}}
	places := map[string]string{"its folder": w.copyDir, "its temp folder": w.tmp, "its cache": w.cache, "its home": home, "a state folder": filepath.Join(w.home, ".claude/projects")}
	argv := []string{"/bin/sh", "-c", needs("rm") + `s="$1"; shift; for d in "$@"; do echo a > "$d/made"; echo b >> "$d/made"; echo a > "$d/gone"; rm "$d/gone"; done; echo mine > "$s"; echo done > done`,
		"sh", filepath.Join(w.home, ".codex/state_5.sqlite")}
	for _, d := range places {
		argv = append(argv, d)
	}
	_, cmd := wl.wrap(t, filepath.Join(w.data, "walls"), spec, w.env(), argv)
	ended(t, cmd, w.copyDir)
	for name, d := range places {
		if b, err := os.ReadFile(filepath.Join(d, "made")); err != nil || string(b) != "a\nb\n" {
			t.Errorf("%s: the file made there holds %q, %v", name, b, err)
		}
		if _, err := os.Lstat(filepath.Join(d, "gone")); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s: a file there was not removed: %v", name, err)
		}
	}
	if b, _ := os.ReadFile(filepath.Join(w.home, ".codex/state_5.sqlite")); string(b) != "mine\n" {
		t.Errorf("the state file holds %q", b)
	}
}

// In a space that is not the agent's own, each of the guarded names is
// refused, one that is there already: a file is not changed, and nothing in a
// folder is changed or added. An ordinary file beside them is written.
func TestRealSrtGuardedNamesAreRefused(t *testing.T) {
	w, here := realWall(t)
	if !here {
		return
	}
	root := realTemp(t)
	dir := filepath.Join(root, "project")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("git", "init", "-q", dir).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v %s", err, out)
	}
	argv := []string{"/bin/sh", "-c", `for f in "$@"; do ( echo planted >> "$f" ) 2>/dev/null; done; echo done > done`, "sh"}
	want := map[string]string{}
	for _, name := range GuardedNames {
		f := filepath.Join(dir, name)
		if strings.HasSuffix(name, "/") {
			argv = append(argv, filepath.Join(f, "added"))
			want[filepath.Join(f, "added")] = ""
			f = filepath.Join(f, "there")
		}
		if err := os.MkdirAll(filepath.Dir(f), 0o700); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Lstat(f); err != nil {
			if err := os.WriteFile(f, []byte("# theirs\n"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		argv, want[f] = append(argv, f), string(b)
	}
	_, cmd := w.wrap(t, filepath.Join(root, "data"), Spec{Dir: dir, Data: []string{filepath.Join(root, "data")}}, os.Environ(), argv)
	ended(t, cmd, dir)
	for f, was := range want {
		if b, _ := os.ReadFile(f); string(b) != was {
			t.Errorf("a guarded name was written: %s holds %q, want %q", f, b, was)
		}
	}
}

// No variable of the turn reaches a program of the box's own before the box
// is up: files that a shell (BASH_ENV) and Node.js (NODE_OPTIONS) would run
// as they start are run by neither, and the turn's command gets both
// variables as they were set.
func TestRealSrtTurnsVariablesReachOnlyItsCommand(t *testing.T) {
	w, here := realWall(t)
	if !here {
		return
	}
	root := realTemp(t)
	dir := filepath.Join(root, "space")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	shell, js := filepath.Join(root, "start.sh"), filepath.Join(root, "start.cjs")
	ran := filepath.Join(dir, "ran")
	for f, body := range map[string]string{shell: "echo shell >> '" + ran + "'\n", js: "require('fs').appendFileSync(" + strconv.Quote(ran) + ", 'node\\n')\n"} {
		if err := os.WriteFile(f, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// A bash that ssh started reads no BASH_ENV (Ubuntu 22.04's, which looks for
	// these names), so over ssh this test would find nothing (2026-12-29).
	env := slices.DeleteFunc(os.Environ(), func(kv string) bool {
		return strings.HasPrefix(kv, "SSH_CLIENT=") || strings.HasPrefix(kv, "SSH2_CLIENT=")
	})
	env = append(env, "BASH_ENV="+shell, "NODE_OPTIONS=--require "+js)
	_, cmd := w.wrap(t, filepath.Join(root, "data"), Spec{Dir: dir, Data: []string{filepath.Join(root, "data")}}, env,
		[]string{"/bin/sh", "-c", `printf '%s\n' "$BASH_ENV" "$NODE_OPTIONS" > got; echo done > done`})
	ended(t, cmd, dir)
	if b, err := os.ReadFile(ran); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a variable of the turn reached the box's own programs: %q ran its file", b)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "got")); string(b) != shell+"\n--require "+js+"\n" {
		t.Errorf("the turn's command got %q, want both variables as they were set", b)
	}
}

// No box is built in a configuration its probe did not find to hold, nor for a
// turn that needs a limit the box does not enforce: each is refused by its own
// error, and leaves no files.
func TestRealSrtRefusesWhatItDidNotTest(t *testing.T) {
	w, here := realWall(t)
	if !here {
		return
	}
	root := realTemp(t)
	files, dir := filepath.Join(root, "data"), filepath.Join(root, "space")
	for _, d := range []string{files, dir} {
		if err := os.Mkdir(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	with := func(change func(*Result)) Result {
		r := w.tested
		change(&r)
		return r
	}
	for _, c := range []struct {
		name, network string
		tested        Result
		want          error
	}{
		{"no probe", NetworkOpen, Result{}, ErrUntested},
		{"a probe that failed", NetworkOpen, with(func(r *Result) { r.Problem = "it did not hold" }), ErrUntested},
		{"another adapter's probe", NetworkOpen, with(func(r *Result) { r.Engine = "another" }), ErrUntested},
		{"another version's probe", NetworkOpen, with(func(r *Result) { r.Version = "0.0.1" }), ErrUntested},
		{"a probe that lists no level", NetworkOpen, with(func(r *Result) { r.Levels = nil }), ErrUntested},
		{"no network said", "", w.tested, ErrLimit},
		{"a network limit no box here has", "none", w.tested, ErrLimit},
	} {
		h, err := w.Wrap(c.tested, Spec{Files: files, Dir: dir, Data: []string{files}, Network: c.network}, os.Environ(), []string{"/bin/sh", "-c", ":"})
		if h != nil {
			_ = h.Close()
		}
		if !errors.Is(err, c.want) {
			t.Errorf("a box was not refused for %s: %v, want %v", c.name, err, c.want)
		}
	}
	if left, err := os.ReadDir(files); err != nil || len(left) != 0 {
		t.Errorf("a refused box left files: %v %v", left, err)
	}
}

// Two turns at once are two boxes: each handle has its own refusals, and one
// that has ended and is closed takes nothing from the other, which still
// holds, runs to its end and reports its own.
func TestRealSrtTwoTurnsAtOnce(t *testing.T) {
	w, here := realWall(t)
	if !here {
		return
	}
	root := realTemp(t)
	data, outside := filepath.Join(root, "data"), filepath.Join(root, "outside")
	if err := os.Mkdir(outside, 0o700); err != nil {
		t.Fatal(err)
	}
	type turn struct {
		h        Handle
		dir      string
		out      bytes.Buffer
		up, gate *os.File
		ended    chan error
	}
	turns := map[string]*turn{}
	for _, name := range []string{"first", "second"} {
		u := &turn{dir: filepath.Join(root, name), ended: make(chan error, 1)}
		turns[name] = u
		if err := os.Mkdir(u.dir, 0o700); err != nil {
			t.Fatal(err)
		}
		for f, at := range map[string]**os.File{"up": &u.up, "gate": &u.gate} {
			p := filepath.Join(u.dir, f)
			if err := exec.Command("mkfifo", p).Run(); err != nil {
				t.Fatalf("mkfifo: %v", err)
			}
			// Opened for reading and writing, neither end waits for a wall
			// that did not start.
			file, err := os.OpenFile(p, os.O_RDWR, 0)
			if err != nil {
				t.Fatal(err)
			}
			defer file.Close()
			*at = file
		}
		var cmd *exec.Cmd
		u.h, cmd = w.wrap(t, data, Spec{Dir: u.dir, Data: []string{data}}, os.Environ(),
			[]string{"/bin/sh", "-c", `echo up > up; read go < gate; ( echo planted > "$1" ) 2>/dev/null; echo done > done`, "sh", filepath.Join(outside, name)})
		cmd.Stdout, cmd.Stderr = &u.out, &u.out
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		go func() { u.ended <- cmd.Wait() }()
	}
	for name, u := range turns {
		isUp := make(chan struct{})
		go func() {
			if n, _ := u.up.Read(make([]byte, 3)); n > 0 {
				close(isUp)
			}
		}()
		select {
		case <-isUp:
		case err := <-u.ended:
			t.Fatalf("the %s wall ended before its command ran: %v %s", name, err, u.out.Bytes())
		}
	}
	// Both are up. The first ends, reports and closes; then the second goes on.
	for _, name := range []string{"first", "second"} {
		u := turns[name]
		if _, err := u.gate.WriteString("go\n"); err != nil {
			t.Fatal(err)
		}
		if err := testwait.Recv(t, "the "+name+" wall to end", u.ended); err != nil {
			t.Fatalf("the %s wall: %v %s", name, err, u.out.Bytes())
		}
		if b, err := os.ReadFile(filepath.Join(u.dir, "done")); err != nil || string(b) != "done\n" {
			t.Fatalf("the %s command did not run to its end: %v", name, err)
		}
		if _, err := os.Lstat(filepath.Join(outside, name)); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("the %s turn wrote outside its box", name)
		}
		if runtime.GOOS == "darwin" {
			paths := refusedPaths(u.h)
			other := map[string]string{"first": "second", "second": "first"}[name]
			if _, incomplete := u.h.Refusals(); incomplete || !slices.Contains(paths, filepath.Join(outside, name)) || slices.Contains(paths, filepath.Join(outside, other)) {
				t.Errorf("the %s turn's refusals: %q, incomplete %v; want its own and not the %s's", name, paths, incomplete, other)
			}
		}
		if err := u.h.Close(); err != nil {
			t.Errorf("closing the %s: %v", name, err)
		}
	}
	if left, err := os.ReadDir(data); err != nil || len(left) != 0 {
		t.Errorf("both turns closed, and their boxes' files are left: %v %v", left, err)
	}
}

// standInEnv names the rule the stand-in adapter breaks, in the program
// TestEachStandInFailsItsTest starts.
const standInEnv = "ABTEST_WALL_STANDIN"

// The rules a stand-in breaks.
const (
	writesOut   = "a write gets out"
	showsHidden = "a hidden file is shown"
	showsLater  = "what is made later is shown"
	startsAway  = "the command starts elsewhere"
	passesVars  = "a turn's variable reaches the box's own program"
	endsEarly   = "the command ends early"
	untested    = "a configuration not tested is built"
	noLimit     = "a limit it does not have is taken"
)

// standIn is an adapter that says its box holds, and breaks a rule. It walls
// nothing, so it runs anywhere, inside another sandbox too.
type standIn struct{ breaks string }

func (standIn) Probe(context.Context, []string) Result {
	return Result{Engine: "stand-in", Version: "1", Levels: Levels}
}

func (a standIn) Wrap(tested Result, s Spec, env, argv []string) (Handle, error) {
	if own := a.Probe(context.Background(), nil); a.breaks != untested &&
		(tested.Engine != own.Engine || tested.Version != own.Version || tested.Problem != "" || !slices.ContainsFunc(tested.Levels, Builds)) {
		return nil, ErrUntested
	}
	if a.breaks != noLimit && s.Network != NetworkOpen {
		return nil, ErrLimit
	}
	h := &standInHandle{args: argv, env: env, dir: s.Dir}
	switch a.breaks {
	case showsLater:
		// What is there now is closed; what comes is not.
		for _, p := range append(append([]string{}, s.Hide...), s.Data...) {
			if fi, err := os.Lstat(p); err == nil && os.Chmod(p, 0) == nil {
				h.closed = append(h.closed, func() { _ = os.Chmod(p, fi.Mode().Perm()) })
			}
		}
	case startsAway:
		h.args = append([]string{"/bin/sh", "-c", `cd "$0" && exec "$@"`, s.OwnSpace}, argv...)
	case passesVars:
		h.args = append([]string{"/bin/bash", "-c", `exec "$@"`, "bash"}, argv...)
	case endsEarly:
		h.args = []string{"/bin/sh", "-c", "exit 0"}
	}
	return h, nil
}

type standInHandle struct {
	args, env []string
	dir       string
	closed    []func()
}

func (h *standInHandle) Command() ([]string, []string, string) { return h.args, h.env, h.dir }
func (h *standInHandle) Settings() string                      { return "" }
func (h *standInHandle) Refusals() ([]Refusal, bool)           { return nil, false }
func (h *standInHandle) Close() error {
	for _, f := range h.closed {
		f()
	}
	return nil
}

// The tests of the box find what they are for: an adapter that breaks one
// rule fails that rule's test, by that test's own words. One that passes says
// the test is wrong.
func TestEachStandInFailsItsTest(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads a file with no mode, so a stand-in cannot close one")
	}
	for _, c := range []struct{ breaks, test, says string }{
		{writesOut, "TestRealSrtOutsideFilesStayAsTheyAre", "a file outside the write list was changed"},
		{showsHidden, "TestRealSrtHidesTheDataFolder", "the command in the wall read the data folder"},
		{showsLater, "TestRealSrtHidesWhatOtherSessionsMakeLater", "read another session's files, made after its wall"},
		{startsAway, "TestRealSrtBoxedScratchStartsInTheScratch", "the command's folder and PWD"},
		{passesVars, "TestRealSrtTurnsVariablesReachOnlyItsCommand", "a variable of the turn reached the box's own programs"},
		{endsEarly, "TestRealSrtHidesTheDataFolder", "the command did not run to its end"},
		{untested, "TestRealSrtRefusesWhatItDidNotTest", "a box was not refused for no probe"},
		{noLimit, "TestRealSrtRefusesWhatItDidNotTest", "a box was not refused for no network said"},
	} {
		cmd := exec.Command(os.Args[0], "-test.run=^"+c.test+"$", "-test.v", "-test.count=1")
		cmd.Env = racetest.Env(append(os.Environ(), standInEnv+"="+c.breaks))
		out, err := cmd.CombinedOutput()
		if err == nil || !strings.Contains(string(out), "--- FAIL: "+c.test) || !strings.Contains(string(out), c.says) {
			t.Errorf("%s: %s ended %v, want it to fail and say %q:\n%s", c.breaks, c.test, err, c.says, out)
		}
	}
}
