package api

import (
	"strings"
	"testing"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/policy"
)

// A refusal names the machine it was asked on. Who may not list that machine is not sent the
// refusal, as with any other object it may not read (eventReader.object).
func TestARefusalNamesNoMachineItsReaderMayNotList(t *testing.T) {
	t.Parallel()
	x := newSightEnv(t)
	x.joined(t, x.bob.key.Key, box1)
	// Alice lists it, and it is not hers to change.
	if code, raw := with(t, x.env, x.alice.key.Key, "PUT", "/api/v0/runners/"+box1+"/labels/gpu", ""); code != 403 {
		t.Fatalf("alice labels bob's machine: %d %s", code, raw)
	}
	hers := x.keyOf(t, token, "hers", onTree(x.alice.key.ID, "read", "permissions")...)
	both := x.keyOf(t, token, "both", append(onTree(x.alice.key.ID, "read", "permissions"), onTree(x.bob.key.ID, "read")...)...)
	if _, _, err := x.store.Append(event.Event{ID: "end_told", Kind: "x.end.told", Session: x.alice.session, Time: x.at}); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		who, bearer string
		want        bool
	}{{"a key with alice's tree alone", hers.Key, false}, {"a key with bob's too", both.Key, true}, {"alice", x.alice.key.Key, true}, {"the root", token, true}} {
		stream := streamUntil(t, x.env, c.bearer, "x.end.told")
		if got := streamTells(stream, event.ActionRefused, "policy_resource", policy.Named(policy.Machine, box1)); got != c.want {
			t.Errorf("%s is told of the refusal: %v, want %v", c.who, got, c.want)
		}
		if !c.want && strings.Contains(stream, box1) {
			t.Errorf("%s is told the machine's id", c.who)
		}
	}
}

// The id of a refused delivery is made of the turn, or the run, whose result it was. Every
// reader is told another: one for each, and the same for all and at each read.
func TestARefusedDeliveryHasNoHiddenID(t *testing.T) {
	t.Parallel()
	x := newSightEnv(t)
	hid := event.Origin{Kind: event.OriginResult, Session: x.alice.session, Turn: x.alice.turn}
	byRun := event.Origin{Kind: event.OriginResult, TurnKind: "automation", Automation: x.alice.autoName, Run: x.alice.run}
	own := event.Origin{Kind: event.OriginResult, Session: x.bob.session, Turn: x.bob.turn}
	ids := map[string]*event.Origin{"dr_on_1_" + x.alice.turn: &hid, "dr_on_2_" + x.alice.turn: &hid, "evt_ad_" + x.alice.run: &byRun, "dr_on_1_" + x.bob.turn: &own}
	for id, o := range ids {
		if _, _, err := x.store.Append(event.Event{ID: id, Kind: event.DeliveryRefused, Session: x.bob.session, Time: x.at, Error: "no", Origin: o}); err != nil {
			t.Fatal(err)
		}
	}
	page := func(bearer string) string {
		t.Helper()
		code, raw := with(t, x.env, bearer, "GET", "/api/v0/sessions/"+x.bob.session+"/events?limit=1000", "")
		if code != 200 || strings.Count(raw, `"delivery.refused"`) != len(ids) {
			t.Fatalf("%d %s", code, raw)
		}
		return raw
	}
	bobs, all := page(x.bob.key.Key), page(token)
	for id := range ids {
		for who, raw := range map[string]string{"the root": all, "bob": bobs} {
			if strings.Contains(raw, id) || !strings.Contains(raw, `"id":"`+toldID(id)+`"`) {
				t.Errorf("%s is told %s, or not as %s", who, id, toldID(id))
			}
		}
	}
	for what, w := range map[string]string{"turn": x.alice.turn, "run": x.alice.run} {
		if strings.Contains(bobs, w) {
			t.Errorf("bob is told alice's %s", what)
		}
	}
	if again := page(x.bob.key.Key); again != bobs {
		t.Error("another id at the next read")
	}
	told := map[string]bool{}
	for _, s := range strings.Split(bobs, `"id":"evt_`)[1:] {
		told[s[:16]] = true
	}
	if len(told) < len(ids) {
		t.Errorf("%d ids for %d refusals", len(told), len(ids))
	}
}

// So is the id of what a removed machine still holds: made of the machine, for a session
// that was archived and for an agent that was removed.
func TestWhatAMachineStillHoldsHasNoHiddenID(t *testing.T) {
	t.Parallel()
	x := newSightEnv(t)
	x.joined(t, x.bob.key.Key, box1)
	hers := x.keyOf(t, token, "hers", onTree(x.alice.key.ID, "read")...)
	both := x.keyOf(t, token, "both", append(onTree(x.alice.key.ID, "read"), onTree(x.bob.key.ID, "read")...)...)
	ofSession, ofAgent := "evt_rm_evt_1_"+box1, "evt_rm_evt_2_"+box1+"_"+string(x.alice.agent)
	for _, e := range []event.Event{
		{ID: ofSession, Kind: event.FilesRemoved, Session: x.alice.session, Machine: box1, Removed: &event.Removed{}},
		{ID: ofAgent, Kind: event.FilesRemoved, Machine: box1, Removed: &event.Removed{Agent: x.alice.agent}},
		{ID: "end_held", Kind: "x.end.held", Session: x.alice.session},
	} {
		e.Time = x.at
		if _, _, err := x.store.Append(e); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []struct {
		who, bearer string
		want        bool
	}{{"a key with alice's tree alone", hers.Key, false}, {"a key with bob's too", both.Key, true}, {"alice", x.alice.key.Key, true}, {"the root", token, true}} {
		stream := streamUntil(t, x.env, c.bearer, "x.end.held")
		if n := strings.Count(stream, `"files.removed"`); n != 2 {
			t.Errorf("%s is told of %d removals, want 2", c.who, n)
		}
		for _, id := range []string{ofSession, ofAgent} {
			if strings.Contains(stream, id) || !strings.Contains(stream, `"id":"`+toldID(id)+`"`) {
				t.Errorf("%s is told %s, or not as %s", c.who, id, toldID(id))
			}
		}
		if !c.want && strings.Contains(stream, box1) {
			t.Errorf("%s is told the machine's id", c.who)
		}
	}
}
