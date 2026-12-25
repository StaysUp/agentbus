//go:build integration

package main

import (
	"encoding/json"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/isolation"
	"github.com/staysup/agentbus/store"
)

// The life of a session's files (jobs/lifecycle.go), with control and each
// runner a process of its own.

// lifeRunner is one machine: its process and its runner's folder.
type lifeRunner struct {
	x      *xproc
	name   string
	root   string // links resolved
	folder string
	cmd    *exec.Cmd // its process now, once started
}

// start signs the machine in and starts its runner. again starts it once more,
// on the sign-in it has.
func (r *lifeRunner) start() { r.cmd = r.x.startRunnerAt(r.x.base, r.name, r.root, r.folder) }
func (r *lifeRunner) again() { r.cmd = r.x.runRunnerAt(r.x.base, r.name, r.root, r.folder) }

// reach is the path that reaches p, in a copy of r's, from the test.
func (r *lifeRunner) reach(t *testing.T, p string) string {
	t.Helper()
	return reachCopy(t, r.cmd, r.root, p)
}

// startLife starts control, whose clock the test moves with clock.
func startLife(t *testing.T) (x *xproc, clock string) {
	t.Helper()
	clock = filepath.Join(t.TempDir(), "clock")
	x = startServerEnv(t, []string{"AGENTBUS_TEST_PROBE_MS=500", "AGENTBUS_TEST_CLOCK_SKEW_FILE=" + clock})
	x.setAgentEnv("ABTEST_FAKE_STDOUT=done", "CLAUDE_CONFIG_DIR=", "ABTEST_FAKE_HOME=1", "ABTEST_FAKE_WRITE=made.txt=made by the turn\n")
	x.setModelKey("gemini", "AIzaFakeKeyForTheTest0123456789abcdef")
	return x, clock
}

func addLifeRunner(t *testing.T, x *xproc, name string) *lifeRunner {
	t.Helper()
	root := t.TempDir()
	t.Cleanup(func() { waitRunnerGoneAt(t, root) })
	real, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	return &lifeRunner{x: x, name: name, root: real, folder: folderWith(t)}
}

// agyOnKey is a saved Copy agent of agy on control's key: its turns run in the
// session's own home (harness.Info.WallHome), and continue by agy's own resume.
func agyOnKey(t *testing.T, x *xproc) string {
	t.Helper()
	code, raw := x.post("/api/v0/agents", map[string]any{"mode": "copy", "name": "agy on its key", "harness": "agy", "access": "api"})
	var ag struct{ ID string }
	if code != http.StatusCreated || json.Unmarshal(raw, &ag) != nil || ag.ID == "" {
		t.Fatalf("the agy agent: %d %s", code, raw)
	}
	return ag.ID
}

// first runs a first Copy turn of agent on r's folder, leaves a file in its
// copy that no turn makes, and answers its session, home and that file, by its
// path on the machine (reach).
func (r *lifeRunner) first(t *testing.T, agent string) (session, home, mark string) {
	t.Helper()
	code, st := r.x.startTurnX(map[string]any{"folder": r.folder, "agent": agent, "prompt": "hi", "mode": "copy"})
	if code/100 != 2 {
		t.Fatalf("the turn: %d %+v", code, st)
	}
	r.x.waitTurnEnd(st.Turn, "completed")
	home = filepath.Join(r.root, "work", "homes", "sessions", st.Session)
	mark = filepath.Join(r.root, "work", "copies", workspaceOf(t, r.x, st.Session), "of-the-old-copy")
	// The turn's own file is beside it, so the mark is in the copy itself.
	if _, err := os.Stat(r.reach(t, filepath.Join(filepath.Dir(mark), "made.txt"))); err != nil {
		t.Fatalf("the first turn's file in its copy: %v", err)
	}
	if err := os.WriteFile(r.reach(t, mark), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	// As a vendor's own conversation in the home the runner made.
	if _, err := os.Stat(home); err != nil {
		t.Fatalf("the session's home after its first turn: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(home, ".gemini"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".gemini", "conversation.json"), make([]byte, 64<<10), 0o600); err != nil {
		t.Fatal(err)
	}
	return st.Session, home, mark
}

// lifeRemove removes session, and answers the turns it stopped.
func lifeRemove(t *testing.T, x *xproc, session string) []string {
	t.Helper()
	code, raw := x.do("DELETE", "/api/v0/sessions/"+session, nil)
	var out struct{ Removed, Stopped []string }
	if code != 200 || json.Unmarshal(raw, &out) != nil || len(out.Removed) == 0 {
		t.Fatalf("remove: %d %s", code, raw)
	}
	return out.Stopped
}

// lifeEvents is the session's record.
func lifeEvents(t *testing.T, x *xproc, session string) []event.Event {
	t.Helper()
	code, raw := x.get("/api/v0/sessions/" + session + "/events")
	var page struct{ Events []event.Event }
	if code != 200 || json.Unmarshal(raw, &page) != nil {
		t.Fatalf("session %s events: %d %s", session, code, raw)
	}
	return page.Events
}

func ofKind(evs []event.Event, kind event.Kind) []event.Event {
	var out []event.Event
	for _, e := range evs {
		if e.Kind == kind {
			out = append(out, e)
		}
	}
	return out
}

// waitRemoved waits for the session's files.removed, checks it against the
// session.removed, and that home and mark are gone.
func (r *lifeRunner) waitRemoved(t *testing.T, session, home, mark string) {
	t.Helper()
	x := r.x
	var evs []event.Event
	waitFor(t, "the machine to say what it removed", func() bool {
		evs = lifeEvents(t, x, session)
		return len(ofKind(evs, event.FilesRemoved)) == 1
	})
	e, by := ofKind(evs, event.FilesRemoved)[0], ofKind(evs, event.SessionRemoved)[0]
	if m := e.Removed; m == nil || !m.Home || m.HomeBytes == 0 || !m.Copy || m.CopyBytes == 0 || m.Why != event.RemovedSession || m.Event != by.ID || m.Kept != "" || m.Error != "" || e.Machine == "" {
		t.Fatalf("files.removed %+v %+v, want the home and the copy, by %s", e, e.Removed, by.ID)
	}
	if by.By == nil || by.By.Kind != event.ByPerson {
		t.Errorf("session.removed by %+v, want the person", by.By)
	}
	for _, p := range []string{home, r.reach(t, filepath.Dir(mark))} {
		if _, err := os.Lstat(p); !os.IsNotExist(err) {
			t.Errorf("%s after the removal: %v, want it gone", p, err)
		}
	}
}

func lifeTurn(t *testing.T, x *xproc, session, agent, prompt string) turnStart {
	t.Helper()
	code, st := x.startTurnX(map[string]any{"session": session, "agent": agent, "prompt": prompt})
	if code/100 != 2 || st.Turn == "" {
		t.Fatalf("the turn %q: %d %+v", prompt, code, st)
	}
	return st
}

// refusesTurns checks that the removed session takes no turn.
func refusesTurns(t *testing.T, x *xproc, session, agent string) {
	t.Helper()
	if code, st := x.startTurnX(map[string]any{"session": session, "agent": agent, "prompt": "more"}); code != http.StatusConflict {
		t.Errorf("a turn into the removed session: %d %+v, want 409", code, st)
	}
}

// Removing a session stops its running turn on its machine, and then that
// machine removes the session's home and copy, and the record names both. The
// person's folder is as it was.
func TestXProcRemovalStopsTheTurnThenRemovesHomeAndCopy(t *testing.T) {
	t.Parallel()
	x, _ := startLife(t)
	hold := filepath.Join(t.TempDir(), "hold") // there for the first turn only
	if err := os.WriteFile(hold, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	x.setAgentEnv("ABTEST_FAKE_WAIT=" + hold)
	r := addLifeRunner(t, x, "far")
	r.start()
	agy := agyOnKey(t, x)
	session, home, mark := r.first(t, agy)

	// Without it the agent waits for good: only the stop ends the turn.
	if err := os.Remove(hold); err != nil {
		t.Fatal(err)
	}
	running := lifeTurn(t, x, session, agy, "wait here")
	waitFor(t, "the turn to run", func() bool { return len(ofKind(lifeEvents(t, x, session), event.RunStarted)) == 2 })
	if stopped := lifeRemove(t, x, session); len(stopped) != 1 || stopped[0] != running.Turn {
		t.Errorf("stopped %v, want %s", stopped, running.Turn)
	}
	x.waitTurnEnd(running.Turn, "canceled")
	r.waitRemoved(t, session, home, mark)
	refusesTurns(t, x, session, agy)
	if b, err := os.ReadFile(filepath.Join(r.folder, "a.txt")); err != nil || string(b) != "one\n" {
		t.Errorf("the person's folder: %q %v", b, err)
	}
}

// A machine that is off when a session is removed does it when it is back.
func TestXProcOfflineMachineRemovesWhenBack(t *testing.T) {
	t.Parallel()
	x, _ := startLife(t)
	r := addLifeRunner(t, x, "far")
	r.start()
	agy := agyOnKey(t, x)
	session, home, mark := r.first(t, agy)
	if err := r.cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	waitRunnerGoneAt(t, r.root)
	lifeRemove(t, x, session)
	refusesTurns(t, x, session, agy)
	// By its record: an overlay copy is mounted only while its runner runs.
	copies, ws := filepath.Split(filepath.Dir(mark))
	if _, err := os.Stat(isolation.RecordPath(copies, ws)); err != nil {
		t.Fatalf("the copy while its machine is off: %v", err)
	}
	r.again()
	r.waitRemoved(t, session, home, mark)
}

// Control stopped after it recorded a removal and before it carried it out. As
// it starts again, the session's waiting turn is withdrawn before the machine,
// which is there first, can take it.
func TestXProcRemovalRecordedBeforeAStopIsCarriedOut(t *testing.T) {
	t.Parallel()
	x, _ := startLife(t)
	r := addLifeRunner(t, x, "far")
	r.start()
	agy := agyOnKey(t, x)
	session, home, mark := r.first(t, agy)
	if err := r.cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	waitRunnerGoneAt(t, r.root)
	waits := lifeTurn(t, x, session, agy, "must not run")
	x.whileStopped(func() {
		st, err := store.Open(filepath.Join(x.serverHome, "events.db"))
		if err != nil {
			t.Fatal(err)
		}
		defer st.Close()
		if err := st.RemoveSession(session, []string{session}, &event.By{Kind: event.ByPerson}, time.Now()); err != nil {
			t.Fatal(err)
		}
	})
	r.again()
	x.waitTurnEnd(waits.Turn, "canceled")
	r.waitRemoved(t, session, home, mark)
	if n := len(ofKind(lifeEvents(t, x, session), event.TurnStarted)); n != 1 {
		t.Errorf("%d turns started in the session, want the one before its removal", n)
	}
}

// Control removes no session by itself, by its own clock, though its store
// still holds the idle days 0.7.3 kept: the session's home and copy stay.
func TestXProcIdleSessionIsNotRemoved(t *testing.T) {
	t.Parallel()
	x, clock := startLife(t)
	x.whileStopped(func() { seed073(t, x.serverHome) })
	r := addLifeRunner(t, x, "far")
	r.start()
	agent := agyOnKey(t, x)
	session, home, mark := r.first(t, agent)
	moveClockOn(t, clock, 8*24*time.Hour)
	moveClockOn(t, clock, 30*24*time.Hour)
	// A turn made since shows control's loop went on under that clock.
	code, st := x.startTurnX(map[string]any{"session": session, "prompt": "again"})
	if code/100 != 2 {
		t.Fatalf("the turn since: %d %+v", code, st)
	}
	x.waitTurnEnd(st.Turn, "completed")
	for _, e := range lifeEvents(t, x, session) {
		if e.Kind == event.SessionRemoved || e.Kind == event.FilesRemoved {
			t.Errorf("an idle session: %s", e.Kind)
		}
	}
	for _, p := range []string{home, mark} {
		if _, err := os.Stat(r.reach(t, p)); err != nil {
			t.Errorf("an idle session's file: %v", err)
		}
	}
}

// Removing a saved agent removes its own home on each machine it ran on, and
// leaves another agent's.
func TestXProcRemovedAgentsHomeGoesOnEachMachine(t *testing.T) {
	t.Parallel()
	x, _ := startLife(t)
	near, far := addLifeRunner(t, x, "near"), addLifeRunner(t, x, "far")
	own, other := newAgent(t, x, "Own", "copy", "agent"), newAgent(t, x, "Other", "copy", "agent")
	homeOn := func(r *lifeRunner, agent string) string {
		return filepath.Join(r.root, "work", "homes", "agents", agent)
	}
	for i, r := range []*lifeRunner{near, far} {
		r.start()
		x.waitFolders(i + 1)
	}
	machine := map[string]string{}
	for _, f := range x.folders() {
		machine[f.Name] = f.Machine
	}
	for _, r := range []*lifeRunner{near, far} {
		for _, ag := range []string{own, other} {
			code, st := x.startTurnX(map[string]any{"folder": r.folder, "machine": machine[filepath.Base(r.folder)], "agent": ag, "prompt": "hi", "mode": "copy"})
			if code/100 != 2 {
				t.Fatalf("the turn on %s: %d %+v", r.name, code, st)
			}
			x.waitTurnEnd(st.Turn, "completed")
			if _, err := os.Stat(homeOn(r, ag)); err != nil {
				t.Fatalf("the agent's home on %s: %v", r.name, err)
			}
		}
	}
	if code, raw := x.do("DELETE", "/api/v0/agents/"+own, nil); code != 204 {
		t.Fatalf("remove the agent: %d %s", code, raw)
	}
	for _, r := range []*lifeRunner{near, far} {
		waitFor(t, "the removed agent's home to go on "+r.name, func() bool {
			_, err := os.Lstat(homeOn(r, own))
			_, rec := os.Lstat(filepath.Join(r.root, "state", "homes-made", "agents", own))
			return os.IsNotExist(err) && os.IsNotExist(rec)
		})
		if _, err := os.Stat(homeOn(r, other)); err != nil {
			t.Errorf("another agent's home on %s: %v, want it kept", r.name, err)
		}
	}
}
