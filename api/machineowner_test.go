package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/staysup/agentbus/policy"
	"github.com/staysup/agentbus/queue"
)

const box1, box2, neverBox = "con_00000000000000d1", "con_00000000000000d2", "con_00000000000000d9"

// giveMachine makes machine key's, as if it had joined with a code of that key.
func giveMachine(t *testing.T, e *env, machine, key string) {
	t.Helper()
	execDB(t, e.jobsDB, `UPDATE runners SET key = '`+key+`' WHERE json_extract(caps, '$.machine') = '`+machine+`'`)
}

// letIn joins machine with a code made by bearer for only ("" for a plain one).
func (x *sightEnv) letIn(t *testing.T, bearer, only, machine string) (int, string, string) {
	t.Helper()
	status, in, raw := joinWith(t, x.env, joinCodeAs(t, x.env, bearer, only), machine)
	return status, in.Token, raw
}

// joined is letIn with a plain code, which must let machine in.
func (x *sightEnv) joined(t *testing.T, bearer, machine string) (token string) {
	t.Helper()
	status, token, raw := x.letIn(t, bearer, "", machine)
	if status != http.StatusCreated {
		t.Fatalf("join %s: %d %s", machine, status, raw)
	}
	return token
}

func (x *sightEnv) remove(t *testing.T, bearer, machine string) {
	t.Helper()
	if code, raw := with(t, x.env, bearer, "POST", "/api/v0/runners/"+machine+"/remove", ""); code != http.StatusNoContent {
		t.Fatalf("remove %s: %d %s", machine, code, raw)
	}
}

// ownerOf is the key machine belongs to, "" when it is not listed.
func (x *sightEnv) ownerOf(t *testing.T, machine string) string {
	t.Helper()
	for _, m := range machinesOf(t, x.env).Runners {
		if m.ID == machine {
			return m.KeyID
		}
	}
	return ""
}

// A machine belongs to the key it joined with. That key and those above it change it, and
// no other: another person's key, an agent's below that one, or an agent's below its own
// key, whatever their lines allow. Every route that changes a machine is walked, and one
// that is added must be here. Of a machine in no list, nobody else is told a thing: the
// answer is the one for a machine that never was.
func TestOnlyItsKeyAndThoseAboveChangeAMachine(t *testing.T) {
	t.Parallel()
	x := newSightEnv(t)
	x.joined(t, x.bob.key.Key, box1)

	type act struct{ method, path, body string }
	acts := map[string]act{"newJoinCode": {"POST", "/api/v0/runners/codes", `{"machine":"{id}"}`}}
	bodies := map[string]string{"setTurnsAtOnce": `{"turns_at_once":3}`, "setMachineLabel": "", "removeMachineLabel": "", "removeRunner": ""}
	for _, rt := range routes {
		change := rt.level != policy.Read && (rt.tag == "Machines" || strings.Contains(rt.path, "/runners"))
		_, walked := bodies[rt.op]
		if rt.op == "newJoinCode" {
			continue // its body names the machine: its handler asks
		}
		if change != walked || change != (rt.res == policy.Machine) {
			t.Errorf("%s %s changes a machine: %t, is asked whose it is: %t, is in this test: %t", rt.method, rt.path, change, rt.res == policy.Machine, walked)
		}
		if walked {
			acts[rt.op] = act{rt.method, strings.Replace(rt.path, "{label}", "gpu", 1), bodies[rt.op]}
		}
	}
	if len(acts) != len(bodies)+1 {
		t.Fatalf("%d acts of %d", len(acts), len(bodies)+1)
	}
	do := func(bearer, op, machine string) (int, string) {
		a := acts[op]
		return with(t, x.env, bearer, a.method, strings.Replace(a.path, "{id}", machine, 1), strings.Replace(a.body, "{id}", machine, 1))
	}
	others := map[string]string{"alice": x.alice.key.Key, "alice's agent": "tok_" + x.alice.turn, "bob's agent": "tok_" + x.bob.turn}
	for who, bearer := range others {
		for op := range acts {
			if code, raw := do(bearer, op, box1); code != http.StatusForbidden || !strings.Contains(raw, "it is another key's") {
				t.Errorf("%s, %s on bob's machine: %d %s, want 403", who, op, code, raw)
			}
			code, raw := do(bearer, op, neverBox)
			if code != http.StatusNotFound {
				t.Errorf("%s, %s on no machine: %d %s, want 404", who, op, code, raw)
			}
		}
	}
	// A line on it gives nothing, on any key: none names a machine.
	line := policy.Root()
	line.Allow = append(line.Allow, policy.Rule{Action: "permissions", On: "Machine::" + box1}, policy.Rule{Action: "permissions", On: "Machine::**"})
	x.lines(t, x.keyID(t), line)
	if code, raw := do(x.alice.key.Key, "setTurnsAtOnce", box1); code != http.StatusForbidden {
		t.Errorf("alice, with a line of the root's on the machine: %d %s", code, raw)
	}
	for _, who := range []string{x.bob.key.Key, token} {
		for _, op := range []string{"newJoinCode", "setTurnsAtOnce", "setMachineLabel", "removeMachineLabel"} {
			if code, raw := do(who, op, box1); code/100 != 2 {
				t.Errorf("its own key or the root, %s: %d %s", op, code, raw)
			}
		}
	}
	// Its key's own lines still hold.
	x.lines(t, x.bob.key.ID, policy.Spec{Forbid: []policy.Rule{{Action: "setTurnsAtOnce"}}})
	if code, raw := do(x.bob.key.Key, "setTurnsAtOnce", box1); code != http.StatusForbidden || strings.Contains(raw, "another key's") {
		t.Errorf("bob, forbidden by a line: %d %s", code, raw)
	}
	if code, raw := do(x.bob.key.Key, "removeRunner", box1); code != http.StatusNoContent {
		t.Fatalf("bob removes it: %d %s", code, raw)
	}
	for who, bearer := range others {
		for op := range acts {
			c1, gone := do(bearer, op, box1)
			c2, never := do(bearer, op, neverBox)
			if c1 != http.StatusNotFound || c1 != c2 || gone != never {
				t.Errorf("%s, %s: of bob's removed machine %d %s, of one that never was %d %s", who, op, c1, gone, c2, never)
			}
		}
	}

	// What alice's agent let in is its key's, and alice's, and not bob's.
	x.joined(t, "tok_"+x.alice.turn, box2)
	for who, want := range map[string]int{"tok_" + x.alice.turn: 200, x.alice.key.Key: 200, x.bob.key.Key: 403} {
		if code, raw := do(who, "setTurnsAtOnce", box2); code != want {
			t.Errorf("a machine of alice's agent: %d %s, want %d", code, raw, want)
		}
	}
	// One with no key recorded is the root's.
	execDB(t, x.jobsDB, `UPDATE runners SET key = '' WHERE json_extract(caps, '$.machine') = '`+box2+`'`)
	for who, want := range map[string]int{x.alice.key.Key: 403, token: 200} {
		if code, raw := do(who, "setTurnsAtOnce", box2); code != want {
			t.Errorf("a machine with no key: %d %s, want %d", code, raw, want)
		}
	}
}

// A code for a machine is asked again whose the machine is as it is used.
func TestAMachinesCodeIsAskedAgainAtUse(t *testing.T) {
	t.Parallel()
	x := newSightEnv(t)
	x.joined(t, x.bob.key.Key, box1)
	bobs := joinCodeAs(t, x.env, x.bob.key.Key, box1)
	// The root takes the machine in between: it is the root's now.
	status, roots, raw := x.letIn(t, token, box1, box1)
	if status != http.StatusCreated || x.ownerOf(t, box1) != x.keyID(t) {
		t.Fatalf("the root's code for bob's machine: %d %s", status, raw)
	}
	if status, _, raw := joinWith(t, x.env, bobs, box1); status != http.StatusUnauthorized {
		t.Errorf("bob's code, the machine not his any more: %d %s, want 401", status, raw)
	}
	if !beats(t, x.env, roots) || x.ownerOf(t, box1) != x.keyID(t) {
		t.Error("a refused join took the machine")
	}

	// A key below bob's, and then bob's ended.
	carol := makeKeyAs(t, x.env, x.bob.key.Key, "carol")
	x.joined(t, carol.Key, box2)
	code := joinCodeAs(t, x.env, carol.Key, box2)
	if c, raw := with(t, x.env, token, "DELETE", "/api/v0/keys/"+x.bob.key.ID, ""); c/100 != 2 {
		t.Fatalf("revoke: %d %s", c, raw)
	}
	if status, _, raw := joinWith(t, x.env, code, box2); status != http.StatusUnauthorized {
		t.Errorf("a code of a key whose maker ended: %d %s, want 401", status, raw)
	}
	if status, _, raw := x.letIn(t, token, box2, box2); status != http.StatusCreated {
		t.Errorf("the root's code for a machine of a key that ended: %d %s", status, raw)
	}
}

// A plain code takes back a removed machine of its maker's, with its sessions and its
// labels, and never another's: a machine's id is only what the caller says. Alice's
// refusal is, word for word, the one for a machine that is joined, so it tells her of no
// removed machine, and bob's session stays as the removal left it.
func TestAPlainCodeTakesBackOnlyItsMakersRemovedMachine(t *testing.T) {
	t.Parallel()
	x := newSightEnv(t)
	bob := x.bob.key.Key
	first := x.joined(t, bob, box1)
	for _, set := range []struct{ path, body string }{{"/labels/gpu", ""}, {"/turns-at-once", `{"turns_at_once":9}`}} {
		if code, raw := with(t, x.env, bob, "PUT", "/api/v0/runners/"+box1+set.path, set.body); code != 200 {
			t.Fatalf("set: %d %s", code, raw)
		}
	}
	waited := x.turnBy(t, bob, `{"agent":"Mason","prompt":"bob's work","scratch":"own","on":"`+box1+`"}`)
	again := func() (int, string) {
		return with(t, x.env, bob, "POST", "/api/v0/turns", `{"session":"`+waited.Session+`","prompt":"go on"}`)
	}

	// Still joined, no plain code takes it, bob's and the root's neither.
	var taken string
	for _, who := range []string{x.alice.key.Key, bob, token} {
		status, _, raw := x.letIn(t, who, "", box1)
		if status != http.StatusConflict || !strings.Contains(raw, "needs a code made for it") {
			t.Errorf("a plain code with a joined machine's id: %d %s, want 409", status, raw)
		}
		taken = raw
	}
	if !beats(t, x.env, first) {
		t.Fatal("a refused join ended the machine's token")
	}
	execDB(t, x.jobsDB, `UPDATE runners SET seen = 0`) // it went away
	x.remove(t, bob, box1)

	for who, bearer := range map[string]string{"alice": x.alice.key.Key, "alice's agent": "tok_" + x.alice.turn, "bob's agent": "tok_" + x.bob.turn} {
		status, token, raw := x.letIn(t, bearer, "", box1)
		if status != http.StatusConflict || raw != taken || token != "" {
			t.Errorf("%s's code with bob's removed id: %d %s, want the 409 of a joined one: %s", who, status, raw, taken)
		}
	}
	if x.ownerOf(t, box1) != "" {
		t.Error("the removed machine is listed")
	}
	if code, raw := again(); code != http.StatusConflict {
		t.Errorf("bob's session, its machine removed: %d %s", code, raw)
	}

	back := x.joined(t, bob, box1)
	if !beats(t, x.env, back) || beats(t, x.env, first) || x.ownerOf(t, box1) != x.bob.key.ID {
		t.Error("bob's machine is not back as his, with a token of its own")
	}
	m := machinesOf(t, x.env).Runners
	for _, r := range m {
		if r.ID == box1 && (len(r.LabelsSet) != 1 || r.CapacitySet) {
			t.Errorf("taken back: labels %v, turns at once set %t; want its label, and its default", r.LabelsSet, r.CapacitySet)
		}
	}
	if j := turnJob(t, x.env, waited.Turn); j.State != queue.Failed {
		t.Errorf("what waited when it was removed is %s, want ended", j.State)
	}
	if code, raw := again(); code/100 != 2 {
		t.Errorf("bob's session, its machine back: %d %s", code, raw)
	}

	// The root takes back bob's too, and it is the root's from then on.
	execDB(t, x.jobsDB, `UPDATE runners SET seen = 0`)
	x.remove(t, token, box1)
	x.joined(t, token, box1)
	if x.ownerOf(t, box1) != x.keyID(t) {
		t.Error("the machine the root's code let in is not the root's")
	}
	var refused struct{ Error string }
	if json.Unmarshal([]byte(taken), &refused) != nil || strings.Contains(refused.Error, "knows") || strings.Contains(refused.Error, "removed") {
		t.Errorf("the refusal tells of a machine: %s", taken)
	}
}

// A machine that changes hands after the door let an act of its old key pass, and before
// the act is written, is not changed by it: whose it is is asked again in the write. The
// old key is answered as the door answers it from then on, and a machine removed meanwhile
// is not there for it. The new key's own act, and the old one's with no change between,
// go through.
func TestAMachineThatChangesHandsIsNotChangedByItsOldKey(t *testing.T) {
	t.Parallel()
	x := newSightEnv(t)
	bob := x.bob.key.Key
	path := "/api/v0/runners/" + box1
	state := func() string {
		t.Helper()
		if _, err := x.q.Machine(queue.DefaultTeam, box1); err != nil {
			return "removed"
		}
		for _, m := range machinesOf(t, x.env).Runners {
			if m.ID == box1 {
				b, _ := json.Marshal([]any{m.KeyID, m.LabelsSet, m.Capacity, m.CapacitySet})
				return string(b)
			}
		}
		return "not listed"
	}
	for name, act := range map[string]struct {
		method, path, body string
		ok                 int
	}{
		"turns at once": {"PUT", path + "/turns-at-once", `{"turns_at_once":7}`, http.StatusOK},
		"set a label":   {"PUT", path + "/labels/new", "", http.StatusOK},
		"drop a label":  {"DELETE", path + "/labels/kept", "", http.StatusOK},
		"remove":        {"POST", path + "/remove", "", http.StatusNoContent},
	} {
		// Bob's, with a label, and off, so each act would go through.
		if status, _, raw := x.letIn(t, token, "", box1); status != http.StatusCreated && status != http.StatusConflict {
			t.Fatalf("%s: join: %d %s", name, status, raw)
		}
		if code, raw := with(t, x.env, token, "PUT", path+"/labels/kept", ""); code != http.StatusOK {
			t.Fatalf("%s: label: %d %s", name, code, raw)
		}
		giveMachine(t, x.env, box1, x.bob.key.ID)

		var taken string
		rec := serveHooked(t, x.env, bob, act.method, act.path, act.body, nil, func() {
			if status, _, raw := x.letIn(t, token, box1, box1); status != http.StatusCreated {
				t.Fatalf("%s: the root takes it: %d %s", name, status, raw)
			}
			taken = state()
		})
		if now := state(); now != taken || !strings.Contains(now, x.keyID(t)) {
			t.Errorf("%s: bob's act changed the root's machine: %s, want %s", name, now, taken)
		}
		code, door := with(t, x.env, bob, act.method, act.path, act.body)
		if rec.Code != http.StatusForbidden || rec.Code != code || rec.Body.String() != door {
			t.Errorf("%s: answered %d %s, want the door's %d %s", name, rec.Code, rec.Body, code, door)
		}

		// The root takes it and removes it in between: to bob it is not there.
		giveMachine(t, x.env, box1, x.bob.key.ID)
		rec = serveHooked(t, x.env, bob, act.method, act.path, act.body, nil, func() {
			if status, _, raw := x.letIn(t, token, box1, box1); status != http.StatusCreated {
				t.Fatalf("%s: the root takes it again: %d %s", name, status, raw)
			}
			x.remove(t, token, box1)
		})
		code, door = with(t, x.env, bob, act.method, act.path, act.body)
		if rec.Code != http.StatusNotFound || rec.Code != code || rec.Body.String() != door {
			t.Errorf("%s, removed meanwhile: answered %d %s, want the door's %d %s", name, rec.Code, rec.Body, code, door)
		}

		// With no change between, it is bob's to do.
		x.joined(t, token, box1)
		giveMachine(t, x.env, box1, x.bob.key.ID)
		if rec := serveHooked(t, x.env, bob, act.method, act.path, act.body, nil, func() {}); rec.Code != act.ok {
			t.Errorf("%s, bob's own machine: %d %s, want %d", name, rec.Code, rec.Body, act.ok)
		}
	}
}
