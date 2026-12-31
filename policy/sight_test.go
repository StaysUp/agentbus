package policy

import (
	"math/rand"
	"strings"
	"testing"
)

// Sight: what a key sees of a thing another key made, and what it takes to share one.
func TestSight(t *testing.T) {
	t.Parallel()
	root := Root()
	none := spec(nil, nil)
	top := Link{"key_root", &root}
	readable := spec([]Rule{{Action: "read"}, {Action: "write"}, {Action: "read", On: "Agent::*"}, {Action: "startTurn", On: "Agent::*"}}, nil)
	team := []Link{top, {"key_team", readable}}
	below := func(l []Link, id string, s *Spec) []Link { return append(l[:len(l):len(l)], Link{id, s}) }
	alice := []string{"key_alice", "key_team", "key_root"}
	of := func(keys ...string) *Made { return &Made{By: keys[0], Of: keys} }
	get := Ask{Action: "getAgent", On: "Agent::A"}
	with := func(a Ask, m *Made) Ask { a.Made = m; return a }
	for _, c := range []struct {
		name          string
		chain         []Link
		ask           Ask
		allow, hidden bool
	}{
		{"the root sees all", []Link{top}, get, true, false},
		{"a key above the maker sees", team, with(get, of(alice...)), true, false},
		{"the maker sees", below(team, "key_alice", none), with(get, of(alice...)), true, false},
		{"its own needs no key", below(team, "key_bob", none), with(get, own), true, false},
		{"another key does not", below(team, "key_bob", none), with(get, of(alice...)), false, true},
		{"a key below the maker does not", below(below(team, "key_alice", none), "key_agent", none), with(get, of(alice...)), false, true},
		{"an agent of the maker does", below(below(team, "key_alice", none), "key_agent", none), with(get, &Made{By: "key_alice", Of: alice, Agents: []string{"key_other", "key_agent"}}), true, false},
		{"a line of its own that forbids it holds", below(below(team, "key_alice", none), "key_agent", spec(nil, []Rule{{Action: "read", On: "Agent::A"}})), with(get, &Made{By: "key_alice", Of: alice, Agents: []string{"key_agent"}}), false, false},
		{"a key below that agent does not", below(below(below(team, "key_alice", none), "key_agent", none), "key_low", none), with(get, &Made{By: "key_alice", Of: alice, Agents: []string{"key_agent"}}), false, true},
		{"one that says no maker is refused", below(team, "key_bob", none), get, false, true},
		{"one no key made is no key's", below(team, "key_bob", none), with(get, &Made{}), false, true},
		{"a line with an on, on the maker, shares", below(team, "key_bob", none), with(get, of("key_team", "key_root")), true, false},
		{"it shares two below", below(below(team, "key_bob", none), "key_c", none), with(get, of("key_team", "key_root")), true, false},
		{"it shares the action it names", below(team, "key_bob", none), with(Ask{Action: "startTurn", On: "Agent::A"}, of("key_team", "key_root")), true, false},
		{"another action of it is refused, and not hidden", below(team, "key_bob", none), with(Ask{Action: "updateAgent", On: "Agent::A"}, of("key_team", "key_root")), false, false},
		{"a line with no on shares nothing", below(team, "key_bob", none), with(Ask{Action: "getSession", On: "Session::s"}, of("key_team", "key_root")), false, true},
		{"no list shares nothing", below([]Link{top, {"key_team", spec(nil, nil)}}, "key_bob", none), with(get, of("key_team", "key_root")), false, true},
		{"a line on a key that did not make it shares nothing", below(team, "key_bob", none), with(get, of("key_root")), false, true},
		{"the asker's own line shows it nothing", below([]Link{top}, "key_bob", readable), with(get, of(alice...)), false, true},
		{"what it left out is not shared", below([]Link{top, {"key_team", spec([]Rule{{Action: "read", On: "Agent::*", Except: []string{"Agent::A"}}}, nil)}}, "key_bob", none), with(get, of("key_team")), false, true},
		{"sight gives no right a line refuses", below(team, "key_bob", spec(nil, []Rule{{Action: "read"}})), with(get, of("key_team", "key_root")), false, false},
		{"every one of a type is the lines' alone", below(team, "key_bob", none), Ask{Action: "listAgents", On: Every(Agent)}, true, false},
		{"one with no name yet too", below(team, "key_bob", none), Ask{Action: "createSession", On: New(Session)}, true, false},
		{"a type that is not held too", below([]Link{top}, "key_bob", none), Ask{Action: "getIntegration", On: "Integration::x"}, true, false},
		{"a key is held", below([]Link{top}, "key_bob", none), Ask{Action: "getKey", On: "Key::x"}, false, true},
		{"by its name's other spelling", below(team, "key_bob", none), with(Ask{Action: "getAgent", On: `Agent::"A"`}, of(alice...)), false, true},
	} {
		if d := Decide(c.chain, c.ask); d.Allow != c.allow || d.Hidden != c.hidden {
			t.Errorf("%s: allow %v, hidden %v (%s), want %v, %v", c.name, d.Allow, d.Hidden, d.Rule, c.allow, c.hidden)
		}
	}
}

// Sight only takes away: whatever a chain may do on a thing another key made, it may
// do on one of its own.
func TestSightGivesNoRight(t *testing.T) {
	t.Parallel()
	r := rand.New(rand.NewSource(11))
	seen, hidden := 0, 0
	for range 40000 {
		root := Root()
		chain := []Link{{"key_root", &root}, {"key_a", genSpec(r)}, {"key_b", genSpec(r)}, {"key_c", genSpec(r)}}
		ask := genAsk(r)
		ask.Made = &Made{By: chain[r.Intn(3)].Key, Of: []string{"key_other"}}
		d := Decide(chain, ask)
		ask.Made = own
		if d.Allow {
			seen++
			if !Decide(chain, ask).Allow {
				t.Fatalf("%+v is allowed on another key's thing and not on its own", ask)
			}
		} else if d.Hidden {
			hidden++
		}
	}
	if seen < 500 || hidden < 500 {
		t.Fatalf("too few cases met: %d seen, %d hidden", seen, hidden)
	}
}

// The first list of a key takes away all it does not hold: who shares by it is told,
// and who writes the levels too, or shares nothing, is not.
func TestLosing(t *testing.T) {
	t.Parallel()
	share := Rule{Action: "read", On: "Agent::Codex"}
	whole := Root()
	whole.Allow = append(whole.Allow, share)
	for _, c := range []struct {
		name     string
		was, now Spec
		says     string // "" for nothing
	}{
		{"a share alone", Spec{}, Spec{Allow: []Rule{share}}, "read, write, delete, send, permissions"},
		{"with one level", Spec{}, Spec{Allow: []Rule{{Action: "read"}, share}}, ": write, delete, send, permissions"},
		{"with every level", Spec{}, whole, ""},
		{"it had a list", Spec{Allow: []Rule{{Action: "read"}}}, Spec{Allow: []Rule{share}}, ""},
		{"no share", Spec{}, Spec{Allow: []Rule{{Action: "read"}}}, ""},
		{"a forbid alone", Spec{}, Spec{Forbid: []Rule{share}}, ""},
	} {
		if got := Losing(c.was, c.now); (got != "") != (c.says != "") || !strings.HasSuffix(got, c.says) {
			t.Errorf("%s: %q, want it to end in %q", c.name, got, c.says)
		}
	}
}

// An act in a session whose lines are asked about another object, a turn's agent, needs
// the session shared for that act. A forbid that names it holds in one that is shared,
// and in the key's own nothing but sight is asked.
func TestDecideIn(t *testing.T) {
	t.Parallel()
	on := func(action string) Rule { return Rule{Action: action, On: "Session::s"} }
	all := Root()
	shares := func(r ...Rule) Spec { s := Root(); s.Allow = append(s.Allow, r...); return s }
	agents := Spec{Allow: []Rule{{Action: "startTurn", On: "Agent::A"}}}
	theirs, own := &Made{By: "top", Of: []string{"top"}}, &Made{By: "low", Of: []string{"low", "top"}}
	makers := &Made{By: "top", Of: []string{"top"}, Agents: []string{"low"}}
	for name, c := range map[string]struct {
		top, low      Spec
		made          *Made
		allow, hidden bool
	}{
		"not shared":                      {all, Spec{}, theirs, false, true},
		"shared to read":                  {shares(on("read")), Spec{}, theirs, false, false},
		"shared for turns":                {shares(on("startTurn")), agents, theirs, true, false},
		"shared to write":                 {shares(on("write")), agents, theirs, true, false},
		"shared, the key forbids it":      {shares(on("write")), Spec{Forbid: []Rule{on("startTurn")}}, theirs, false, false},
		"its own, lines name only agents": {all, agents, own, true, false},
		"its own, a forbid names it":      {all, Spec{Forbid: []Rule{on("startTurn")}}, own, true, false},
		"its maker's":                     {all, agents, makers, true, false},
		"its maker's, a forbid names it":  {all, Spec{Forbid: []Rule{on("startTurn")}}, makers, false, false},
		"nothing says whose":              {shares(on("write")), Spec{}, nil, false, true},
	} {
		chain := []Link{{Key: "root", Spec: &all}, {Key: "top", Spec: &c.top}, {Key: "low", Spec: &c.low}}
		if d := DecideIn(chain, Ask{Action: "startTurn", On: "Session::s", Made: c.made}); d.Allow != c.allow || d.Hidden != c.hidden {
			t.Errorf("%s: %+v, want allow %v, hidden %v", name, d, c.allow, c.hidden)
		}
	}
	if d := DecideIn([]Link{{Key: "root", Spec: &all}}, Ask{Action: "startTurn", On: "Session::s"}); !d.Allow {
		t.Errorf("a root: %+v", d)
	}
}
