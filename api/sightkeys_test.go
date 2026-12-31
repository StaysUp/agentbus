package api

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/staysup/agentbus/credentials"
	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/policy"
	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/run"
)

// Keys follow the rule of sight as agents and sessions do.

// keysListed are the ids of the keys bearer lists.
func keysListed(t *testing.T, e *env, bearer string) map[string]bool {
	t.Helper()
	l, _ := listKeysAs(t, e, bearer)
	out := map[string]bool{}
	for _, k := range l.Keys {
		out[k.ID] = true
	}
	return out
}

// Who sees which key: in the list, by its id on every route that takes one, and in the
// stream. One that is not seen is answered, to the letter, as one that never was.
func TestAKeySeesItselfAndTheKeysBelowIt(t *testing.T) {
	t.Parallel()
	x := newMakerEnv(t)
	alice, bob := x.alice.key, x.bob.key
	ci := keyWith(t, x.env, alice.Key, "ci", "")
	deep := keyWith(t, x.env, ci.Key, "deep", "")
	agentKey := func(turn string) string { return turnJob(t, x.env, turn).Spec.AgentKey }
	keys := map[string]string{"root": x.keyID(t), "alice": alice.ID, "bob": bob.ID, "ci": ci.ID, "deep": deep.ID, "easel's": x.easels.key.ID,
		"rook": agentKey(x.rook.Turn), "painter": agentKey(x.painter.Turn), "easel": agentKey(x.easel.Turn), "sketch": agentKey(x.sketch.Turn), "mason": agentKey(x.mason.Turn), "trowel": agentKey(x.trowel.Turn)}
	tellDue(t, x.env)
	const none = "key_0000000000000000"
	for _, a := range []struct{ who, bearer, sees, session string }{
		{"the root", token, "root alice bob ci deep easel's rook painter easel sketch mason trowel", x.root.session},
		{"alice", alice.Key, "alice ci deep easel's painter easel sketch", x.alice.session},
		{"bob", bob.Key, "bob mason trowel", x.bob.session},
		{"alice's ci", ci.Key, "ci deep", ""},
		{"alice's Painter", "tok_" + x.painter.Turn, "painter easel ci", x.painter.Session},
		{"alice's Easel", "tok_" + x.easel.Turn, "easel easel's sketch painter ci", x.easel.Session},
		{"bob's Mason", "tok_" + x.mason.Turn, "mason trowel", x.mason.Session},
		{"the root's Rook", "tok_" + x.rook.Turn, "rook alice bob", x.rook.Session},
	} {
		listed, stream := keysListed(t, x.env, a.bearer), ""
		if a.session != "" {
			end := "x.end.k" + queue.NewID("")
			if _, _, err := x.store.Append(event.Event{ID: end, Kind: event.Kind(end), Session: a.session, Time: x.at}); err != nil {
				t.Fatal(err)
			}
			stream = streamUntil(t, x.env, a.bearer, end)
		}
		for name, id := range keys {
			sees := slices.Contains(strings.Fields(a.sees), name)
			if listed[id] != sees {
				t.Errorf("%s lists %s: %v", a.who, name, listed[id])
			}
			// The root's own is made before there is a record here.
			if made := strings.Contains(stream, `"id":"evt_kc_`+id+`"`); a.session != "" && made != sees && name != "root" {
				t.Errorf("%s's stream tells of the making of %s: %v", a.who, name, made)
			}
			if code, raw := with(t, x.env, a.bearer, "GET", "/api/v0/keys/"+id, ""); sees && (code != http.StatusOK || !strings.Contains(raw, `"id":"`+id+`"`)) {
				t.Errorf("%s reads %s: %d %s", a.who, name, code, raw)
			}
			if sees {
				continue
			}
			for _, rt := range routes {
				if rt.res != policy.KeyType || !strings.Contains(rt.path, "{id}") {
					continue
				}
				for _, body := range []string{"", `{"version":1,"policy":{}}`} {
					code, raw := with(t, x.env, a.bearer, rt.method, pathOf(rt, id), body)
					noCode, noRaw := with(t, x.env, a.bearer, rt.method, pathOf(rt, none), body)
					if code != http.StatusNotFound || code != noCode || raw != noRaw {
						t.Errorf("%s: %s %s of %s: %d %s, of none: %d %s", a.who, rt.method, rt.path, name, code, raw, noCode, noRaw)
					}
				}
			}
		}
	}
	// Its own row holds the ids of the keys above it, and nothing more of them.
	var me KeyView
	if _, raw := with(t, x.env, deep.Key, "GET", "/api/v0/keys/me", ""); json.Unmarshal([]byte(raw), &me) != nil || !slices.Equal(me.Inherits, []string{ci.ID, alice.ID, keys["root"]}) || strings.Contains(raw, "quokka") || strings.Contains(raw, `"alice"`) {
		t.Errorf("its own row: %s", raw)
	}
	// One that has ended is still its maker's to look into, and nobody else's.
	if code, raw := with(t, x.env, alice.Key, "DELETE", "/api/v0/keys/"+ci.ID, ""); code != http.StatusNoContent {
		t.Fatalf("revoke: %d %s", code, raw)
	}
	for bearer, want := range map[string]int{alice.Key: http.StatusOK, bob.Key: http.StatusNotFound} {
		if code, raw := with(t, x.env, bearer, "GET", "/api/v0/keys/"+ci.ID+"/made", ""); code != want {
			t.Errorf("what an ended key made: %d %s, want %d", code, raw, want)
		}
	}
}

// A line with an on, on the key that made it, shares a key, for the action it names.
func TestAKeyIsSharedByALine(t *testing.T) {
	t.Parallel()
	x := newSightEnv(t)
	a, b := x.alice.key, x.bob.key
	below := keyWith(t, x.env, a.Key, "below", "")
	// Bob's key has a line of its own. Carol's has none, as a new key does.
	carol := keyWith(t, x.env, token, "carol", "")
	for _, c := range []struct {
		name string
		rule policy.Rule
		sees bool
	}{
		{"getKey, by its name", policy.Rule{Action: "getKey", On: "Key::alice"}, true},
		{"getKey, by its id", policy.Rule{Action: "getKey", On: "Key::" + a.ID}, true},
		{"its level", policy.Rule{Action: "permissions", On: "Key::alice"}, true},
		{"read, which is no level of a key's read", policy.Rule{Action: "read", On: "Key::alice"}, false},
		{"another key", policy.Rule{Action: "getKey", On: "Key::nobody"}, false},
		{"no on", policy.Rule{Action: "getKey"}, false},
	} {
		x.lines(t, x.keyID(t), allowing(c.rule))
		if got := keysListed(t, x.env, b.Key); got[a.ID] != c.sees || got[below.ID] || !got[b.ID] {
			t.Errorf("%s: Bob lists %v", c.name, got)
		}
		if got := keysListed(t, x.env, carol.Key); got[a.ID] != c.sees {
			t.Errorf("%s: Carol lists %v", c.name, got)
		}
		// What is listed opens, by its id.
		for who, bearer := range map[string]string{"Bob": b.Key, "Carol": carol.Key} {
			for _, path := range []string{"", "/made"} {
				if code, raw := with(t, x.env, bearer, "GET", "/api/v0/keys/"+a.ID+path, ""); (code == http.StatusOK) != c.sees {
					t.Errorf("%s: %s: GET /keys/{id}%s: %d %s", c.name, who, path, code, raw)
				}
			}
		}
	}
	// Shared to be read, it is not Bob's to change or to end.
	x.lines(t, x.keyID(t), allowing(policy.Rule{Action: "permissions", On: "Key::alice"}))
	for _, c := range []struct{ method, path, body string }{{"PATCH", "", `{"version":1,"policy":{}}`}, {"DELETE", "", ""}, {"POST", "/secret", ""}, {"GET", "/signins", ""}} {
		if code, raw := with(t, x.env, b.Key, c.method, "/api/v0/keys/"+a.ID+c.path, c.body); code != http.StatusForbidden {
			t.Errorf("Bob: %s %s: %d %s", c.method, c.path, code, raw)
		}
	}
}

// What a key above does reaches the keys below it without its name and its lines: a turn it
// sends into their session, a secret it sets, its sign-ins, a refusal by its line, a cost.
func TestNothingTellsOfTheKeyAbove(t *testing.T) {
	t.Parallel()
	x := newSightEnv(t)
	team := keyWith(t, x.env, token, "zebra team", `"policy":{"forbid":[{"action":"createKey","on":"Key::giraffe-**"}]}`)
	ann := keyWith(t, x.env, team.Key, "ann", "")
	x.agentBy(t, ann.Key, "Ann s")
	s := x.turnBy(t, ann.Key, `{"agent":"Ann s","prompt":"hi"}`).Session
	above := x.turnBy(t, team.Key, `{"session":"`+s+`","prompt":"from above"}`)
	signInWith(t, x.env, team.Key)
	// Refused by the team's line: the answer names the key, by its id, and not the line.
	code, raw := with(t, x.env, ann.Key, "POST", "/api/v0/keys", `{"name":"giraffe-1"}`)
	var no Error
	if code != http.StatusForbidden || json.Unmarshal([]byte(raw), &no) != nil || no.Rule != team.ID+" forbids it" || !slices.Equal(no.Chain, []string{ann.ID, team.ID, x.keyID(t)}) {
		t.Errorf("refused by a line above: %d %s", code, raw)
	}
	if _, raw := with(t, x.env, team.Key, "POST", "/api/v0/keys", `{"name":"giraffe-1"}`); !strings.Contains(raw, "Key::giraffe-**") {
		t.Errorf("its own line is not quoted: %s", raw)
	}
	// The record keeps the line, for who may read the key it is of.
	if refusals := recorded(t, x.env, event.ActionRefused); len(refusals) != 2 || !strings.Contains(refusals[0].Rule, "Key::giraffe-**") || refusals[0].PolicyChain[0] != ann.ID {
		t.Errorf("the record of the refusals: %+v", refusals)
	}
	tellDue(t, x.env)
	// The turn's own events, as jobs write them, and a message it was given.
	by := &event.By{Kind: event.ByPerson, KeyID: team.ID, KeyName: team.Name, SignIn: "si_0123456789abcdef"}
	for _, e := range []event.Event{
		{ID: "k1", Kind: event.TurnStarted, Session: s, Turn: above.Turn, KeyID: team.ID, KeyName: team.Name, SignIn: &event.SignInRef{ID: by.SignIn}, From: &event.Caller{Kind: event.CallerPerson, KeyID: team.ID, KeyName: team.Name}},
		{ID: "k2", Kind: event.ContextAdded, Session: s, Turn: above.Turn, Added: []event.Added{{Kind: event.AddedNote, Text: "look here", From: by}}},
		{ID: "k3", Kind: event.Kind("x.end.zoo"), Session: s},
	} {
		e.Time = x.at
		if _, _, err := x.store.Append(e); err != nil {
			t.Fatal(err)
		}
	}
	const words = "zebra giraffe-** si_0123456789abcdef"
	mine, theirs := streamUntil(t, x.env, ann.Key, "x.end.zoo"), streamUntil(t, x.env, team.Key, "x.end.zoo")
	_, page := with(t, x.env, ann.Key, "GET", "/api/v0/sessions/"+s+"/events", "")
	for _, w := range strings.Fields(words) {
		if strings.Contains(mine, w) || strings.Contains(page, w) {
			t.Errorf("Ann's stream or her session's page holds %q", w)
		}
		if !strings.Contains(theirs, w) {
			t.Errorf("the team's own stream lacks %q", w)
		}
	}
	for _, w := range []string{above.Turn, "look here", `"kind":"person"`, team.ID + " forbids it", "giraffe-1"} {
		if !strings.Contains(mine, w) {
			t.Errorf("Ann's stream lacks %q", w)
		}
	}
	for _, k := range []event.Kind{event.SignInCreated, event.SignInCodeMade} {
		if strings.Contains(mine, "event: "+string(k)) || !strings.Contains(theirs, "event: "+string(k)) {
			t.Errorf("%s of the team's: Ann's stream has it, or the team's lacks it", k)
		}
	}
	// No list holds a word of it either.
	for _, rt := range routes {
		if rt.method == http.MethodGet && !rt.public && !rt.self && !strings.Contains(rt.path, "{") && rt.op != "streamEvents" {
			for _, q := range []string{"", "?by=starting_key", "?by=acting_key", "?q=zebra"} {
				if _, raw := with(t, x.env, ann.Key, "GET", rt.path+q, ""); strings.Contains(raw, "zebra") || strings.Contains(raw, "giraffe-**") {
					t.Errorf("GET %s%s: %.300s", rt.path, q, raw)
				}
			}
		}
	}
}

// A cost by key names the keys the caller sees. What another's cost is in no row.
func TestCostsNameTheKeysTheCallerSees(t *testing.T) {
	t.Parallel()
	x := newSightEnv(t)
	team := keyWith(t, x.env, token, "zebra team", "")
	ann := keyWith(t, x.env, team.Key, "ann", "")
	x.agentBy(t, ann.Key, "Ann s")
	hers := x.turnBy(t, ann.Key, `{"agent":"Ann s","prompt":"hi"}`)
	above := x.turnBy(t, team.Key, `{"session":"`+hers.Session+`","prompt":"from above"}`)
	for turn, starting := range map[string]string{hers.Turn: ann.ID, above.Turn: team.ID} {
		costTurn{id: turn, session: hers.Session, starting: starting, acting: starting}.start(t, x.env).reply(t, x.env, 0, "m", 1)
	}
	for _, by := range []string{"starting_key", "acting_key"} {
		if got := costLine(costsAs(t, x.env, ann.Key, "by="+by)); !strings.HasPrefix(got, ann.ID+"=1/1 ") || strings.Contains(got, team.ID) {
			t.Errorf("Ann, by %s: %s", by, got)
		}
		if got := costLine(costsAs(t, x.env, team.Key, "by="+by)); !strings.Contains(got, ann.ID+"=1/1") || !strings.Contains(got, team.ID+"=1/1") {
			t.Errorf("the team, by %s: %s", by, got)
		}
	}
}

// Who set a secret is told to who reads them.
func TestWhoSetASecretIsToldAsTheyAreRead(t *testing.T) {
	t.Parallel()
	x := newSightEnv(t)
	by, _ := json.Marshal(event.By{Kind: event.ByPerson, KeyID: x.alice.key.ID, KeyName: "alice"})
	for who, c := range map[string]struct {
		bearer string
		told   bool
	}{"the root": {token, true}, "alice": {x.alice.key.Key, true}, "bob": {x.bob.key.Key, false}, "her agent": {"tok_" + x.alice.turn, false}} {
		if got := secretStatus(x.api.seenBy(x.callerWith(t, c.bearer)), credentials.Status{Name: mustSecretName(t, "secrets/deploy_token"), Set: true, SetBy: by}); (got.SetBy != nil) != c.told {
			t.Errorf("%s: %+v", who, got.SetBy)
		}
	}
}

// Two keys may have one name, and making the second says nothing of the first.
func TestTwoKeysOfOneName(t *testing.T) {
	t.Parallel()
	x := newSightEnv(t)
	hers := keyWith(t, x.env, x.alice.key.Key, "phone", "")
	his := keyWith(t, x.env, x.bob.key.Key, "phone", "")
	free := keyWith(t, x.env, x.bob.key.Key, "tablet", "")
	x.agentBy(t, his.Key, "Phone s")
	if len(his.Warnings) != len(free.Warnings) || his.Name != "phone" || his.ID == hers.ID {
		t.Errorf("a name another key has: %+v, a free one: %+v", his.KeyView, free.KeyView)
	}
	on := x.made(t, x.bob.key.Key, `{"every":"1h","key":"phone","turn":{"agent":"Phone s","prompt":"hi"}}`)
	if on.Key != his.ID {
		t.Errorf("a timer of the name is of %s, want his own, %s", on.Key, his.ID)
	}
	// A line on it warns of hers as of no key.
	warn := func(name string) string {
		k := keyWith(t, x.env, x.bob.key.Key, "w", `"policy":{"forbid":[{"action":"getKey","on":"Key::`+name+`"}]}`)
		return strings.ReplaceAll(strings.Join(k.Warnings, "\n"), name, "IT")
	}
	keyWith(t, x.env, x.alice.key.Key, "watch", "")
	if hers, none := warn("watch"), warn("nobodys"); hers != none || hers == "" {
		t.Errorf("a line on hers warns %q, on none %q", hers, none)
	}
}

// A key made while a stream is open is told to who sees it.
func TestAStreamLearnsOfANewKey(t *testing.T) {
	t.Parallel()
	x := newSightEnv(t)
	chain, err := x.q.Chain(queue.DefaultTeam, x.alice.key.ID)
	if err != nil {
		t.Fatal(err)
	}
	r := x.api.eventsFor(x.api.callerFor(run.KeyGrant(x.api.grantOwner(), x.alice.key.ID, "alice", chain)), "streamEvents")
	tells := func(k MadeKey) bool {
		data, _ := json.Marshal(event.Event{Kind: event.KeyCreated, KeyID: k.ID, KeyName: k.Name})
		_, ok := r.serves(data)
		return ok
	}
	if !tells(x.alice.key) || tells(x.bob.key) {
		t.Fatal("of the keys that were there")
	}
	if !tells(keyWith(t, x.env, x.alice.key.Key, "new", "")) || tells(keyWith(t, x.env, x.bob.key.Key, "his new", "")) {
		t.Error("of the new ones")
	}
}
