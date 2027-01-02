package api

// Where an agent's package needs something of a machine, and one lacks it: no
// session of the agent opens there, whichever way it is asked for, and the
// agent's own answer says so before anybody asks.

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/staysup/agentbus/packages"
	"github.com/staysup/agentbus/queue"
)

const needsLinux = `{"runner":[{"os":"linux","how":"h"}]}`

// jobsIn is how many jobs e's queue holds.
func jobsIn(t *testing.T, e *env) int {
	t.Helper()
	all, err := e.q.List(queue.DefaultTeam, queue.Filter{}, 1000)
	if err != nil {
		t.Fatal(err)
	}
	return len(all)
}

// Every way a session opens, on a machine that lacks what its agent needs: each is
// refused in the words of a turn there, and leaves nothing. Once the machine has it,
// each opens.
func TestNoSessionOpensWhereItsAgentCannotRun(t *testing.T) {
	t.Parallel()
	x := newTimerEnv(t)
	e := x.env
	servePackage(t, e, "1", needsLinux)
	role := saveAgent(t, e, "POST", "/api/v0/agents", `{"from":{"package":"test_role"}}`).ID
	ref, machine := e.folderRef(t, namedDir(t, "held"))
	ws := e.makeWorkspace(t, ref, machine, false)
	runs := func(goos string) {
		t.Helper()
		onJobs(t, e, `UPDATE runners SET name = 'studio', caps = json_set(caps, '$.os', ?, '$.scratch', json('true'), '$.clis', json(?))`, goos, `[{"name":"claude","installed":true,"version":"2"}]`)
	}
	runs("darwin")

	// The turns that ask are of an agent that needs nothing: one in the folder, and
	// one in a scratch that is on the machine only since its first turn started there.
	asks := func(body string) string {
		t.Helper()
		code, _, raw := postTurnBody(t, e, body)
		turn := startedOf(t, code, raw).Turn
		startedOn(t, e, e.reporter, turn)
		return "tok_" + turn
	}
	inFolder := asks(fmt.Sprintf(`{"agent":"Writer","folder_ref":%q,"prompt":"hi"}`, ref))
	inScratch := asks(`{"agent":"Writer","prompt":"hi"}`)
	// A workspace whose typed folder its machine has not checked yet.
	code, raw := with(t, e, token, "POST", "/api/v0/workspaces", fmt.Sprintf(`{"folder":%q,"machine":%q,"mode":"direct","idempotency_key":"pending"}`, t.TempDir(), machine))
	var check struct{ Result FolderCheckResult }
	if code != http.StatusAccepted || json.Unmarshal([]byte(raw), &check) != nil || check.Result.Workspace == "" {
		t.Fatalf("a typed folder's workspace: %d %s", code, raw)
	}

	const (
		named   = "Role cannot run on studio: its package test_role needs Linux, and studio runs macOS. Start a new session on a Linux machine."
		unnamed = "This agent cannot run on its session's machine: it needs Linux, which that machine does not run. Start a new session on a Linux machine."
	)
	const sessions, turns = "/api/v0/sessions", "/api/v0/turns"
	ways := []struct {
		name, as, path, body string
		opens                int
	}{
		{"a folder", token, sessions, fmt.Sprintf(`{"agent":%q,"folder_ref":%q,"machine":%q}`, role, ref, machine), http.StatusCreated},
		{"a folder, its machine left out", token, sessions, fmt.Sprintf(`{"agent":%q,"folder_ref":%q}`, role, ref), http.StatusCreated},
		// It opens once its machine has checked it, so here the check is what is made.
		{"a typed folder", token, sessions, fmt.Sprintf(`{"agent":%q,"folder":%q,"machine":%q}`, role, t.TempDir(), machine), http.StatusAccepted},
		{"a workspace", token, sessions, fmt.Sprintf(`{"agent":%q,"workspace":%q}`, role, ws), http.StatusCreated},
		{"a workspace still being made", token, sessions, fmt.Sprintf(`{"agent":%q,"workspace":%q}`, role, check.Result.Workspace), http.StatusCreated},
		{"a scratch of its own on the machine", token, sessions, fmt.Sprintf(`{"agent":%q,"scratch":"own","machine":%q}`, role, machine), http.StatusCreated},
		{"asked from a folder", inFolder, sessions, fmt.Sprintf(`{"agent":%q}`, role), http.StatusCreated},
		{"asked from a folder, for a folder", inFolder, sessions, fmt.Sprintf(`{"agent":%q,"folder_ref":%q}`, role, ref), http.StatusCreated},
		{"asked from a scratch, for one of its own", inScratch, sessions, fmt.Sprintf(`{"agent":%q,"scratch":"own"}`, role), http.StatusCreated},
		{"asked from a scratch, for the same one", inScratch, sessions, fmt.Sprintf(`{"agent":%q,"scratch":"asker"}`, role), http.StatusCreated},
		{"a first turn in a folder", token, turns, fmt.Sprintf(`{"agent":%q,"prompt":"hi","folder_ref":%q}`, role, ref), http.StatusAccepted},
		{"a first turn in a scratch on the machine", token, turns, fmt.Sprintf(`{"agent":%q,"prompt":"hi","scratch":"own","on":"studio"}`, role), http.StatusAccepted},
		{"a first turn asked from a folder", inFolder, turns, fmt.Sprintf(`{"agent":%q,"prompt":"hi"}`, role), http.StatusAccepted},
		{"a first turn asked from a scratch, in it", inScratch, turns, fmt.Sprintf(`{"agent":%q,"prompt":"hi","scratch":"asker"}`, role), http.StatusAccepted},
	}
	send := func(as, path, body, key string) (int, string) {
		return with(t, e, as, "POST", path, strings.TrimSuffix(body, "}")+`,"idempotency_key":"`+key+`"}`)
	}
	for i, w := range ways {
		before, jobs := leftNow(t, e), jobsIn(t, e)
		code, raw := send(w.as, w.path, w.body, fmt.Sprintf("way-%d", i))
		var got struct{ Error string }
		if code != http.StatusConflict || json.Unmarshal([]byte(raw), &got) != nil || got.Error != named {
			t.Errorf("%s: %d %s\nwant 409 %s", w.name, code, raw, named)
		}
		if now := leftNow(t, e); now != before || jobsIn(t, e) != jobs {
			t.Errorf("%s: refused, and left %+v and %d jobs, was %+v and %d", w.name, now, jobsIn(t, e), before, jobs)
		}
	}
	// A key that may not list machines is told no machine's name.
	plain := keyWith(t, e, token, "plain", `"policy":{"forbid":[{"action":"listRunners"}]}`).Key
	if code, raw := with(t, e, plain, "POST", sessions, ways[0].body); code != http.StatusConflict || !strings.Contains(raw, unnamed) {
		t.Errorf("a key that may not list machines: %d %s", code, raw)
	}

	// The same requests, with the keys that were refused, once the machine has it.
	runs("linux")
	for i, w := range ways {
		if code, raw := send(w.as, w.path, w.body, fmt.Sprintf("way-%d", i)); code != w.opens {
			t.Errorf("%s, with what it needs there: %d %s, want %d", w.name, code, raw, w.opens)
		}
	}
	// A session that is open is answered to its key, whatever its machine lost since.
	runs("darwin")
	if code, raw := send(token, sessions, ways[0].body, "way-0"); code != http.StatusCreated {
		t.Errorf("a retry of a session that is open: %d %s", code, raw)
	}

	// Last, as the clock moves on: a timer says it in the record, naming no machine.
	x.made(t, token, fmt.Sprintf(`{"every":"1h","key":"test","turn":{"agent":%q,"prompt":"hi","folder_ref":%q,"on":"studio"}}`, role, ref))
	before, jobs := leftNow(t, e), jobsIn(t, e)
	if n := x.after(t, time.Hour); n != 0 || leftNow(t, e) != before || jobsIn(t, e) != jobs {
		t.Errorf("a timer started %d turns, and left %+v, was %+v", n, leftNow(t, e), before)
	}
	if s := x.skips(t); len(s) != 1 || !strings.Contains(s[0].Error, unnamed) {
		t.Errorf("a timer: %+v, want %q", s, unnamed)
	}
	runs("linux")
	if n := x.after(t, time.Hour); n != 1 {
		t.Errorf("a timer, with what it needs there, started %d turns", n)
	}
}

// A machine that has not said what it has, or that has it and is away, refuses no
// session: a turn there waits. Nor does one refuse an agent that kept no needs, made
// before its package had any.
func TestASessionOpensWhereItsTurnsWouldWait(t *testing.T) {
	t.Parallel()
	e := newJobsEnv(t)
	withAgents(t, e)
	servePackage(t, e, "1", "")
	old := saveAgent(t, e, "POST", "/api/v0/agents", `{"from":{"package":"test_role"},"name":"Old"}`)
	servePackage(t, e, "2", needsLinux)
	role := saveAgent(t, e, "POST", "/api/v0/agents", `{"from":{"package":"test_role"}}`)
	ref, machine := e.folderRef(t, t.TempDir())
	opens := func(when string, ag SavedAgent) {
		t.Helper()
		code, made, raw := folderSession(t, e, fmt.Sprintf(`{"agent":%q,"folder_ref":%q,"machine":%q}`, ag.ID, ref, machine))
		if code != http.StatusCreated {
			t.Errorf("%s: %d %s", when, code, raw)
			return
		}
		if code, raw := with(t, e, token, "POST", "/api/v0/turns", `{"session":"`+made.Session+`","prompt":"hi"}`); code != http.StatusAccepted {
			t.Errorf("%s, a turn: %d %s", when, code, raw)
		}
		if got := readAgent(t, e, token, ag); got.CannotRunOn != nil {
			t.Errorf("%s: cannot_run_on %+v", when, got.CannotRunOn)
		}
	}
	claude := `[{"name":"claude","installed":true,"version":"2"}]`
	onJobs(t, e, `UPDATE runners SET caps = json_set(caps, '$.os', 'linux', '$.clis', json(?)), seen = ?`, claude, time.Now().Add(-time.Hour).UnixNano())
	opens("it is away", role)
	onJobs(t, e, `UPDATE runners SET caps = json_remove(caps, '$.clis'), seen = ?`, time.Now().UnixNano())
	opens("it has not said", role)
	onJobs(t, e, `UPDATE runners SET caps = json_set(caps, '$.os', 'darwin', '$.clis', json(?))`, claude)
	opens("an agent that kept no needs", old)
	if got := readAgent(t, e, token, role); len(got.CannotRunOn) != 1 {
		t.Errorf("the agent with needs, there: %+v", got.CannotRunOn)
	}
}

// readAgent is ag as tok reads it, the same alone and in the list.
func readAgent(t *testing.T, e *env, tok string, ag SavedAgent) (one SavedAgent) {
	t.Helper()
	_, raw := with(t, e, tok, "GET", "/api/v0/agents/"+string(ag.ID), "")
	_, all := with(t, e, tok, "GET", "/api/v0/agents", "")
	var l AgentList
	if json.Unmarshal([]byte(raw), &one) != nil || json.Unmarshal([]byte(all), &l) != nil || !slices.ContainsFunc(l.Agents, func(a SavedAgent) bool {
		return a.ID == one.ID && slices.Equal(a.CannotRunOn, one.CannotRunOn)
	}) {
		t.Fatalf("the read and the list differ: %s\n%s", raw, all)
	}
	return one
}

// An agent's answer names each machine it cannot run on, with the words a session
// there is refused with, to a key that may list the machines and to no other.
func TestAnAgentSaysWhichMachinesItCannotRunOn(t *testing.T) {
	t.Parallel()
	const macID, oldID, boxID, newID = "con_00000000000000aa", "con_00000000000000bb", "con_00000000000000cc", "con_00000000000000dd"
	e := newJobsEnv(t)
	withAgents(t, e)
	servePackage(t, e, "1", `{"runner":[{"os":"linux","how":"h"},{"name":"claude","version":">=2","how":"h","short":"Update it"}]}`)
	ag := saveAgent(t, e, "POST", "/api/v0/agents", `{"from":{"package":"test_role"}}`)
	if ag.CannotRunOn != nil {
		t.Errorf("with no machine: %+v", ag.CannotRunOn)
	}
	machineWith(t, e.q, "mac", macID, "darwin", "claude 2.1")
	machineWith(t, e.q, "old-box", oldID, "linux", "claude 1")
	machineWith(t, e.q, "new-box", newID, "linux") // has not probed yet
	const oldWhy = "Role cannot run on old-box: its package test_role needs claude >=2, and old-box has 1. Update it there."
	check := func(when string, want ...MachineRefusal) {
		t.Helper()
		got := readAgent(t, e, token, ag).CannotRunOn
		slices.SortFunc(got, func(a, b MachineRefusal) int { return strings.Compare(a.Machine, b.Machine) })
		if !slices.Equal(got, want) {
			t.Errorf("%s: %+v\nwant %+v", when, got, want)
		}
	}
	check("none has it", MachineRefusal{macID, "Role cannot run on mac: its package test_role needs Linux, and mac runs macOS. Start a new session on a Linux machine."},
		MachineRefusal{oldID, oldWhy})
	machineWith(t, e.q, "box", boxID, "linux", "claude 2.1")
	want := []MachineRefusal{{macID, "Role cannot run on mac: its package test_role needs Linux, and mac runs macOS. Start a new session on a Linux machine, such as box."}, {oldID, oldWhy}}
	check("one has it", want...)
	for _, r := range want {
		code, raw := with(t, e, token, "POST", "/api/v0/sessions", fmt.Sprintf(`{"agent":%q,"scratch":"own","machine":%q}`, ag.ID, r.Machine))
		var got struct{ Error string }
		if code != http.StatusConflict || json.Unmarshal([]byte(raw), &got) != nil || got.Error != r.Why {
			t.Errorf("a session on %s: %d %s, want %q", r.Machine, code, raw, r.Why)
		}
	}
	plain := keyWith(t, e, token, "plain", `"policy":{"forbid":[{"action":"listRunners"}]}`).Key
	if got := readAgent(t, e, plain, ag).CannotRunOn; got != nil {
		t.Errorf("to a key that may not list machines: %+v", got)
	}
	e.api.cfg.Packages = &packages.Set{} // it is what the agent kept that counts
	check("its package gone", want...)
}
