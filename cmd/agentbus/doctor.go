package main

// agentbus doctor: checks this machine before a first run, and prints one
// line per finding, each failed one with its fix. It reads the machine and
// the data folder only: it starts no service and needs none running, leaves
// nothing in the data folder, and never prints a token or a key.
//
// A line is ok, note or fail. A note is something that works, slower or not
// for every agent, such as a harness not installed; only a fail makes the
// exit code 1. On Linux it runs in a user namespace of its own, as up and
// runner do (userns_linux.go), so the overlay line says what up would get.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/staysup/agentbus/agents"
	"github.com/staysup/agentbus/cockpit"
	"github.com/staysup/agentbus/credentials"
	"github.com/staysup/agentbus/harness"
	"github.com/staysup/agentbus/wall"
)

const doctorUsage = "usage: agentbus doctor   (checks this machine before the first run; needs no service running)"

// minFree is the free space under which the data folder's disk fails: each
// Copy session and the record take their room there.
const minFree = 2 << 30

// finding is one line of the report.
type finding struct {
	status string // ok, note or fail
	line   string
}

const (
	statusOK   = "ok"
	statusNote = "note"
	statusFail = "fail"
)

// doctor is what the checks read; a test fills it with fakes.
type doctor struct {
	home     string
	getenv   func(string) string
	lookPath func(string) (string, error)
	packed   bool
	now      func() time.Time
	// disk is the free space, in bytes, of the disk that holds dir.
	disk func(dir string) (uint64, error)
	// copyWay says how Copy makes a session's copy of a folder in workdir,
	// where a runner with this data folder makes them (copyDirs), on that
	// folder's disk (doctor_<os>.go).
	copyWay func(workdir string) finding
	// appArmor is Linux's AppArmor line; nil where there is none.
	appArmor func() *finding
	// wall probes the srt wall every Copy turn runs in, as a runner does
	// before it takes one (wall.Probe).
	wall func() wall.Result
	// login says whether a tool is logged in on this machine, by its own
	// status command, as a runner's probe does (harness.Probe).
	login func(harness.Info) harness.LoginState
}

func runDoctor(args []string, home string, getenv func(string) string, stdout, stderr io.Writer) int {
	if len(args) != 0 {
		fmt.Fprintln(stderr, doctorUsage)
		return 2
	}
	d := doctor{home: home, getenv: getenv, lookPath: exec.LookPath, packed: cockpit.Packed(), now: time.Now,
		disk: freeSpace, copyWay: copyWay, appArmor: appArmorFinding, wall: probeThisWall, login: probeLogin}
	return d.report(stdout)
}

// report prints every finding and answers the exit code.
func (d doctor) report(w io.Writer) int {
	state := "existing"
	if freshFolder(d.home) {
		state = "new"
	}
	fmt.Fprintf(w, "Data folder: %s (%s)\n\n", tildePath(d.home), state)
	failed := 0
	for _, f := range d.findings() {
		fmt.Fprintf(w, "%-4s  %s\n", f.status, f.line)
		if f.status == statusFail {
			failed++
		}
	}
	if failed > 0 {
		fmt.Fprintf(w, "\n%s failed.\n", counted(failed, "check"))
		return 1
	}
	fmt.Fprintln(w, "\nNo check failed.")
	return 0
}

func (d doctor) findings() []finding {
	out := []finding{d.folder()}
	installed := map[string]bool{}
	var agents []string
	for _, h := range harness.All() {
		i := h.Info()
		if i.NoModel {
			// The shell is no agent: run_command's turns, with /bin/sh.
			continue
		}
		agents = append(agents, i.Name)
		p, err := d.lookPath(i.Name)
		if err != nil {
			out = append(out, finding{statusNote, i.Name + " is not on PATH: install " + i.Product + " to use it"})
			continue
		}
		installed[i.Name] = true
		out = append(out, finding{statusOK, i.Name + " is on PATH: " + tildePath(p)})
	}
	if len(installed) == 0 {
		out = append(out, finding{statusFail, "no agent is installed: install " + orList(agents) +
			", then start agentbus from a shell where it runs"})
	}
	out = append(out, d.signins(installed)...)
	workdir, _ := copyDirs(d.home)
	if f := copyFolder(workdir); f != nil {
		out = append(out, *f)
	}
	out = append(out, d.copyWay(workdir), d.wallLine())
	if d.appArmor != nil {
		if f := d.appArmor(); f != nil {
			out = append(out, *f)
		}
	}
	out = append(out, d.free())
	if d.packed {
		out = append(out, finding{statusOK, "the cockpit is packed in"})
	} else {
		out = append(out, finding{statusFail, "the cockpit is not packed in this build: go install and go build serve the API only. " +
			"To add the cockpit, install the release: " + installCommand})
	}
	return out
}

// runnerFolder says the data folder is a runner's, as agentbus join made
// it: it holds the runner's identity and no jobs.db. Its turns use the
// keys set on control, and this machine's own logins.
func (d doctor) runnerFolder() bool {
	if _, err := os.Stat(filepath.Join(d.home, "jobs.db")); err == nil {
		return false
	}
	return signedIn(d.home)
}

// keysWhere is where the person sets a key.
const keysWhere = "in the cockpit's Settings, Keys"

// signins are what a turn here can reach its model with: each installed
// tool's own login on this machine, which a plan turn uses, by the tool's
// status command, and, in control's data folder, the keys set there. A
// runner's keys are control's, so its folder holds none to check. A fail
// when there is nothing: no tool logged in and no key set.
func (d doctor) signins(installed map[string]bool) []finding {
	var out []finding
	usable := 0
	for _, h := range harness.All() {
		i := h.Info()
		if !installed[i.Name] || !harness.UsesLogin(i) {
			continue
		}
		switch d.login(i) {
		case harness.LoginYes:
			usable++
			out = append(out, finding{statusOK, i.Label + " is logged in here, so a plan agent on it can run here"})
		case harness.LoginNo:
			out = append(out, finding{statusNote, i.Label + " isn't logged in here: " + loginHow(i) + " to run a plan agent on it here"})
		case harness.LoginIneligible:
			out = append(out, finding{statusNote, i.Label + " is logged in here with an account it says is not eligible: " +
				"log in with another account to run a plan agent on it here"})
		default:
			out = append(out, finding{statusNote, "whether " + i.Label + " is logged in here is unknown (its status command gave no clear answer); " +
				"a plan turn on it finds out when it starts"})
		}
	}
	if d.runnerFolder() {
		out = append(out, finding{statusNote, "this is a runner's data folder (agentbus join), so its keys are control's: check them " +
			keysWhere + " on control"})
		return out
	}
	subs := subscriptionStore(d.home)
	var set []string
	for _, name := range credentials.KeyNames {
		st, err := subs.KeyStatus(name)
		switch {
		case err != nil:
			out = append(out, finding{statusFail, "the " + name + " key cannot be read: set it again " + keysWhere})
		case st.Set:
			set = append(set, name)
		}
	}
	usable += len(set)
	if len(set) > 0 {
		out = append(out, finding{statusOK, "keys set: " + strings.Join(set, ", ")})
	}
	// With no OpenRouter key in Settings, an OpenRouter agent reads one from
	// a variable where control runs: OPENROUTER_API_KEY, unless the agent
	// names another (key_env, kept in control's database, not read here).
	if !slices.Contains(set, credentials.AccessOpenRouter) && d.getenv(agents.DefaultKeyEnv) != "" &&
		offersOpenRouter(installed) {
		usable++
		out = append(out, finding{statusOK, agents.DefaultKeyEnv + " is set here, so an OpenRouter agent with no key_env uses it"})
	}
	if usable == 0 && len(installed) > 0 {
		out = append(out, finding{statusFail, "no tool is logged in here and no key is set, so a turn has nothing to reach its model with, " +
			"unless an agent names its own key variable (key_env) set where control runs, which doctor cannot see: " +
			"log in to a tool, or set a key " + keysWhere})
	}
	return out
}

// loginHow is how to log in to info's tool: its login command, or its own
// way when it has none.
func loginHow(info harness.Info) string {
	if info.LoginCommand != "" {
		return "run `" + info.LoginCommand + "`"
	}
	return "log in to " + info.Label
}

// loginProbeTime bounds one tool's login probe: its --version and its status
// command, each with its own bound (harness.Probe).
const loginProbeTime = time.Minute

// probeLogin runs info's status command on this machine, with its PATH and
// environment, as a runner's probe does.
func probeLogin(info harness.Info) harness.LoginState {
	ctx, cancel := context.WithTimeout(context.Background(), loginProbeTime)
	defer cancel()
	return harness.Probe(ctx, info, exec.LookPath, os.Environ).Login
}

// copyFolder fails when Copy cannot make its copies in workdir, where a
// runner with this data folder makes them (copyDirs): it is not there and
// cannot be made, or cannot be written. Every Copy turn needs it, the
// overlay's and the plain copy's alike. nil when it can.
func copyFolder(workdir string) *finding {
	dir, what := workdir, "written"
	if fi, err := os.Stat(workdir); errors.Is(err, os.ErrNotExist) {
		dir, what = existingDir(workdir), "made"
	} else if err == nil && !fi.IsDir() {
		return &finding{statusFail, "the folder Copy makes its copies in, " + tildePath(workdir) + ", is a file: move it"}
	}
	if writable(dir) {
		return nil
	}
	return &finding{statusFail, "the folder Copy makes its copies in, " + tildePath(workdir) + ", cannot be " + what +
		": make " + tildePath(dir) + " yours, or set AGENTBUS_HOME to a folder you can write"}
}

// offersOpenRouter says an installed harness can run an agent on OpenRouter.
func offersOpenRouter(installed map[string]bool) bool {
	for _, h := range harness.All() {
		if installed[h.Info().Name] && harness.Offers(h.Info(), harness.OpenRouter) {
			return true
		}
	}
	return false
}

// folder says whether the data folder can be written, or made where it is
// not yet: up makes it at its first start.
func (d doctor) folder() finding {
	fi, err := os.Stat(d.home)
	switch {
	case err == nil && !fi.IsDir():
		return finding{statusFail, "the data folder is a file: move it, or set AGENTBUS_HOME to a folder"}
	case err == nil && writable(d.home):
		return finding{statusOK, "the data folder can be written"}
	case err == nil:
		return finding{statusFail, "the data folder cannot be written: make it yours, or set AGENTBUS_HOME to a folder you can write"}
	case !errors.Is(err, os.ErrNotExist):
		return finding{statusFail, "the data folder cannot be read: make it yours, or set AGENTBUS_HOME to a folder you can write"}
	}
	if up := existingDir(d.home); !writable(up) {
		return finding{statusFail, "the data folder cannot be made, since " + tildePath(up) +
			" cannot be written: set AGENTBUS_HOME to a folder you can write"}
	}
	return finding{statusOK, "the data folder can be made"}
}

// writable says a folder can be made in dir, by making one and removing it.
func writable(dir string) bool {
	tmp, err := os.MkdirTemp(dir, ".agentbus-doctor-")
	if err != nil {
		return false
	}
	return os.Remove(tmp) == nil
}

// free is the data folder's disk's free space.
func (d doctor) free() finding {
	n, err := d.disk(existingDir(d.home))
	switch {
	case err != nil:
		return finding{statusNote, "the free space of the data folder's disk could not be read"}
	case n < minFree:
		return finding{statusFail, fmt.Sprintf("%s free on the data folder's disk, under %s: free some, or set AGENTBUS_HOME to a folder on another disk",
			gib(n), gib(minFree))}
	}
	return finding{statusOK, gib(n) + " free on the data folder's disk"}
}

func gib(n uint64) string { return fmt.Sprintf("%.1f GiB", float64(n)/(1<<30)) }

// existingDir is p, or the nearest folder above it that exists: the disk a
// data folder not made yet will be on.
func existingDir(p string) string {
	for {
		if fi, err := os.Stat(p); err == nil && fi.IsDir() {
			return p
		} else if err != nil && !errors.Is(err, os.ErrNotExist) {
			return p
		}
		up := filepath.Dir(p)
		if up == p {
			return p
		}
		p = up
	}
}

// orList joins names as "a", "a or b", "a, b or c".
func orList(n []string) string {
	if len(n) < 2 {
		return strings.Join(n, "")
	}
	return strings.Join(n[:len(n)-1], ", ") + " or " + n[len(n)-1]
}

// wallProbeTime bounds the whole wall probe; each srt it starts has its own
// bound (wall.Probe).
const wallProbeTime = 2 * time.Minute

// probeThisWall probes the wall on this machine with its own PATH and
// environment, as agentbus up's runner does.
func probeThisWall() wall.Result {
	ctx, cancel := context.WithTimeout(context.Background(), wallProbeTime)
	defer cancel()
	return probeWall(ctx, exec.LookPath, os.Environ())
}

// wallLine says whether a Copy or Sandbox turn can run here. Both run in
// the wall this probe builds, Copy is a new session's default, and a runner
// that cannot build its wall refuses every such turn, so a wall that does
// not hold is a fail.
func (d doctor) wallLine() finding {
	r := d.wall()
	switch {
	case r.Problem != "":
		return finding{statusFail, "a Copy turn (a new session's default) or a Sandbox turn cannot run here: " + r.Problem}
	case r.NoSockets:
		return finding{statusNote, wall.SocketsClosed}
	}
	return finding{statusOK, "srt " + r.Version + " walls each Copy and Sandbox turn here"}
}
