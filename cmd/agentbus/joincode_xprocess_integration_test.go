//go:build integration

package main

import (
	"bytes"
	"encoding/json"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/staysup/agentbus/event"
)

// A machine joins with a code a key made ahead, across processes: control, then
// agentbus join, which nobody approves, then the runner it says how to start,
// which takes a turn. The code works for no second machine, nor once it has
// expired, nor once its maker's key may approve no machine; a plain one takes
// over no listed machine. The record says whose code let the machine in, and no
// file of either machine and no log holds a code.
func TestXProcAMachineJoinsWithACode(t *testing.T) {
	t.Parallel()
	clock := filepath.Join(t.TempDir(), "clock")
	x := startServerEnv(t, []string{"AGENTBUS_TEST_CLOCK_SKEW_FILE=" + clock}, "claude")
	x.setAgentEnv(`ABTEST_FAKE_STDOUT={"type":"result","session_id":"s1","result":"done"}`)

	makeKey := func(name string) (id, key string) {
		t.Helper()
		var k struct{ ID, Key string }
		if code, raw := x.post("/api/v0/keys", map[string]any{"name": name}); code != http.StatusCreated || json.Unmarshal(raw, &k) != nil {
			t.Fatalf("make a key: %d", code)
		}
		return k.ID, k.Key
	}
	var codes []string
	makeCode := func(key, machine string) string {
		t.Helper()
		var body any
		if machine != "" {
			body = map[string]any{"machine": machine}
		}
		var c struct{ Code string }
		if code, raw := doAs(t, x, key, "POST", "/api/v0/runners/codes", body); code != 200 || json.Unmarshal(raw, &c) != nil || c.Code == "" {
			t.Fatalf("make a join code: %d %s", code, raw)
		}
		codes = append(codes, c.Code)
		return c.Code
	}
	var said strings.Builder
	join := func(code, name, home string, fromEnv bool) (string, error) {
		t.Helper()
		args := []string{"join", x.base, addOnly, "-name", name}
		env := append(ownEnv(t).Environ(), runnerFolderEnv(home))
		if fromEnv {
			env = append(env, joinCodeEnv+"="+code)
		} else {
			args = append(args, codeStdin)
		}
		cmd := exec.Command(x.bin, args...)
		cmd.Env = env
		if !fromEnv {
			cmd.Stdin = strings.NewReader(code + "\n")
		}
		out, err := cmd.CombinedOutput()
		said.Write(out)
		return string(out), err
	}
	refused := func(what, out string, err error, want string) {
		t.Helper()
		if err == nil || strings.Count(strings.TrimSpace(out), "\n") != 0 || !strings.Contains(out, want) {
			t.Fatalf("%s: %v\n%s\nwant one line with %q", what, err, out, want)
		}
	}

	makerID, maker := makeKey("assistant")
	first, home, folder := makeCode(maker, ""), t.TempDir(), t.TempDir()
	if out, err := join(first, "far", home, false); err != nil {
		t.Fatalf("join: %v\n%s", err, out)
	}
	out, err := join(first, "second", t.TempDir(), true)
	refused("a second machine with the code", out, err, "wrong, used or expired")

	// The runner it joined as takes a turn.
	x.runRunnerAt(x.base, "far", home, folder)
	f := x.folders()[0]
	turn := func() {
		t.Helper()
		code, st := x.startTurnX(map[string]any{"agent": "claude", "folder_ref": f.Ref, "machine": f.Machine, "prompt": "hello"})
		if code/100 != 2 {
			t.Fatalf("start: %d %+v", code, st)
		}
		x.waitTurnEnd(st.Turn, "completed")
	}
	turn()

	// Its folder again, with a plain code: nothing changes, and it still works.
	statePath := filepath.Join(stateOf(home), runnerState)
	before, _ := os.ReadFile(statePath)
	out, err = join(makeCode(maker, ""), "far", home, false)
	refused("a listed machine with a plain code", out, err, "needs a code made for that id")
	if after, _ := os.ReadFile(statePath); !bytes.Equal(before, after) {
		t.Error("the refused join changed the machine's identity")
	}
	turn()

	// A key narrowed since, and a code past its 10 minutes.
	narrowedID, narrowed := makeKey("narrowed")
	late := makeCode(narrowed, "")
	if code, raw := x.do("PATCH", "/api/v0/keys/"+narrowedID, map[string]any{"version": 1,
		"policy": map[string]any{"forbid": []any{map[string]any{"action": "approveMachine"}}}}); code != 200 {
		t.Fatalf("narrow: %d %s", code, raw)
	}
	out, err = join(late, "third", t.TempDir(), false)
	refused("a code whose maker lost the right", out, err, "may no longer approve a machine")
	expired := makeCode(maker, "")
	moveClockOn(t, clock, 11*time.Minute)
	out, err = join(expired, "fourth", t.TempDir(), true)
	refused("an expired code", out, err, "wrong, used or expired")

	// With a code of its own the machine joins again, and is the same one.
	if out, err := join(makeCode(maker, f.Machine), "far", home, true); err != nil {
		t.Fatalf("the machine again: %v\n%s", err, out)
	}
	var list struct {
		Runners []struct{ ID string }
		Pending []any
	}
	if code, raw := x.get("/api/v0/runners"); code != 200 || json.Unmarshal(raw, &list) != nil || len(list.Runners) != 1 || list.Runners[0].ID != f.Machine || len(list.Pending) != 0 {
		t.Fatalf("machines: %d %s", code, raw)
	}
	enrolled := x.onControl(event.RunnerEnrolled)
	if len(enrolled) != 2 {
		t.Errorf("%d runner.enrolled, want 2", len(enrolled))
	}
	for _, e := range enrolled {
		if e.Runner != f.Machine || e.By == nil || e.By.KeyID != makerID {
			t.Errorf("runner.enrolled: %s by %+v, want %s by %s", e.Runner, e.By, f.Machine, makerID)
		}
	}

	holds := func(where string, b []byte) {
		for _, c := range codes {
			if bytes.Contains(b, []byte(c)) {
				t.Errorf("%s holds a join code", where)
			}
		}
	}
	x.whileStopped(func() {
		for _, dir := range []string{x.serverHome, home} {
			files := 0
			_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
				if err == nil && !d.IsDir() {
					if b, err := os.ReadFile(p); err == nil {
						files++
						holds(p, b)
					}
				}
				return nil
			})
			if files == 0 {
				t.Errorf("no file read in %s", dir)
			}
		}
	})
	holds("a log", []byte(x.logText()))
	holds("what join printed", []byte(said.String()))
}

// A removed machine comes back with a plain code of the key it joined with, run on that
// machine. Another key's code is refused there, and both are told what to do in one line.
func TestXProcARemovedMachineComesBackForItsOwnKey(t *testing.T) {
	t.Parallel()
	x := startServer(t)
	key := func(name string) (id, value string) {
		t.Helper()
		var k struct{ ID, Key string }
		if code, raw := x.post("/api/v0/keys", map[string]any{"name": name}); code != http.StatusCreated || json.Unmarshal(raw, &k) != nil {
			t.Fatalf("make a key: %d", code)
		}
		return k.ID, k.Key
	}
	_, alice := key("alice")
	bobID, bob := key("bob")
	home := t.TempDir()
	join := func(maker string) (string, error) {
		t.Helper()
		var c struct{ Code string }
		if code, raw := doAs(t, x, maker, "POST", "/api/v0/runners/codes", nil); code != 200 || json.Unmarshal(raw, &c) != nil {
			t.Fatalf("make a join code: %d", code)
		}
		cmd := exec.Command(x.bin, "join", x.base, "-name", "box", addOnly)
		cmd.Env = append(ownEnv(t).Environ(), runnerFolderEnv(home), joinCodeEnv+"="+c.Code)
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	list := func() (l struct {
		Runners []struct {
			ID    string
			KeyID string `json:"key_id"`
		}
	}) {
		t.Helper()
		if code, raw := x.get("/api/v0/runners"); code != 200 || json.Unmarshal(raw, &l) != nil {
			t.Fatalf("machines: %d %s", code, raw)
		}
		return l
	}
	if out, err := join(bob); err != nil {
		t.Fatalf("join: %v\n%s", err, out)
	}
	machine := list().Runners[0].ID
	if code, raw := doAs(t, x, alice, "POST", "/api/v0/runners/"+machine+"/remove", nil); code != http.StatusForbidden {
		t.Errorf("alice removes bob's machine: %d %s", code, raw)
	}
	if code, raw := doAs(t, x, bob, "POST", "/api/v0/runners/"+machine+"/remove", nil); code != http.StatusNoContent {
		t.Fatalf("bob removes it: %d %s", code, raw)
	}
	before, _ := os.ReadFile(filepath.Join(stateOf(home), runnerState))
	out, err := join(alice)
	if after, _ := os.ReadFile(filepath.Join(stateOf(home), runnerState)); err == nil || !strings.Contains(out, "needs a code made for that id") || !bytes.Equal(before, after) || len(list().Runners) != 0 {
		t.Errorf("alice's code on bob's removed machine: %v\n%s", err, out)
	}
	if out, err := join(bob); err != nil {
		t.Fatalf("bob's code: %v\n%s", err, out)
	}
	if l := list().Runners; len(l) != 1 || l[0].ID != machine || l[0].KeyID != bobID {
		t.Errorf("machines: %+v, want %s back as bob's", l, machine)
	}
}
