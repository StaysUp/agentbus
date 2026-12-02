//go:build integration

package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/staysup/agentbus/folders"
	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/wall"
)

// spawnWallRunner starts agentbus runner in its own process, signed in to
// control, owning folder, with a PATH of the fake agent, the wall's stand-in
// when walled (wall_standin_test.go), and the system's own folders, so srt is
// there only when walled. Its stand-in logs each wall to log. It answers the
// runner's machine and its data folder.
func spawnWallRunner(t *testing.T, x *xproc, name, folder string, walled bool, log string, extra ...string) (machine, home string) {
	t.Helper()
	home = t.TempDir()
	signInRunner(t, x.base, x.tok, home, name)
	t.Cleanup(func() {
		if t.Failed() {
			b, _ := os.ReadFile(filepath.Join(home, "logs", "service.log"))
			t.Logf("runner %s service.log:\n%s", name, b)
		}
	})
	dir := fakeAgentOnlyDir(t)
	if walled {
		dir = fakeAgentDir(t)
	}
	env := append(os.Environ(), "AGENTBUS_HOME="+home, "PATH="+dir+string(os.PathListSeparator)+"/usr/bin:/bin", "AGENTBUS_FAKE_AGENT=1",
		"ANTHROPIC_BASE_URL=", "OPENAI_BASE_URL=", "CODEX_HOME="+t.TempDir(), "AGENTBUS_FAKE_MARK=made.txt", "AGENTBUS_FAKE_WALL_LOG="+log)
	env = append(env, extra...)
	x.spawn(t, "runner:"+name, []string{"runner", "-server", x.base, "-name", name, "-folder", folder, "-replay=false"}, env, reRunnerReady)
	fr, err := folders.Open(filepath.Join(home, "folders.json"))
	if err != nil {
		t.Fatal(err)
	}
	return fr.Machine(), home
}

// turnChanged says turn's changes, as control lists them, add path with
// content.
func turnChanged(t *testing.T, x *xproc, turn, path, content string) bool {
	t.Helper()
	code, raw := x.get("/api/v0/turns/" + turn + "/changes")
	var ch struct {
		Changes []struct {
			Path    string  `json:"path"`
			Change  string  `json:"change"`
			Content *string `json:"content"`
		} `json:"changes"`
	}
	if code != 200 || json.Unmarshal(raw, &ch) != nil {
		t.Fatalf("GET the turn's changes: %d %s", code, raw)
	}
	for _, f := range ch.Changes {
		if f.Path == path && f.Change == "added" && f.Content != nil && *f.Content == content {
			return true
		}
	}
	t.Logf("the turn's changes: %s", raw)
	return false
}

// waitWallReport waits until control lists a wall report for the runner
// named name. No runner takes a Copy turn before its first wall probe has
// reported (queue, wallTake), and that probe starts the wall once, so a test
// that times its Copy turns waits for it first.
func waitWallReport(t *testing.T, x *xproc, name string) {
	t.Helper()
	for deadline := time.Now().Add(waitDeadline(30 * time.Second)); wallOf(t, x, name) == nil; time.Sleep(50 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for runner %s's wall report", name)
		}
	}
}

// wallOf is the wall report control lists for the runner named name, or nil.
func wallOf(t *testing.T, x *xproc, name string) map[string]any {
	t.Helper()
	code, raw := x.get("/api/v0/runners")
	var l struct {
		Runners []struct {
			Name string         `json:"name"`
			Wall map[string]any `json:"wall"`
		} `json:"runners"`
	}
	if code != 200 || json.Unmarshal(raw, &l) != nil {
		t.Fatalf("GET /api/v0/runners: %d %s", code, raw)
	}
	for _, r := range l.Runners {
		if r.Name == name {
			return r.Wall
		}
	}
	return nil
}

// wallLine is one wall the stand-in was asked to build.
type wallLine struct {
	Settings struct {
		Network    map[string]any `json:"network"`
		Filesystem struct {
			AllowWrite []string `json:"allowWrite"`
			DenyWrite  []string `json:"denyWrite"`
			DenyRead   []string `json:"denyRead"`
		} `json:"filesystem"`
	} `json:"settings"`
	Argv []string `json:"argv"`
	Dir  string   `json:"dir"`
}

// wallLines are the walls in log, the probe's left out.
func wallLines(t *testing.T, log string) []wallLine {
	t.Helper()
	b, _ := os.ReadFile(log)
	var out []wallLine
	for _, l := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		var w wallLine
		if l == "" || json.Unmarshal([]byte(l), &w) != nil || inProbe(w.Dir) {
			continue
		}
		out = append(out, w)
	}
	return out
}

// The one wall, with control and separate runner processes. Each runner
// probes srt and control lists what it found. Every turn of a Copy workspace
// must run in the Copy wall: a runner that cannot build it refuses the turn
// before any copy or agent, with the reason recorded on the turn. A runner
// that can runs each harness's turn inside it: the harness is the wall's
// command, started in the session's copy, with its own sandbox off, the
// person's folder and the runner's data folder denied (the copy carved out),
// and no network filter. A Direct turn runs with no wall, as before.
func TestXProcWallReportAndRefusal(t *testing.T) {
	serverHome := t.TempDir()
	connectFake(t, serverHome)
	server, err := start(config{mode: modeServer, listen: "127.0.0.1:0", home: serverHome, upstream: mustURL("http://127.0.0.1:1"),
		chatgpt: mustURL("http://127.0.0.1:1"), logf: t.Logf, heartbeat: 100 * time.Millisecond, turnWait: 10 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(server.stop)
	tok := readToken(t, serverHome)
	x := &xproc{t: t, bin: agentbusBinary(t), serverHome: serverHome, base: "http://" + server.addr, tok: tok}

	bare, walled := realTemp(t), realTemp(t)
	log := filepath.Join(t.TempDir(), "walls.jsonl")
	bareMachine, _ := spawnWallRunner(t, x, "bare", bare, false, log)
	walledMachine, walledHome := spawnWallRunner(t, x, "walled", walled, true, log)
	if d, err := filepath.EvalSymlinks(walledHome); err == nil {
		walledHome = d
	}
	waitFor := func(what string, cond func() bool) {
		t.Helper()
		for deadline := time.Now().Add(30 * time.Second); !cond(); time.Sleep(50 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatalf("timed out waiting for %s", what)
			}
		}
	}
	waitFor("both wall reports", func() bool { return wallOf(t, x, "bare") != nil && wallOf(t, x, "walled") != nil })
	if w := wallOf(t, x, "bare"); w["engine"] != "srt" || w["problem"] != wall.NotInstalled || w["version"] != nil {
		t.Fatalf("the runner with no srt reports %v", w)
	}
	if w := wallOf(t, x, "walled"); w["engine"] != "srt" || w["version"] != wall.Version || w["problem"] != nil ||
		fmt.Sprint(w["levels"]) != "[copy sandbox]" {
		t.Fatalf("the runner whose srt holds the wall reports %v", w)
	}

	// No srt: the Copy turn is refused before it starts, and says why.
	j := queueTurn(t, server, tok, map[string]any{"folder_ref": folders.Ref(bare), "connector": bareMachine,
		"isolate": true, "agent": "claude", "prompt": "hi"})
	j = waitJob(t, server, tok, j.ID)
	var res queue.Result
	json.Unmarshal(j.Result, &res)
	want := "cannot build one: " + wall.NotInstalled
	if j.Spec.Wall != "copy" || j.State != queue.Failed || !strings.Contains(res.Refused, want) || len(j.Attempts) != 1 || j.Attempts[0].TurnStarted {
		t.Fatalf("a Copy turn on the runner with no srt: wall %q, %s %s, want failed before it started, with %q", j.Spec.Wall, j.State, j.Result, want)
	}
	if code, raw := x.get("/api/v0/turns/" + j.Turn); code != 200 || !strings.Contains(string(raw), `"failed"`) || !strings.Contains(string(raw), want) {
		t.Fatalf("GET the refused turn: %d %s", code, raw)
	}
	if _, err := os.Stat(filepath.Join(bare, "made.txt")); !os.IsNotExist(err) {
		t.Fatalf("the agent ran in %s", bare)
	}

	// A wall: each harness's Copy turn runs inside it.
	for _, h := range []string{"claude", "codex"} {
		before := len(wallLines(t, log))
		j := queueTurn(t, server, tok, map[string]any{"folder_ref": folders.Ref(walled), "connector": walledMachine,
			"isolate": true, "agent": h, "prompt": "hi"})
		if j = waitJob(t, server, tok, j.ID); j.State != queue.Finished {
			t.Fatalf("%s's Copy turn: %s %s", h, j.State, j.Result)
		}
		lines := wallLines(t, log)
		if len(lines) != before+1 {
			t.Fatalf("%s's Copy turn built %d walls, want 1", h, len(lines)-before)
		}
		w := lines[len(lines)-1]
		if d, err := filepath.EvalSymlinks(w.Dir); err == nil {
			w.Dir = d
		}
		if filepath.Base(w.Argv[0]) != h {
			t.Fatalf("the wall's command is %q, want %s", w.Argv, h)
		}
		args := strings.Join(w.Argv, " ")
		if off := map[string]string{"claude": `"sandbox":{"enabled":false}`, "codex": "--sandbox danger-full-access"}[h]; !strings.Contains(args, off) {
			t.Errorf("%s's own sandbox is not off: %s", h, args)
		}
		if !strings.HasPrefix(w.Dir, walledHome) || w.Dir == walled {
			t.Errorf("%s ran in %s, want its copy in the runner's data folder", h, w.Dir)
		}
		// The turn ran in its copy: its changes, as control records them,
		// hold the file the fake agent writes there. Read through the API,
		// as any client reads them, never off the runner's disk: on Linux a
		// runner in its own mount namespace keeps the copy as an overlay
		// mounted there, which no other process sees at its path (seen live
		// 2026-11-30, Ubuntu 22.04: the file was written and stat found none).
		if !turnChanged(t, x, j.Turn, "made.txt", "ran") {
			t.Errorf("%s did not run in its copy: its changes hold no made.txt", h)
		}
		if _, ok := w.Settings.Network["allowedDomains"]; ok {
			t.Errorf("the Copy wall filters the network: %v", w.Settings.Network)
		}
		if !slices.Equal(w.Settings.Filesystem.AllowWrite, []string{"/"}) || !slices.Contains(w.Settings.Filesystem.DenyWrite, walled) {
			t.Errorf("the Copy wall's writes %+v, want anywhere but the person's folder %s", w.Settings.Filesystem, walled)
		}
		// The data folder is denied and hidden whole; the copies folder is
		// denied around the turn's own copy (found in review 2026-11-30: a
		// file made later in a carved data folder was readable).
		fs, inCopies := w.Settings.Filesystem, false
		for _, d := range fs.DenyWrite {
			if d == w.Dir || strings.HasPrefix(w.Dir, d+"/") {
				t.Errorf("the wall denies the turn's own copy: %s", d)
			}
			inCopies = inCopies || strings.HasPrefix(d, walledHome+copiesSuffix+"/")
		}
		if !inCopies || !slices.Contains(fs.DenyWrite, walledHome) || !slices.Contains(fs.DenyRead, walledHome) {
			t.Errorf("the runner's data folder %s is not denied and hidden whole, or its copies not denied around the copy: write %q read %q",
				walledHome, fs.DenyWrite, fs.DenyRead)
		}
	}
	if _, err := os.Stat(filepath.Join(walled, "made.txt")); !os.IsNotExist(err) {
		t.Fatal("a Copy turn wrote the person's folder")
	}

	// A Direct turn runs with no wall, on either runner.
	before := len(wallLines(t, log))
	for folder, machine := range map[string]string{bare: bareMachine, walled: walledMachine} {
		j := queueTurn(t, server, tok, map[string]any{"folder_ref": folders.Ref(folder), "connector": machine,
			"agent": "claude", "prompt": "hi"})
		if j = waitJob(t, server, tok, j.ID); j.State != queue.Finished || j.Spec.Wall != "" {
			t.Fatalf("a Direct turn: wall %q, %s %s", j.Spec.Wall, j.State, j.Result)
		}
	}
	if n := len(wallLines(t, log)); n != before {
		t.Fatalf("a Direct turn built %d walls", n-before)
	}
}

// A Linux runner whose wall, as built, lets a command make a user namespace
// (srt 0.0.83 with Unix sockets open, on a bubblewrap that cannot refuse
// one) settles on the wall with Unix sockets closed: control lists it so, and
// each of its Copy turns runs in that shape. Its own process and its real
// probe, with the stand-in for srt. Linux only: the probe tries a user
// namespace nowhere else.
func TestXProcWallClosesSocketsWhereANamespaceCanBeMade(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the probe tries a user namespace on Linux only")
	}
	serverHome := t.TempDir()
	connectFake(t, serverHome)
	server, err := start(config{mode: modeServer, listen: "127.0.0.1:0", home: serverHome, upstream: mustURL("http://127.0.0.1:1"),
		chatgpt: mustURL("http://127.0.0.1:1"), logf: t.Logf, heartbeat: 100 * time.Millisecond, turnWait: 10 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(server.stop)
	tok := readToken(t, serverHome)
	x := &xproc{t: t, bin: agentbusBinary(t), serverHome: serverHome, base: "http://" + server.addr, tok: tok}
	folder := realTemp(t)
	log := filepath.Join(t.TempDir(), "walls.jsonl")
	machine, home := spawnWallRunner(t, x, "closed", folder, true, log, "AGENTBUS_FAKE_WALL_USERNS=open")
	for deadline := time.Now().Add(30 * time.Second); wallOf(t, x, "closed") == nil; time.Sleep(50 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for the wall report")
		}
	}
	if w := wallOf(t, x, "closed"); w["no_sockets"] != true || w["problem"] != nil || fmt.Sprint(w["levels"]) != "[copy sandbox]" {
		t.Fatalf("the runner reports %v, want the Copy and Sandbox levels with no_sockets", w)
	}
	if b, _ := os.ReadFile(filepath.Join(home, "logs", "service.log")); !strings.Contains(string(b), "runner.wall sockets=closed") {
		t.Errorf("the runner did not say its walls close Unix sockets:\n%s", b)
	}
	j := queueTurn(t, server, tok, map[string]any{"folder_ref": folders.Ref(folder), "connector": machine,
		"isolate": true, "agent": "claude", "prompt": "hi"})
	if j = waitJob(t, server, tok, j.ID); j.State != queue.Finished {
		t.Fatalf("the Copy turn: %s %s", j.State, j.Result)
	}
	lines := wallLines(t, log)
	if len(lines) != 1 {
		t.Fatalf("the Copy turn built %d walls, want 1", len(lines))
	}
	if _, open := lines[0].Settings.Network["allowAllUnixSockets"]; open {
		t.Errorf("the turn's wall opens Unix sockets: %v", lines[0].Settings.Network)
	}
}
