package policy

import (
	"slices"
	"strings"
)

// Sight: a key sees what it and the keys below it made, and nothing else, unless the
// key that made a thing names it in an allow line. An agent's key sees one thing more: what
// the very key that made the agent made itself. So the agents of one key work together, and
// a person's or a team's key sees nothing of the key above it. Decide asks it before any line, of
// the types of thing that are held, so it takes sight away and gives no right that a
// line refuses.
//
// A line tells a share from a right by its on. With one, on the key that made the
// thing, it shows the thing to every key below that key, for the actions it names. On
// any other key it narrows, as every line does. A line with no on, and no list at all,
// share nothing: they say what a key may do with what it sees.
//
// One on a Tree shares nothing either: it gives the key that holds it sight of that tree,
// and no key below it (tree.go).

// Made is who made the thing an Ask is about.
type Made struct {
	// By is the key that made it: its lines alone share it. "" shares it with nobody.
	By string
	// Of are the keys it belongs to, each with every key above it. Each sees it.
	Of []string
	// Agents are the keys of the agents that By made itself. Each sees it, and it is not
	// theirs: every line that names it holds for them.
	Agents []string
	// Shown says the asker may read it, whoever made it: a no is then no secret, and is
	// not Hidden. So is a machine in the list of machines.
	Shown bool
	// Own says no key is asked: the asker's own session or a thing it is making, or a
	// thing that is no key's.
	Own bool
}

// held are the types of object whose maker is asked. A key is one: it belongs to itself and
// to every key above it. So is a machine: to the key it joined with and those above.
var held = map[string]bool{Agent: true, Session: true, Automation: true, KeyType: true, Machine: true}

// Held says on names one thing of a type whose maker Decide asks: not every one of
// the type, nor one with no name yet.
func Held(on string) bool {
	typ, name, _ := strings.Cut(on, "::") // a real name, taken as it is
	return held[typ] && name != "" && name != "*"
}

// Losing is what to tell who gives a key that had no allow list, was, one that shares a
// thing or gives it a tree, now: a list is all the key may do, so the rest goes unless it is written too. ""
// when nothing does.
func Losing(was, now Spec) string {
	shares := func(r Rule) bool {
		return isTree(r.On) || held[typeOf(r.On)] && slices.Contains(ResourceTypes, typeOf(r.On))
	}
	if was.Allow != nil || !slices.ContainsFunc(now.Allow, shares) {
		return ""
	}
	var gone []string
	for _, l := range Levels() {
		if !slices.ContainsFunc(now.Allow, func(r Rule) bool { return r.Action == l.String() && r.On == "" }) {
			gone = append(gone, l.String())
		}
	}
	if len(gone) == 0 {
		return ""
	}
	return "allow: this key had no list, so it could do all that the key above it may. Now it may do only what these lines say, and so may every key below it. " +
		"To lose nothing, also add a line for each level it should keep, with no on. These have none: " + strings.Join(gone, ", ")
}

// SeesAll says the acting key of chain is a root, which sees every thing.
func SeesAll(chain []Link) bool { return len(chain) == 1 }

// DecideIn is Decide of an act in a session whose lines are asked about another object: a
// turn, whose agent they name. So the session is asked for sight, for that act, and an
// allow list that does not name it refuses nothing.
//
// In a session that is the acting key's own, no line on it is asked: a turn there never
// was. In any other, one of an agent's maker too, a forbid that names it holds.
func DecideIn(chain []Link, about Ask) Decision {
	ask := whose(chain, about)
	level, ok := ActionLevel(ask.Action)
	if !ok || len(chain) == 0 {
		return Decide(chain, about)
	}
	if d, ok := unseen(chain, ask, level); !ok {
		return d
	}
	if m := ask.Made; !SeesAll(chain) && Held(ask.On) && !m.own(chain) {
		for _, k := range chain {
			if k.Spec == nil {
				return Decision{Rule: k.Key + " holds no policy that can be read", Key: k.Key}
			}
			for _, r := range k.Spec.Forbid {
				if r.forbids(ask, level) {
					return Decision{Rule: k.Key + " forbid " + r.String(), Key: k.Key}
				}
			}
		}
	}
	return Decision{Allow: true, Rule: "it sees it"}
}

// own says the thing is the acting key's of chain, or no key's.
func (m *Made) own(chain []Link) bool {
	return m.Own || slices.Contains(m.Of, chain[len(chain)-1].Key)
}

// unseen is why chain does not see the thing of ask, as a refusal; ok is true when it
// does. A thing that is there only for other actions is no secret, so its refusal is
// not Hidden. An ask that does not say who made its thing is refused.
func unseen(chain []Link, ask asked, level Level) (d Decision, ok bool) {
	// A thing of no type that says who made it is asked too: a timer of no session.
	if !Held(ask.On) && (ask.On != "" || ask.Made == nil) || SeesAll(chain) {
		return d, true
	}
	d = Decision{Hidden: true, Rule: "another key made it and does not share it, or it is not there"}
	m := ask.Made
	if m == nil {
		return d, false
	}
	if m.own(chain) || slices.Contains(m.Agents, chain[len(chain)-1].Key) {
		return Decision{}, true
	}
	if m.Shown {
		d = Decision{Rule: "it is another key's, and only that key and those above it may"}
	}
	if me := chain[len(chain)-1]; me.Spec != nil {
		for _, r := range me.Spec.Allow {
			switch {
			case !isTree(r.On):
			case r.allows(chain, ask, level):
				return Decision{}, true
			case r.givenTo(chain, ask):
				d = Decision{Rule: me.Key + " sees it for other actions", Key: me.Key}
			}
		}
	}
	for i, k := range chain[:len(chain)-1] {
		if k.Key != m.By || k.Spec == nil {
			continue
		}
		for _, r := range k.Spec.Allow {
			switch {
			case r.On == "" || isTree(r.On):
			case r.allows(chain[:i+1], ask, level):
				return Decision{}, true
			case r.onMatches(ask, true):
				d = Decision{Rule: k.Key + " made it, and shares it for other actions", Key: k.Key}
			}
		}
	}
	return d, false
}
