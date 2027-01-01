package api

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/queue"
)

// A runner is born with one key: the one that made its join code, an agent's own when
// its turn did; the one that approved it by hand; or the root for one enrolled with
// control's token, as agentbus up's is. The list and the event of the join both say it,
// to who may read that key, and one from before it was recorded says none.
func TestARunnerIsBornWithAKey(t *testing.T) {
	t.Parallel()
	x := newSightEnv(t)
	e := x.env
	box := func(n string) string { return "con_00000000000000" + n }
	byCode, byTurn, byHand, enrolled, older := box("c1"), box("c2"), box("c3"), box("c4"), box("c5")
	for machine, bearer := range map[string]string{byCode: x.bob.key.Key, byTurn: "tok_" + x.bob.turn} {
		if code, _, raw := joinWith(t, e, joinCodeAs(t, e, bearer, ""), machine); code != http.StatusCreated {
			t.Fatalf("join: %d %s", code, raw)
		}
	}
	code, l, raw := joinWith(t, e, "", byHand)
	if code != http.StatusCreated || l.Code == "" {
		t.Fatalf("ask to join: %d %s", code, raw)
	}
	if code, raw := with(t, e, x.alice.key.Key, "POST", "/api/v0/runners/pending/"+l.Login+"/approve", `{"code":"`+l.Code+`"}`); code/100 != 2 {
		t.Fatalf("approve: %d %s", code, raw)
	}
	for _, m := range []string{enrolled, older} {
		if _, err := e.q.RegisterRunner(queue.DefaultTeam, m, nil, queue.HashToken("tok-"+m), &queue.Capabilities{Machine: m}); err != nil {
			t.Fatal(err)
		}
	}
	execDB(t, e.jobsDB, `UPDATE runners SET key = '' WHERE name = '`+older+`'`)
	tellDue(t, e)
	agentKey := turnJob(t, e, x.bob.turn).Spec.AgentKey
	want := map[string]string{byCode: x.bob.key.ID, byTurn: agentKey, byHand: x.alice.key.ID, enrolled: x.keyID(t), older: ""}
	seen := 0
	for _, m := range machinesOf(t, e).Runners {
		if key, ok := want[m.ID]; ok {
			if seen++; m.KeyID != key {
				t.Errorf("%s: key %q, want %q", m.ID, m.KeyID, key)
			}
		}
	}
	if seen != len(want) {
		t.Errorf("%d of %d machines are listed", seen, len(want))
	}
	told := 0
	for _, ev := range recorded(t, e, event.RunnerEnrolled) {
		if _, ok := want[ev.Runner]; ok {
			if told++; ev.KeyID != want[ev.Runner] {
				t.Errorf("the event of %s: key %q, want %q", ev.Runner, ev.KeyID, want[ev.Runner])
			}
		}
	}
	if told != 3 { // the two enrolled here made no request, and jobs tells of those
		t.Errorf("%d joins are recorded, want 3", told)
	}

	// Bob reads the keys that are his and his agent's, and is told of the others' machines
	// without whose they are, in the list and in the events.
	for _, m := range machinesAs(t, e, x.bob.key.Key).Runners {
		if his := m.ID == byCode || m.ID == byTurn; (m.KeyID != "") != his || his && m.KeyID != want[m.ID] {
			t.Errorf("%s to Bob: key %q", m.ID, m.KeyID)
		}
	}
	bobs := e.api.eventsFor(x.callerWith(t, x.bob.key.Key), "streamEvents")
	for _, rec := range recorded(t, e, event.RunnerEnrolled) {
		in, _ := json.Marshal(rec)
		out, ok := bobs.serves(in)
		var ev event.Event
		if !ok || json.Unmarshal(out, &ev) != nil {
			t.Errorf("Bob is not told of the join of %s: %s", rec.Runner, out)
		} else if his := ev.Runner == byCode || ev.Runner == byTurn; (ev.KeyID != "") != his {
			t.Errorf("the event of %s to Bob: key %q", ev.Runner, ev.KeyID)
		}
	}
	// One that may not read the key is told of the machine, and not whose it is.
	blind := makeKeyWith(t, x.autoEnv, token, `{"forbid":[{"action":"getKey"}]}`).Key
	var list RunnerList
	if _, raw := with(t, e, blind, "GET", "/api/v0/runners", ""); json.Unmarshal([]byte(raw), &list) != nil || len(list.Runners) < len(want) {
		t.Fatal(raw)
	}
	for _, m := range list.Runners {
		if m.KeyID != "" {
			t.Errorf("%s names its key %s", m.ID, m.KeyID)
		}
	}
	data, _ := json.Marshal(recorded(t, e, event.RunnerEnrolled)[0])
	k, err := e.q.KeyByHash(HashOf(blind))
	if err != nil {
		t.Fatal(err)
	}
	c := readerOf(t, e, *k.Policy)
	var ev event.Event
	if out, ok := e.api.eventsFor(c, "streamEvents").serves(data); !ok || json.Unmarshal(out, &ev) != nil || ev.KeyID != "" || ev.Runner == "" {
		t.Errorf("the event, to one that may not read the key: %v %s", ok, out)
	}
}

// execDB runs q on the database at path, as an earlier release left it.
func execDB(t *testing.T, path, q string) {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(q); err != nil {
		t.Fatal(err)
	}
}
