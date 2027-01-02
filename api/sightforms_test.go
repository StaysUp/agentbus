package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/policy"
	"github.com/staysup/agentbus/store"
)

// A line names a thing in one form, and a request asks for it in another: an agent by its
// id, a run by its own, a key by either. What a line leaves out stays out of each route of
// the table, each list and the stream, for a line on a tree, for a share, and for a forbid.
func TestWhatALineLeavesOutStaysOutInEveryForm(t *testing.T) {
	t.Parallel()
	x := newMakerEnv(t)
	a := x.alice
	costTurn{id: a.turn + "c", session: a.session, agent: a.agent, acting: a.key.ID}.start(t, x.env).reply(t, x.env, 0, "m", 1)
	left := []string{"Agent::" + a.agentName, "Automation::" + a.autoName, "Key::" + a.key.Name, "Session::" + a.session}
	var own, tree, whole, share, forbid []policy.Rule
	for _, l := range policy.Levels() {
		own = append(own, policy.Rule{Action: l.String()})
		tree = append(tree, policy.Rule{Action: l.String(), On: "Tree::" + a.key.ID, Except: left})
		whole = append(whole, policy.Rule{Action: l.String(), On: "Tree::" + a.key.ID})
		for _, on := range []string{"Agent::**", "Automation::*", "Key::*", "Session::*"} {
			share = append(share, policy.Rule{Action: l.String(), On: on, Except: left})
		}
		for _, on := range left {
			forbid = append(forbid, policy.Rule{Action: l.String(), On: on})
		}
	}
	key := func(name string, spec policy.Spec) string {
		b, _ := json.Marshal(spec)
		return keyWith(t, x.env, token, name, `"policy":`+string(b)).Key
	}
	askers := map[string]string{
		"except on a tree": key("but", policy.Spec{Allow: append(tree, own...)}),
		"forbid on a tree": key("not", policy.Spec{Allow: append(whole, own...), Forbid: forbid}),
		"except on shares": keyWith(t, x.env, a.key.Key, "below", "").Key,
	}
	x.lines(t, a.key.ID, policy.Spec{Allow: append(share, own...)})
	recs, _, err := x.store.Page(0, store.Filter{}, 10000, 1<<30)
	if err != nil {
		t.Fatal(err)
	}
	asked, listed := 0, 0
	for who, bearer := range askers {
		names := []string{a.agentName, a.autoName}
		for _, rt := range routes {
			if rt.public || rt.self || rt.op == "streamEvents" {
				continue
			}
			id, none := thingOf(rt, a)
			body := bodyFor(rt)
			if rt.op == "removeOn" { // it is of the run's session, which no line leaves out
				continue
			}
			if id == "" {
				listed++
				_, raw := with(t, x.env, bearer, rt.method, pathOf(rt, "x"), body)
				if rt.op == "listCosts" {
					_, raw = with(t, x.env, bearer, rt.method, rt.path+"?by=agent", "")
				}
				if rt.op == "listKeys" && tellsAt(raw, "keys.id", a.key.ID) {
					t.Errorf("%s: the key is listed: %.300s", who, raw)
				}
				for _, w := range names {
					if rt.op == "listKeys" || rt.op == "getOwnKey" {
						continue // its own row quotes its own lines, which name them
					}
					// What a forbid takes is there and may not be read (403), so the
					// origin of a session still says which automation opened it (hidesRun).
					if strings.HasPrefix(who, "forbid") && (rt.op == "listTurns" || rt.op == "listSessions") {
						continue
					}
					if strings.Contains(raw, w) {
						t.Errorf("%s: %s %s tells of %q: %.300s", who, rt.method, rt.path, w, raw)
					}
				}
				continue
			}
			asked++
			code, raw := with(t, x.env, bearer, rt.method, pathOf(rt, id), body)
			if strings.HasPrefix(who, "forbid") {
				if code != http.StatusForbidden && code != http.StatusNotFound {
					t.Errorf("%s: %s %s: %d %.200s", who, rt.method, rt.path, code, raw)
				}
				continue
			}
			noCode, noRaw := with(t, x.env, bearer, rt.method, pathOf(rt, none), body)
			if code != http.StatusNotFound || code != noCode || raw != noRaw {
				t.Errorf("%s: %s %s: %d %.200s\nof none: %d %.200s", who, rt.method, rt.path, code, raw, noCode, noRaw)
			}
		}
		r := x.api.eventsFor(x.callerWith(t, bearer), "streamEvents")
		if err := r.know(recs); err != nil {
			t.Fatal(err)
		}
		sent := 0
		for _, rec := range recs {
			out, ok := r.serves(rec.Data)
			if !ok {
				continue
			}
			sent++
			var e event.Event
			if json.Unmarshal(out, &e) != nil {
				t.Fatal(string(out))
			}
			if e.Session == a.session || e.JobSession == a.session || e.Kind == event.KeyCreated && e.KeyID == a.key.ID || e.Automation != nil && e.Automation.Name == a.autoName {
				t.Errorf("%s: the stream sends %.300s", who, out)
			}
		}
		if sent == 0 {
			t.Errorf("%s: the stream sends nothing, so it says nothing", who)
		}
	}
	if asked < 25*len(askers) || listed < 30*len(askers) {
		t.Errorf("%d asked, %d listed: the table changed under this test", asked, listed)
	}
}

// A refusal names a thing of any type a key makes, and is sent to who reads that thing: one
// of a type that says nothing here is sent to nobody it is hidden from.
func TestARefusalOfAnyTypeNamesNoHiddenThing(t *testing.T) {
	t.Parallel()
	x := newSightEnv(t)
	x.joined(t, x.bob.key.Key, box1)
	r := x.api.seenBy(x.callerWith(t, x.keyOf(t, token, "hers", onTree(x.alice.key.ID, "read", "permissions")...).Key))
	of := map[string]string{policy.Agent: string(x.bob.agent), policy.Automation: x.bob.autoName, policy.Session: x.bob.session, policy.KeyType: x.bob.key.ID, policy.Machine: box1}
	for _, typ := range append([]string{policy.Machine, "Thing"}, policy.ResourceTypes...) {
		on := policy.Named(typ, of[typ])
		if !policy.Held(policy.Named(typ, "x")) {
			continue
		}
		if of[typ] == "" {
			t.Errorf("%s is of a type a key makes, and is not in this test", typ)
		} else if r.object(on) {
			t.Errorf("a refusal that names %s is sent", on)
		}
	}
}
