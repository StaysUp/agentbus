package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/staysup/agentbus/credentials"
	"github.com/staysup/agentbus/harness"
	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/runner"
	"github.com/staysup/agentbus/wall"
)

// fakeDoctor is a doctor over home where only the programs in onPath are
// installed, env is the environment, and the disk has free bytes.
func fakeDoctor(home string, onPath []string, env map[string]string, free uint64) doctor {
	return doctor{
		home:   home,
		getenv: func(k string) string { return env[k] },
		lookPath: func(name string) (string, error) {
			for _, p := range onPath {
				if p == name {
					return "/usr/local/bin/" + name, nil
				}
			}
			return "", errors.New("not found")
		},
		packed:  true,
		now:     time.Now,
		disk:    func(string) (uint64, error) { return free, nil },
		copyWay: func(string) finding { return finding{statusOK, "Copy clones"} },
		wall:    func() wall.Result { return wall.Result{Version: wall.Version, Levels: []string{wall.Copy}} },
		login:   func(harness.Info) harness.LoginState { return harness.LoginNo },
	}
}

// loggedIn is a login probe where the tools named are logged in and every
// other is not.
func loggedIn(names ...string) func(harness.Info) harness.LoginState {
	return func(i harness.Info) harness.LoginState {
		if slices.Contains(names, i.Name) {
			return harness.LoginYes
		}
		return harness.LoginNo
	}
}

func doctorReport(t *testing.T, d doctor) (string, int) {
	t.Helper()
	var b bytes.Buffer
	code := d.report(&b)
	return b.String(), code
}

// lineOf is the report's line that holds s, or "".
func lineOf(out, s string) string {
	for _, l := range strings.Split(out, "\n") {
		if strings.Contains(l, s) {
			return l
		}
	}
	return ""
}

// A machine ready for a first turn: every line ok or a note, and exit 0.
func TestDoctorReady(t *testing.T) {
	d := fakeDoctor(t.TempDir(), []string{"claude"}, nil, 50<<30)
	d.login = loggedIn("claude")
	out, code := doctorReport(t, d)
	if code != 0 || !strings.HasSuffix(out, "\nNo check failed.\n") || strings.Contains(out, "fail ") {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	for _, want := range []string{
		"ok    claude is on PATH: /usr/local/bin/claude",
		"ok    the data folder can be written",
		"note  codex is not on PATH: install the Codex CLI to use it",
		"ok    Claude Code is logged in here, so a plan agent on it can run here",
		"ok    Copy clones",
		"ok    srt " + wall.Version + " walls each Copy and Sandbox turn here",
		"ok    50.0 GiB free on the data folder's disk",
		"ok    the cockpit is packed in",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q in:\n%s", want, out)
		}
	}
	// A tool not installed has no login line.
	if l := lineOf(out, "Codex is"); l != "" {
		t.Errorf("a line for codex's login: %q", l)
	}
}

// Every failed check names its fix, and any one makes the exit code 1.
func TestDoctorFailsNameTheFix(t *testing.T) {
	home := t.TempDir()
	const key = "sk-or-v1-doctor-test-key"
	if err := subscriptionStore(home).SetKey(credentials.AccessOpenRouter, key); err != nil {
		t.Fatal(err)
	}
	d := fakeDoctor(home, []string{"claude", "codex"}, map[string]string{"ANTHROPIC_BASE_URL": "http://proxy:1"}, 1<<30)
	d.packed = false
	d.appArmor = func() *finding { return &finding{statusFail, "AppArmor refuses; add it, once: curl"} }
	d.wall = func() wall.Result { return wall.Result{Problem: wall.NotInstalled} }
	out, code := doctorReport(t, d)
	if code != 1 || !strings.HasSuffix(out, "\n4 checks failed.\n") {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	for _, want := range []string{
		"note  Claude Code isn't logged in here: run `claude auth login` to run a plan agent on it here",
		"note  Codex isn't logged in here: run `codex login` to run a plan agent on it here",
		"ok    keys set: openrouter",
		"fail  AppArmor refuses; add it, once: curl",
		"fail  a Copy turn (a new session's default) or a Sandbox turn cannot run here: " + wall.NotInstalled,
		"fail  1.0 GiB free on the data folder's disk, under 2.0 GiB: free some, or set AGENTBUS_HOME to a folder on another disk",
		"fail  the cockpit is not packed in this build: go install and go build serve the API only. To add the cockpit, install the release: " + installCommand,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q in:\n%s", want, out)
		}
	}
	// up keeps an endpoint variable from every turn (wire.go), so one set
	// here is nothing to report.
	if l := lineOf(out, "ANTHROPIC_BASE_URL"); l != "" {
		t.Errorf("%q", l)
	}
	// The key is set, so a turn has something to reach its model with.
	if l := lineOf(out, "no tool is logged in"); l != "" {
		t.Errorf("%q", l)
	}
	if strings.Contains(out, key) {
		t.Fatal("the report shows a secret")
	}
}

// Each login state the status command can give has its own line, and only
// a login of yes is something to reach a model with.
func TestDoctorLoginStates(t *testing.T) {
	d := fakeDoctor(t.TempDir(), []string{"claude", "codex", "agy"}, nil, 50<<30)
	d.login = func(i harness.Info) harness.LoginState {
		return map[string]harness.LoginState{"claude": harness.LoginIneligible, "codex": harness.LoginUnknown, "agy": harness.LoginNo}[i.Name]
	}
	out, code := doctorReport(t, d)
	if code != 1 {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	for _, want := range []string{
		"note  Claude Code is logged in here with an account it says is not eligible: log in with another account to run a plan agent on it here",
		"note  whether Codex is logged in here is unknown (its status command gave no clear answer); a plan turn on it finds out when it starts",
		"note  Antigravity isn't logged in here: log in to Antigravity to run a plan agent on it here",
		"fail  no tool is logged in here and no key is set",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q in:\n%s", want, out)
		}
	}
}

// Installed but nothing to reach a model with: the fail says so, and that
// an agent's own key variable, which doctor cannot see, is the exception.
func TestDoctorNothingToSignInWith(t *testing.T) {
	out, code := doctorReport(t, fakeDoctor(t.TempDir(), []string{"claude"}, nil, 50<<30))
	if code != 1 {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	want := "fail  no tool is logged in here and no key is set, so a turn has nothing to reach its model with, " +
		"unless an agent names its own key variable (key_env) set where control runs, which doctor cannot see: " +
		"log in to a tool, or set a key in the cockpit's Settings, Keys"
	if !strings.Contains(out, want) {
		t.Errorf("no %q in:\n%s", want, out)
	}
}

// OPENROUTER_API_KEY, where control runs, gives an OpenRouter agent a key
// with none in Settings, for an agent that runs on OpenRouter; agy does
// not, so with agy alone it counts for nothing.
func TestDoctorOpenRouterKeyFromTheEnvironment(t *testing.T) {
	env := map[string]string{"OPENROUTER_API_KEY": "sk-or-secret"}
	out, code := doctorReport(t, fakeDoctor(t.TempDir(), []string{"claude"}, env, 50<<30))
	if code != 0 || lineOf(out, "ok    OPENROUTER_API_KEY is set here, so an OpenRouter agent with no key_env uses it") == "" {
		t.Errorf("exit %d:\n%s", code, out)
	}
	if strings.Contains(out, "sk-or-secret") {
		t.Errorf("the key's value is printed:\n%s", out)
	}
	out, code = doctorReport(t, fakeDoctor(t.TempDir(), []string{"agy"}, env, 50<<30))
	if code != 1 || strings.Contains(out, "OPENROUTER_API_KEY") {
		t.Errorf("agy alone: exit %d:\n%s", code, out)
	}
}

// A runner's data folder, as agentbus join made it, holds no keys: they are
// control's. Its tools' logins are this machine's, so they are checked; no
// fail for keys it cannot see.
func TestDoctorRunnerFolder(t *testing.T) {
	home := t.TempDir()
	if err := runner.SaveIdentity(filepath.Join(home, runnerState), queue.Runner{ID: "r1"}, "runner-token", 1000, 1000); err != nil {
		t.Fatal(err)
	}
	out, code := doctorReport(t, fakeDoctor(home, []string{"claude"}, nil, 50<<30))
	if code != 0 || !strings.Contains(out, "note  this is a runner's data folder (agentbus join), so its keys are control's") ||
		!strings.Contains(out, "note  Claude Code isn't logged in here") || strings.Contains(out, "runner-token") {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	// With jobs.db beside it, it is control's folder: its keys are checked.
	if err := os.WriteFile(filepath.Join(home, "jobs.db"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if out, code := doctorReport(t, fakeDoctor(home, []string{"claude"}, nil, 50<<30)); code != 1 || strings.Contains(out, "runner's data folder") {
		t.Fatalf("exit %d:\n%s", code, out)
	}
}

// A folder Copy cannot make its copies in fails, naming it: every Copy
// turn needs it.
func TestDoctorCopyFolder(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root writes any folder")
	}
	parent := t.TempDir()
	home := filepath.Join(parent, "agentbus")
	if err := os.Mkdir(home, 0o700); err != nil {
		t.Fatal(err)
	}
	workdir, _ := copyDirs(home)
	if f := copyFolder(workdir); f != nil {
		t.Fatalf("a folder that can be made: %+v", *f)
	}
	if err := os.Mkdir(workdir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(workdir, 0o700) })
	f := copyFolder(workdir)
	if f == nil || f.status != statusFail || !strings.Contains(f.line, "cannot be written") {
		t.Fatalf("a folder that cannot be written: %+v", f)
	}
	d := fakeDoctor(home, []string{"claude"}, nil, 50<<30)
	d.login = loggedIn("claude")
	if out, code := doctorReport(t, d); code != 1 || !strings.Contains(out, "fail  the folder Copy makes its copies in") {
		t.Fatalf("exit %d:\n%s", code, out)
	}
}

// No agent installed: that one fail, not a second about sign-ins.
func TestDoctorNoAgent(t *testing.T) {
	out, code := doctorReport(t, fakeDoctor(t.TempDir(), nil, nil, 50<<30))
	if code != 1 || !strings.HasSuffix(out, "\n1 check failed.\n") ||
		!strings.Contains(out, "fail  no agent is installed: install claude, codex, agy or opencode") {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	// The shell is no agent to install.
	if strings.Contains(out, "shell is not on PATH") {
		t.Fatalf("%s", out)
	}
}

// doctor needs no service and makes no data folder: one that does not
// exist yet is reported as new, and still is after.
func TestDoctorCommand(t *testing.T) {
	home := filepath.Join(t.TempDir(), "agentbus")
	env := func(k string) string {
		if k == "AGENTBUS_HOME" {
			return home
		}
		return os.Getenv(k)
	}
	var b bytes.Buffer
	code := run([]string{"doctor"}, env, &b, &b)
	if code != 0 && code != 1 {
		t.Fatalf("exit %d:\n%s", code, b.String())
	}
	if !strings.HasPrefix(b.String(), "Data folder: "+tildePath(home)+" (new)\n") {
		t.Fatalf("%s", b.String())
	}
	if _, err := os.Stat(home); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("doctor made the data folder: %v", err)
	}
	if entries, _ := os.ReadDir(filepath.Dir(home)); len(entries) != 0 {
		t.Fatalf("doctor left %v beside the data folder", entries)
	}
	b.Reset()
	if run([]string{"doctor", "-x"}, env, &b, &b) != 2 || !strings.Contains(b.String(), doctorUsage) {
		t.Fatalf("doctor took an argument: %s", b.String())
	}
}

// The data folder: one that exists must be a folder that can be written,
// and one not made yet must have a folder above it that can be.
func TestDoctorDataFolder(t *testing.T) {
	dir := t.TempDir()
	at := func(home string) finding { return fakeDoctor(home, nil, nil, 50<<30).folder() }
	if f := at(filepath.Join(dir, "a", "b")); f.status != statusOK || f.line != "the data folder can be made" {
		t.Fatalf("%+v", f)
	}
	file := filepath.Join(dir, "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if f := at(file); f.status != statusFail || !strings.Contains(f.line, "set AGENTBUS_HOME to a folder") {
		t.Fatalf("%+v", f)
	}
	if os.Geteuid() == 0 {
		t.Skip("root writes any folder")
	}
	shut := filepath.Join(dir, "shut")
	if err := os.Mkdir(shut, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(shut, 0o700) })
	if f := at(shut); f.status != statusFail || f.line != "the data folder cannot be written: make it yours, or set AGENTBUS_HOME to a folder you can write" {
		t.Fatalf("%+v", f)
	}
	if f := at(filepath.Join(shut, "agentbus")); f.status != statusFail || !strings.HasSuffix(f.line, " cannot be written: set AGENTBUS_HOME to a folder you can write") {
		t.Fatalf("%+v", f)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 2 {
		t.Fatalf("the check left %v", entries)
	}
}

func TestExistingDir(t *testing.T) {
	dir := t.TempDir()
	if got := existingDir(filepath.Join(dir, "a", "b")); got != dir {
		t.Fatalf("%q, want %q", got, dir)
	}
	if got := existingDir(dir); got != dir {
		t.Fatalf("%q", got)
	}
}

// The wall's other answers: closed sockets are a note, a wall that does not
// hold is a fail.
func TestDoctorWall(t *testing.T) {
	home := t.TempDir()
	for _, tc := range []struct {
		r    wall.Result
		want string
		code int
	}{
		{wall.Result{Version: wall.Version, Levels: []string{wall.Copy}, NoSockets: true}, "note  " + wall.SocketsClosed, 0},
		{wall.Result{Problem: wall.Loose}, "fail  a Copy turn (a new session's default) or a Sandbox turn cannot run here: " + wall.Loose, 1},
	} {
		d := fakeDoctor(home, []string{"claude"}, nil, 50<<30)
		d.login = loggedIn("claude")
		d.wall = func() wall.Result { return tc.r }
		if out, code := doctorReport(t, d); code != tc.code || lineOf(out, tc.want) == "" {
			t.Errorf("%+v: exit %d, want %d and %q:\n%s", tc.r, code, tc.code, tc.want, out)
		}
	}
}
