package policy

import (
	"slices"
	"strings"
	"testing"
)

// org is a tree of keys as the queue reads one: root > team a > alice > her agent, team a >
// bob, team a > its agent, root > team b > carol, root > scout, an agent of the whole.
type org struct {
	by    map[string]string
	ended map[string]bool
	names map[string][]string
	lines map[string]*Spec
}

func newOrg() *org {
	root := Root()
	return &org{
		by:    map[string]string{"root": "", "a": "root", "alice": "a", "painter": "alice", "bob": "a", "tina": "a", "b": "root", "carol": "b", "scout": "root", "low": "scout"},
		names: map[string][]string{"The root": {"root"}, "Team A": {"a"}, "Alice": {"alice"}, "Team B": {"b"}},
		ended: map[string]bool{}, lines: map[string]*Spec{"root": &root},
	}
}

func (o *org) Up(id string) (up []string) {
	for by, ok := o.by[id]; ok; by, ok = o.by[id] {
		up, id = append(up, id), by
	}
	return up
}

func (o *org) Live(id string) bool {
	up := o.Up(id)
	return len(up) > 0 && !slices.ContainsFunc(up, func(k string) bool { return o.ended[k] })
}

func (o *org) Called(word string) []string {
	if _, ok := o.by[word]; ok {
		return []string{word}
	}
	return o.names[word]
}

func (o *org) chain(id string) (chain []Link) {
	for _, k := range o.Up(id) {
		s := o.lines[k]
		if s == nil {
			s = &Spec{}
		}
		chain = append(chain, Link{k, s})
	}
	slices.Reverse(chain)
	return chain
}

// may is what key is answered of a session that maker opened: yes, no or, for one it does not
// see, hidden.
func (o *org) may(key, action, maker string) string {
	return o.asks(key, Ask{Action: action, On: "Session::of " + maker, Made: &Made{By: maker, Of: o.Up(maker)}})
}

func (o *org) asks(key string, ask Ask) string {
	ask.Keys = o
	switch d := Decide(o.chain(key), ask); {
	case d.Allow:
		return "yes"
	case d.Hidden:
		return "hidden"
	}
	return "no"
}

func on(action, object string, except ...string) Rule {
	return Rule{Action: action, On: object, Except: except}
}

// The five acts of the table, one for each level.
var acts = []string{"getTurn", "stopTurn", "withdrawMessage", "send", "permissions"}

// What a line on a tree lets its key do with the things of each key, for a read, a stop, a
// delete, a send and a right: with it and without it.
func TestATreeLine(t *testing.T) {
	t.Parallel()
	all := []string{"root", "a", "alice", "painter", "bob", "b", "carol"}
	for _, c := range []struct {
		name, key string
		lines     []Rule
		sees      string // the makers whose things it reads
		may       string // the other acts it has there
	}{
		{"scout, without", "scout", nil, "", ""},
		{"scout reads the root's", "scout", []Rule{on("read", "Tree::root")}, "root a alice painter bob b carol", ""},
		{"by name", "scout", []Rule{on("read", "Tree::The root")}, "root a alice painter bob b carol", ""},
		{"by name in quotes", "scout", []Rule{on("read", `Tree::"Team A"`)}, "a alice painter bob", ""},
		{"and stops", "scout", []Rule{on("read", "Tree::root"), on("stopTurn", "Tree::root")}, "root a alice painter bob b carol", "stopTurn"},
		{"on team a alone", "scout", []Rule{on("read", "Tree::a")}, "a alice painter bob", ""},
		{"every level", "scout", []Rule{on("read", "Tree::a"), on("write", "Tree::a"), on("delete", "Tree::a"), on("send", "Tree::a"), on("permissions", "Tree::a")}, "a alice painter bob", "stopTurn withdrawMessage send permissions"},
		{"one action", "scout", []Rule{on("getTurn", "Tree::a")}, "a alice painter bob", ""},
		{"but alice", "scout", []Rule{on("read", "Tree::root", "Tree::alice")}, "root a bob b carol", ""},
		{"but one session", "scout", []Rule{on("read", "Tree::a", "Session::of bob")}, "a alice painter", ""},
		{"but that action", "scout", []Rule{on("read", "Tree::a", "getTurn")}, "", ""},
		{"team a's agent, without", "tina", nil, "", ""},
		{"team a's agent, its team", "tina", []Rule{on("read", "Tree::a")}, "a alice painter bob", ""},
		{"bob, without", "bob", nil, "", ""},
		{"bob, his team's", "bob", []Rule{on("read", "Tree::a")}, "a alice painter bob", ""},
		{"bob, more than his team sees", "bob", []Rule{on("read", "Tree::root"), on("read", "Tree::b")}, "", ""},
		{"a key that is not there", "scout", []Rule{on("read", "Tree::nobody")}, "", ""},
		{"the key alone is no tree", "scout", []Rule{on("read", "Key::a")}, "", ""},
	} {
		o := newOrg()
		if c.lines != nil {
			o.lines[c.key] = &Spec{Allow: c.lines}
		}
		for _, maker := range all {
			if maker == c.key && c.lines == nil {
				continue // its own, as ever
			}
			sees := slices.Contains(strings.Fields(c.sees), maker)
			if got := o.may(c.key, "getTurn", maker) == "yes"; got != sees {
				t.Errorf("%s: reads %s's: %v", c.name, maker, got)
			}
			for _, act := range acts[1:] {
				want := sees && slices.Contains(strings.Fields(c.may), act)
				if got := o.may(c.key, act, maker); (got == "yes") != want || sees && got == "hidden" {
					t.Errorf("%s: %s on %s's: %s, want %v", c.name, act, maker, got, want)
				}
			}
		}
	}
}

// What a key does not see stays hidden, and its own list stays all it may do.
func TestATreeLineHidesAndNarrows(t *testing.T) {
	t.Parallel()
	o := newOrg()
	o.lines["scout"] = &Spec{Allow: []Rule{on("read", "Tree::a")}}
	if got := o.may("scout", "getTurn", "carol"); got != "hidden" {
		t.Errorf("another team's: %s", got)
	}
	for _, c := range []struct {
		name string
		ask  Ask
		want string
	}{
		{"a setting", Ask{Action: "getSettings"}, "no"},
		{"an integration", Ask{Action: "getIntegration", On: "Integration::x"}, "no"},
		{"a list", Ask{Action: "listTurns", On: Every(Session)}, "yes"},
		{"the machines", Ask{Action: "listRunners", On: Every(Machine)}, "yes"},
		{"a list of what no key made", Ask{Action: "listIntegrations", On: Every(Integration)}, "no"},
		{"a command, no key's", Ask{Action: "getAgent", On: "Agent::shell", Made: own}, "no"},
		{"what it makes, outside the tree", Ask{Action: "getSession", On: New(Session)}, "no"},
	} {
		if got := o.asks("scout", c.ask); got != c.want {
			t.Errorf("%s: %s, want %s", c.name, got, c.want)
		}
	}
	// In its own tree what it makes is in the tree too.
	o.lines["bob"] = &Spec{Allow: []Rule{on("write", "Tree::a")}}
	if got := o.asks("bob", Ask{Action: "createSession", On: New(Session)}); got != "yes" {
		t.Errorf("a session made in the tree: %s", got)
	}
	if Losing(Spec{}, Spec{Allow: []Rule{on("read", "Tree::a")}}) == "" {
		t.Error("a first line on a tree takes the rest away, and nothing says so")
	}
}

// A forbid on a tree takes away, of a key's own sight too, and in doubt more.
func TestAForbidOnATree(t *testing.T) {
	t.Parallel()
	o := newOrg()
	o.names["Alice"] = []string{"alice", "carol"}
	for name, c := range map[string]struct {
		forbid      Rule
		alice, bobs string
	}{
		"by id":                   {on("read", "Tree::alice"), "no", "yes"},
		"a name two keys have":    {on("read", "Tree::Alice"), "no", "yes"},
		"all but her":             {on("read", "Tree::a", "Tree::alice"), "yes", "no"},
		"all but a name of two":   {on("read", "Tree::a", "Tree::Alice"), "no", "no"},
		"everything but her tree": {on("read", "", "Tree::alice"), "yes", "no"},
	} {
		o.lines["a"] = &Spec{Forbid: []Rule{c.forbid}}
		if got := o.may("a", "getTurn", "alice"); got != c.alice {
			t.Errorf("%s: alice's is %s", name, got)
		}
		if got := o.may("a", "getTurn", "bob"); got != c.bobs {
			t.Errorf("%s: bob's is %s", name, got)
		}
		if got := o.asks("a", Ask{Action: "listTurns", On: Every(Session)}); got != "yes" {
			t.Errorf("%s: the list is %s", name, got)
		}
	}
	// It holds after its key has ended, and for the root.
	o.lines["a"] = &Spec{Forbid: []Rule{on("read", "Tree::alice")}}
	o.lines["root"].Forbid = []Rule{on("read", "Tree::Team B")}
	o.ended["alice"] = true
	if got := o.may("a", "getTurn", "alice") + o.may("root", "getTurn", "carol"); got != "nono" {
		t.Errorf("after her key ended, and the root: %s", got)
	}
}

// A name that two live keys have gives nothing where the key above sees both.
func TestATreeOfTwoKeys(t *testing.T) {
	t.Parallel()
	o := newOrg()
	o.names["Alice"] = []string{"alice", "carol"}
	o.lines["scout"], o.lines["bob"] = &Spec{Allow: []Rule{on("read", "Tree::Alice")}}, &Spec{Allow: []Rule{on("read", "Tree::Alice")}}
	if got := o.may("scout", "getTurn", "alice") + " " + o.may("scout", "getTurn", "carol"); got != "hidden hidden" {
		t.Errorf("two of a name: %s", got)
	}
	if got := o.may("bob", "getTurn", "alice") + " " + o.may("bob", "getTurn", "carol"); got != "yes hidden" {
		t.Errorf("one of them his team sees: %s", got)
	}
	o.ended["carol"] = true
	if got := o.may("scout", "getTurn", "alice") + " " + o.may("scout", "getTurn", "carol"); got != "yes hidden" {
		t.Errorf("one of them ended: %s", got)
	}
}

// An except of the key above never makes one key of two: the line gives nothing of either,
// it is said to give nothing, and no row lists its key.
func TestAnExceptPicksNoneOfTwoKeys(t *testing.T) {
	t.Parallel()
	o := newOrg()
	o.names["Twin"] = []string{"alice", "carol"}
	o.lines["scout"] = &Spec{Allow: []Rule{on("read", "Tree::a"), on("read", "Tree::carol", "Session::**")}}
	o.lines["low"] = &Spec{Allow: []Rule{on("read", "Tree::Twin")}}
	for _, of := range []string{"alice", "carol"} {
		for _, typ := range []string{"Session", "Agent"} {
			ask := Ask{Action: "getSession", On: typ + "::x", Made: &Made{By: of, Of: o.Up(of)}}
			if got := o.asks("low", ask); got != "hidden" {
				t.Errorf("a %s of %s: %s", typ, of, got)
			}
		}
		if Given(o.chain("low"), of, o) {
			t.Errorf("the row of %s lists it", of)
		}
	}
	if got := GivesNothing(o.chain("low"), o); len(got) != 1 {
		t.Errorf("gives nothing: %v", got)
	}
	o.ended["carol"] = true
	if got := o.may("low", "getTurn", "alice"); got != "yes" || !Given(o.chain("low"), "alice", o) {
		t.Errorf("one of them ended: %s", got)
	}
}

// Nobody gives more than they see: a line counts while the key above sees that tree, by its
// place or by a line of its own, asked at each decision. No key below is given it.
func TestATreeIsGivenByWhoSeesIt(t *testing.T) {
	t.Parallel()
	read := func(tree string, except ...string) *Spec { return &Spec{Allow: []Rule{on("read", tree, except...)}} }
	plain := &Spec{Allow: []Rule{{Action: "read"}}}
	both := &Spec{Allow: []Rule{{Action: "read"}, on("read", "Tree::root", "Tree::alice")}}
	for name, c := range map[string]struct {
		scout, low *Spec
		want       string
	}{
		"not inherited":                      {read("Tree::root"), nil, "hidden"},
		"passed on":                          {read("Tree::root"), read("Tree::root"), "yes"},
		"a smaller one passed on":            {read("Tree::root"), read("Tree::a"), "yes"},
		"a wider one than it was given":      {read("Tree::a"), read("Tree::root"), "hidden"},
		"another than it was given":          {read("Tree::b"), read("Tree::a"), "hidden"},
		"given none":                         {nil, read("Tree::root"), "hidden"},
		"its right alone is no sight":        {plain, read("Tree::root"), "hidden"},
		"given for another act":              {&Spec{Allow: []Rule{{Action: "read"}, on("stopTurn", "Tree::root")}}, read("Tree::root"), "hidden"},
		"given all but that, and every read": {both, read("Tree::root"), "hidden"},
	} {
		o := newOrg()
		o.lines["scout"], o.lines["low"] = c.scout, c.low
		if got := o.may("low", "getTurn", "alice"); got != c.want {
			t.Errorf("%s: %s, want %s", name, got, c.want)
		}
	}
	for name, end := range map[string]struct {
		do   func(o *org)
		want string
	}{
		"nothing ends":              {func(*org) {}, "yes"},
		"the line goes":             {func(o *org) { o.lines["low"] = nil }, "hidden"},
		"the giver's line goes":     {func(o *org) { o.lines["scout"] = nil }, "hidden"},
		"the giver ends":            {func(o *org) { o.ended["scout"] = true }, "hidden"},
		"the named key ends":        {func(o *org) { o.ended["a"] = true }, "hidden"},
		"a key in it ends":          {func(o *org) { o.ended["alice"] = true }, "yes"},
		"the named key's name goes": {func(o *org) { delete(o.names, "Team A") }, "hidden"},
	} {
		o := newOrg()
		o.lines["scout"], o.lines["low"] = read("Tree::root"), read("Tree::Team A")
		end.do(o)
		if got := o.may("low", "getTurn", "alice"); got != end.want {
			t.Errorf("%s: %s, want %s", name, got, end.want)
		}
	}
}

// A line on a tree, on the key that made a thing, shares it with no key below.
func TestATreeLineSharesNothing(t *testing.T) {
	t.Parallel()
	o := newOrg()
	o.lines["a"] = &Spec{Allow: []Rule{{Action: "read"}, on("read", "Tree::a")}}
	if got := o.may("bob", "getTurn", "a"); got != "hidden" {
		t.Errorf("the team's own session, to bob: %s", got)
	}
}

// A key gives itself no tree: to its own text such a line is narrower than a plain one.
func TestAKeyGivesItselfNoTree(t *testing.T) {
	t.Parallel()
	o := newOrg()
	tree := func(on ...Rule) Spec { return Spec{Allow: on} }
	for name, c := range map[string]struct {
		cur, next Spec
		ok        bool
	}{
		"it had no list":         {Spec{}, tree(on("read", "Tree::root")), false},
		"it may read":            {tree(Rule{Action: "read"}), tree(on("read", "Tree::root")), false},
		"another tree":           {tree(on("read", "Tree::root")), tree(on("read", "Tree::a")), false},
		"another level":          {tree(Rule{Action: "write"}, on("read", "Tree::a")), tree(on("write", "Tree::a")), false},
		"the hole closed":        {tree(Rule{Action: "read"}, on("read", "Tree::a", "Tree::alice")), tree(on("read", "Tree::a")), false},
		"the same":               {tree(on("read", "Tree::a")), tree(on("read", "Tree::a")), true},
		"one act of it":          {tree(on("read", "Tree::a")), tree(on("getTurn", "Tree::a")), true},
		"with a hole":            {tree(on("read", "Tree::a")), tree(on("read", "Tree::a", "Tree::alice")), true},
		"a forbid on a tree":     {Spec{}, Spec{Forbid: []Rule{on("read", "Tree::a")}}, true},
		"a smaller forbid":       {Spec{Forbid: []Rule{on("read", "Tree::a")}}, Spec{Forbid: []Rule{on("read", "Tree::alice")}}, false},
		"a wider forbid":         {Spec{Forbid: []Rule{on("read", "Tree::alice")}}, Spec{Forbid: []Rule{on("read", "Tree::a")}}, true},
		"a tree for a session's": {Spec{Forbid: []Rule{on("read", "Session::s")}}, Spec{Forbid: []Rule{on("read", "Tree::a")}}, false},
	} {
		if why := Narrows(c.cur, c.next, o); (why == "") != c.ok {
			t.Errorf("%s: %q", name, why)
		}
	}
}

// What a maker's list on trees covers.
func TestCoveredTrees(t *testing.T) {
	t.Parallel()
	o := newOrg()
	o.names["Two"] = []string{"alice", "carol"}
	for _, c := range []struct {
		name   string
		has, n Rule
		ok     bool
	}{
		{"a tree by a wider one", on("read", "Tree::root"), on("read", "Tree::Alice"), true},
		{"a wider by a smaller", on("read", "Tree::alice"), on("read", "Tree::a"), false},
		{"a name of two, one outside", on("read", "Tree::a"), on("read", "Tree::Two"), false},
		{"by a name of two", on("read", "Tree::Two"), on("read", "Tree::painter"), false},
		{"every agent", on("read", "Tree::root"), on("read", "Agent::**"), false},
		{"a tree by every agent", on("read", "Agent::**"), on("read", "Tree::a"), false},
		{"a tree by every read", on("read", ""), on("read", "Tree::a"), true},
		{"a hole of one thing", on("read", "", "Session::s"), on("read", "Tree::a"), false},
		{"a hole of a tree, in one thing", on("read", "", "Tree::alice"), on("read", "Agent::Painter"), false},
		{"the same hole", on("read", "", "Tree::alice"), on("read", "Tree::a", "Tree::alice"), true},
	} {
		if gap := Covered([]Link{{"key_m", &Spec{Allow: []Rule{c.has}}}}, Spec{Allow: []Rule{c.n}}, o); (gap == nil) != c.ok {
			t.Errorf("%s: %v", c.name, gap)
		}
	}
}

// Who was given sight over a key, for its row, and which lines give nothing.
func TestGiven(t *testing.T) {
	t.Parallel()
	o := newOrg()
	o.lines["scout"] = &Spec{Allow: []Rule{on("read", "Tree::root", "Tree::alice"), on("stopTurn", "Tree::nobody"), on("read", "Agent::X")}}
	o.lines["bob"] = &Spec{Allow: []Rule{on("read", "Tree::b"), on("stopTurn", "Tree::a")}}
	for id, want := range map[string]string{"b": "scout", "a": "scout bob", "alice": "scout bob", "painter": "scout bob", "root": "scout"} {
		var got []string
		for _, k := range []string{"scout", "low", "bob", "carol"} {
			if Given(o.chain(k), id, o) {
				got = append(got, k)
			}
		}
		if strings.Join(got, " ") != want {
			t.Errorf("%s is seen by %v, want %s", id, got, want)
		}
	}
	if got := GivesNothing(o.chain("scout"), o); !slices.Equal(got, []string{"allow[1].on"}) {
		t.Errorf("scout's: %v", got)
	}
	if got := GivesNothing(o.chain("bob"), o); !slices.Equal(got, []string{"allow[0].on"}) {
		t.Errorf("bob's: %v", got)
	}
}

// Who is listed: each key whose line gives the tree for an action that the line names, and
// nothing of what other lines leave of it. The promise, asked of Decide for every action and
// every kind of thing: whoever may do an act on a thing by a tree line is listed.
func TestWhoReadsByATreeLineIsListed(t *testing.T) {
	t.Parallel()
	every := Rule{Action: "read"}
	lines := func(allow ...Rule) *Spec { return &Spec{Allow: allow} }
	but := func(s *Spec, forbid ...Rule) *Spec { return &Spec{Allow: s.Allow, Forbid: forbid} }
	wide, low := lines(on("read", "Tree::root")), lines(on("read", "Tree::a"))
	for name, c := range map[string]struct {
		root, scout, low *Spec
		can              bool // low may do some act on some thing of a's
		listed           bool // on a's row
		nothing          bool // low's line gives nothing, and it is told so
	}{
		"all of it":                           {nil, wide, low, true, true, false},
		"but the keys":                        {nil, wide, lines(on("read", "Tree::a", "Key::**")), true, true, false}, // Codex, round two
		"but every kind of thing but one":     {nil, wide, lines(on("read", "Tree::a", "Key::**", "Agent::**", "Session::**")), true, true, false},
		"but the tree itself":                 {nil, wide, lines(on("read", "Tree::a", "Tree::a")), false, true, false},
		"a forbid but for a tree apart":       {nil, wide, but(low, on("read", "", "Tree::b")), false, true, false}, // Codex, round two
		"a forbid but for a tree in it":       {nil, wide, but(low, on("read", "", "Tree::alice")), true, true, false},
		"a forbid but for the sessions":       {nil, wide, but(low, on("read", "", "Session::**")), true, true, false},
		"a forbid of its own, on all of it":   {nil, wide, but(low, every), false, true, false},
		"the giver but for the keys":          {nil, lines(on("read", "Tree::root", "Key::**")), low, true, true, false},
		"the giver but for that tree":         {nil, lines(on("read", "Tree::root", "Tree::a")), low, false, true, false},
		"two givers' lines, each but a kind":  {nil, lines(on("read", "Tree::root", "Key::**"), on("read", "Tree::a", "Session::**")), low, true, true, false},
		"a forbid of the giver's, on it":      {nil, but(wide, on("read", "Tree::a")), low, false, true, false},
		"a forbid of the giver's, one action": {nil, but(wide, on("getTurn", "")), low, true, true, false},
		"a forbid on another tree":            {nil, but(wide, on("read", "Tree::b")), low, true, true, false},
		"a forbid on a type of thing":         {nil, but(wide, on("read", "Agent::**")), low, true, true, false},
		"a root that forbids it":              {but(&Spec{Allow: Root().Allow}, every), wide, low, false, true, false},
		"the giver holds one action of it":    {nil, lines(on("getTurn", "Tree::root")), low, true, true, false},
		"the giver holds all but one":         {nil, lines(on("read", "Tree::root", "getTurn")), low, true, true, false},
		"and that one is all it was given":    {nil, lines(on("read", "Tree::root", "getTurn")), lines(on("getTurn", "Tree::a")), false, false, true},
		"another action than the giver's":     {nil, lines(on("stopTurn", "Tree::root")), low, false, false, true},
		"the giver was given another tree":    {nil, lines(on("read", "Tree::b")), low, false, false, true},
		"no line on a tree":                   {nil, wide, lines(every), false, false, false},
	} {
		o := newOrg()
		if c.root != nil {
			o.lines["root"] = c.root
		}
		o.lines["scout"], o.lines["low"] = c.scout, c.low
		if got := Given(o.chain("low"), "a", o); got != c.listed {
			t.Errorf("%s: listed %v", name, got)
		}
		if got := len(GivesNothing(o.chain("low"), o)) > 0; got != c.nothing {
			t.Errorf("%s: gives nothing %v", name, got)
		}
		can := false
		for of := range o.by {
			if slices.Contains(o.Up(of), "low") || slices.Contains(o.Up("low"), of) {
				continue // its own, or a key above it, whose row lists it in no case
			}
			for typ := range held {
				for action := range Actions() {
					ask := Ask{Action: action, On: typ + "::x", Made: &Made{By: of, Of: o.Up(of)}}
					if typ == KeyType {
						ask.On = Named(KeyType, of)
					}
					if o.asks("low", ask) != "yes" {
						continue
					}
					can = can || slices.Contains(o.Up(of), "a")
					if !Given(o.chain("low"), of, o) {
						t.Errorf("%s: it may %s on a %s of %s, whose row does not list it", name, action, typ, of)
					}
				}
			}
		}
		if can != c.can {
			t.Errorf("%s: it can do something with a's: %v", name, can)
		}
	}
	// What is given for one action is there: another act on it is refused, and not as on
	// what is not there.
	o := newOrg()
	o.lines["scout"], o.lines["low"] = lines(on("getTurn", "Tree::root")), low
	if got := o.may("low", "getTurn", "alice") + " " + o.may("low", "getSession", "alice"); got != "yes no" {
		t.Errorf("the one action, another: %s", got)
	}
}

// A machine is of its key's tree, so a line on that lets the act it names, and a line that
// names the machine still does nothing.
func TestAMachineInATree(t *testing.T) {
	t.Parallel()
	o := newOrg()
	ask := func(action string) Ask {
		return Ask{Action: action, On: Named(Machine, "con_1"), Made: &Made{Of: o.Up("alice"), Shown: true}}
	}
	o.lines["scout"] = &Spec{Allow: []Rule{{Action: "read"}, on("setMachineLabel", "Tree::a")}}
	if got := o.asks("scout", ask("setMachineLabel")) + o.asks("scout", ask("removeRunner")); got != "yesno" {
		t.Errorf("a label, a removal: %s", got)
	}
	o.lines["scout"] = &Spec{Allow: []Rule{on("permissions", "Tree::b"), on("permissions", "Machine::con_1")}}
	if got := o.asks("scout", ask("removeRunner")); got != "no" {
		t.Errorf("another team's tree: %s", got)
	}
}

// In a session of a tree an act decided by another object needs the line to name that act.
func TestDecideInATree(t *testing.T) {
	t.Parallel()
	o := newOrg()
	for name, c := range map[string]struct {
		allow, forbid []Rule
		want          bool
	}{
		"to read":             {[]Rule{on("read", "Tree::a")}, nil, false},
		"for turns":           {[]Rule{on("startTurn", "Tree::a")}, nil, true},
		"for turns, not hers": {[]Rule{on("startTurn", "Tree::a")}, []Rule{on("write", "Tree::alice")}, false},
	} {
		o.lines["scout"] = &Spec{Allow: c.allow, Forbid: c.forbid}
		if d := DecideIn(o.chain("scout"), Ask{Action: "startTurn", On: "Session::s", Made: &Made{By: "alice", Of: o.Up("alice")}, Keys: o}); d.Allow != c.want {
			t.Errorf("%s: %+v", name, d)
		}
	}
}

// How a tree is written: one key, with no pattern.
func TestATreesShape(t *testing.T) {
	t.Parallel()
	for _, bad := range []string{"Tree::", "Tree::*", "Tree::Team*", "Tree::**"} {
		if r := (Spec{Allow: []Rule{on("read", bad)}}).Check(); r == nil || r.Field != "allow[0].on" {
			t.Errorf("%s: %v", bad, r)
		}
		if r := (Spec{Allow: []Rule{on("read", "", bad)}}).Check(); r == nil {
			t.Errorf("except %s is taken", bad)
		}
	}
	s := Spec{Allow: []Rule{on("read", "Tree::Team A")}}
	if r := s.Check(); r != nil {
		t.Error(r)
	}
	if w := s.Warnings(func(string, string) (bool, bool) { return false, true }); len(w) != 1 || !strings.Contains(w[0], `no key is named "Team A"`) {
		t.Errorf("warnings %q", w)
	}
}
