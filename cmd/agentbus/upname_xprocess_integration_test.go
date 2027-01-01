//go:build integration

package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/testwait"
)

// namedRunner is a machine as GET /api/v0/runners lists it, with the report
// generation that tells one runner process from the next.
type namedRunner struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Online     bool   `json:"online"`
	Generation int64  `json:"generation"`
}

// runnersListed is every runner GET /api/v0/runners lists.
func (x *xproc) runnersListed() []namedRunner {
	x.t.Helper()
	code, b := x.get("/api/v0/runners")
	if code != 200 {
		x.t.Fatalf("GET /api/v0/runners: %d %s", code, b)
	}
	var list struct {
		Runners []namedRunner `json:"runners"`
	}
	if err := json.Unmarshal(b, &list); err != nil {
		x.t.Fatalf("GET /api/v0/runners: %v", err)
	}
	return list.Runners
}

// storedGeneration is the report generation control's database holds for
// its one machine, read while control and the runner are both stopped, so
// nothing can change it under the read.
func storedGeneration(t *testing.T, home string) int64 {
	t.Helper()
	db, err := queue.OpenFile(filepath.Join(home, "jobs.db"), true)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var n, gen int64
	if err := db.QueryRow(`SELECT COUNT(*), COALESCE(MAX(generation), 0) FROM runners`).Scan(&n, &gen); err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("jobs.db holds %d runners, want one", n)
	}
	return gen
}

// agentbus up -name names its built-in machine, across up and its runner's
// own process: the name is the one the runner registers with, so a later
// start with another -name, or none, keeps it, and it stays one machine.
func TestUpNameNamesItsMachine(t *testing.T) {
	t.Parallel() // its own up, runner and data folder
	bin := agentbusBinary(t)
	home := t.TempDir()
	env := append(ownEnv(t).Environ(), "AGENTBUS_HOME="+home)
	const named = "Lakshay's Mac ✓"
	var up *upProc
	t.Cleanup(func() { waitRunnerGone(t, home, up.listens()) })
	up = startUp(t, bin, "up", "", env, "-name", named)
	x := &xproc{t: t, bin: bin, serverHome: home, base: "http://" + up.addr, tok: readToken(t, home)}
	waitFor(t, "the built-in runner is online as "+named, func() bool {
		rs := x.runnersListed()
		return len(rs) == 1 && rs[0].Name == named && rs[0].Online
	})

	for _, again := range [][]string{{"-name", "another name"}, nil} {
		addr := up.addr
		up.stop(t)
		waitRunnerGone(t, home, addr)
		// A machine still reads online for a minute after its runner stops
		// (queue.RunnerFresh), so online alone cannot tell the new runner
		// from the old row (found in review on #813). A new runner process
		// replaces control's report before it takes work, with a generation
		// past the stored one (runner.go, caps.go): wait for that.
		before := storedGeneration(t, home)
		up = startUp(t, bin, "up", addr, env, again...)
		var rs []namedRunner
		waitFor(t, "the new runner process reports", func() bool {
			rs = x.runnersListed()
			return len(rs) != 1 || rs[0].Generation > before
		})
		if len(rs) != 1 || rs[0].Name != named || !rs[0].Online {
			t.Fatalf("up started again with %v: runners %+v, want one, online, %s", again, rs, named)
		}
	}
}

// up's -name counts whenever its machine registers, a registration after a
// removal too: the runner's saved sign-in no longer works, it enrolls again,
// and control lists the same machine id under the name it enrolled with.
// Up's runner is offline only once up has stopped and its runner has left
// (a running turn keeps it running; here none runs), so agentbus server
// removes it, once offline a minute by control's clock
// (AGENTBUS_TEST_CLOCK_SKEW_FILE). A removal is no rename (it ends the
// machine's waiting turns as failed and drops its turns at once): this
// checks the name a registration takes, nothing else.
func TestUpNameCountsWhenItRegistersAgain(t *testing.T) {
	t.Parallel() // its own up, server, runner and data folder
	bin := agentbusBinary(t)
	home := t.TempDir()
	clock := filepath.Join(t.TempDir(), "clock")
	env := append(ownEnv(t).Environ(), "AGENTBUS_HOME="+home, "AGENTBUS_TEST_CLOCK_SKEW_FILE="+clock)
	var up *upProc
	t.Cleanup(func() { waitRunnerGone(t, home, up.listens()) })
	up = startUp(t, bin, "up", "", env, "-name", "first name")
	x := &xproc{t: t, bin: bin, serverHome: home, base: "http://" + up.addr, tok: readToken(t, home)}
	var rs []namedRunner
	waitFor(t, "the built-in runner is online as first name", func() bool {
		rs = x.runnersListed()
		return len(rs) == 1 && rs[0].Name == "first name" && rs[0].Online
	})
	machine := rs[0].ID

	addr := up.addr
	up.stop(t)
	waitRunnerGone(t, home, addr)
	_, server, done := x.spawnProc(t, "server", []string{"server", "-listen", addr}, env, reListening)
	if code, b := x.do("POST", "/api/v0/runners/"+machine+"/remove", nil); code != 409 {
		t.Fatalf("remove a machine seen just now: %d %s, want 409", code, b)
	}
	moveClockOn(t, clock, 2*time.Minute)
	if code, b := x.do("POST", "/api/v0/runners/"+machine+"/remove", nil); code != 204 {
		t.Fatalf("remove a machine offline for a minute: %d %s", code, b)
	}
	_ = server.Process.Signal(syscall.SIGTERM)
	testwait.Recv2(t, "agentbus server to stop on SIGTERM", done)

	up = startUp(t, bin, "up", addr, env, "-name", "second name")
	waitFor(t, "the machine registered again as second name", func() bool {
		rs = x.runnersListed()
		return len(rs) == 1 && rs[0].Name == "second name" && rs[0].Online
	})
	if rs[0].ID != machine {
		t.Fatalf("registered again as machine %s, want the same machine %s", rs[0].ID, machine)
	}
}

// Without -name, up's machine is named after the host name, as before.
func TestUpNameDefaultsToTheHostName(t *testing.T) {
	t.Parallel() // its own up, runner and data folder
	host, err := os.Hostname()
	if err != nil || host == "" {
		t.Skipf("no host name: %v", err)
	}
	bin := agentbusBinary(t)
	home := t.TempDir()
	env := append(ownEnv(t).Environ(), "AGENTBUS_HOME="+home)
	var up *upProc
	t.Cleanup(func() { waitRunnerGone(t, home, up.listens()) })
	up = startUp(t, bin, "up", "", env)
	x := &xproc{t: t, bin: bin, serverHome: home, base: "http://" + up.addr, tok: readToken(t, home)}
	waitFor(t, "the built-in runner is online as "+host, func() bool {
		r, ok := x.runnerNamed(host)
		return ok && r.Online
	})
}
