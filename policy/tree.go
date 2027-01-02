package policy

import (
	"regexp"
	"slices"
)

// A key's whole tree: on Tree::<key id> is every thing that key
// and every key below it made, of each type whose maker is asked (held), those made later
// too. Key::<key> is the key object alone. It is named
// by the key's id alone: two keys may have one name, and a line means one key.
//
// On the key that holds it, an allow line on a tree also gives sight of it, for the actions
// it names. It counts only while the key directly above sees that thing by the same tree or
// a wider one: by its place, being the named key or above it, or by such a line of its own,
// and so on up to the root. Decide asks that each time. No key below is given it, and a key
// gives it to itself never (Narrows).
//
// A key may end. What gives a tree (an allow's on) names a live key or gives nothing. What
// takes away, and what an except skips, is of that key's tree after it has ended too.

// keyID is the shape of a key's id (queue.newKeyID).
var keyID = regexp.MustCompile(`^key_[0-9a-f]{16}$`)

// Tree is the type of an on that names a key's whole tree. No thing is of this type.
const Tree = "Tree"

// Keys is the tree of keys, as it is now, for what a line on a Tree names.
type Keys interface {
	// Up is key id and every key above it, none for one that is not there.
	Up(id string) []string
	// Live says neither id nor a key above it has ended.
	Live(id string) bool
}

func isTree(object string) bool { return typeOf(object) == Tree }

// trees are the lines of rules on a tree.
func trees(rules []Rule) []Rule {
	return slices.DeleteFunc(slices.Clone(rules), func(r Rule) bool { return !isTree(r.On) })
}

// NamesTree says a line of chain names a tree, so Decide needs Ask.Keys, and who made a
// thing even for a root.
func NamesTree(chain []Link) bool {
	in := func(r Rule) bool {
		return isTree(r.On) || slices.ContainsFunc(r.Except, func(x string) bool { return isObject(x) && isTree(x) })
	}
	return slices.ContainsFunc(chain, func(k Link) bool {
		return k.Spec != nil && (slices.ContainsFunc(k.Spec.Allow, in) || slices.ContainsFunc(k.Spec.Forbid, in))
	})
}

// asked is an Ask with the keys its thing belongs to, each with those above it.
type asked struct {
	Ask
	of []string
}

// whose is ask with the keys its thing belongs to, asked by chain. One being made with no
// name yet will be the acting key's.
func whose(chain []Link, ask Ask) asked {
	a := asked{Ask: ask}
	if typ, name := split(ask.On); ask.Made != nil {
		a.of = ask.Made.Of
	} else if held[typ] && name == "" {
		for _, k := range chain {
			a.of = append(a.of, k.Key)
		}
	}
	return a
}

// in says ask's thing belongs to the key that tree, an object, names, live or not.
func (ask asked) in(tree string) bool {
	_, id := split(tree)
	return slices.Contains(ask.of, id)
}

// given is the key whose tree on, of an allow line of the last key of chain, gives for ask:
// the one it names, when that is live and the key above sees its tree. "" when it gives none.
func (ask asked) given(chain []Link, on string) string {
	holder, above := chain[len(chain)-1], chain[:len(chain)-1]
	_, id := split(on)
	if ask.Keys == nil || !ask.Keys.Live(holder.Key) || !ask.Keys.Live(id) || !ask.seesTree(above, id) {
		return ""
	}
	return id
}

// seesTree says the last key of chain sees ask's thing as one of the tree of key top: a
// root, a key at top or above it, or one that was given a tree that holds top.
func (ask asked) seesTree(chain []Link, top string) bool {
	if len(chain) <= 1 {
		return true
	}
	k, up := chain[len(chain)-1], ask.Keys.Up(top)
	if slices.Contains(up, k.Key) {
		return true
	}
	level, _ := ActionLevel(ask.Action)
	return k.Spec != nil && slices.ContainsFunc(k.Spec.Allow, func(r Rule) bool {
		return isTree(r.On) && r.names(ask.Action, level) && !r.skipsThing(ask) && slices.Contains(up, ask.given(chain, r.On))
	})
}

// covers says do holds of some action r names: each one filed under its level, or its own.
// What a line gives is asked of each, and not of its own word: the key above may hold only
// some of them.
func (r Rule) covers(do func(action string) bool) bool {
	for a, l := range actions {
		if r.names(a, l) && do(a) {
			return true
		}
	}
	return false
}

// givenTo says allow r of the last key of chain gives it the tree ask's thing is in, for an
// action r names, whichever ask is of.
func (r Rule) givenTo(chain []Link, ask asked) bool {
	return isTree(r.On) && !r.skipsThing(ask) && r.covers(func(action string) bool {
		ask.Action = action
		return slices.Contains(ask.of, ask.given(chain, r.On))
	})
}

// Given says an allow line of the last key of chain, on a tree that key id is in, gives that
// tree for at least one action it names, as Decide finds it (given): for the row of id, which
// lists who was given sight over it. No forbid and no thing in an except is looked at, of any
// key of chain: what those leave of it Decide alone says. So a key whose other lines narrow
// it, or stop it, is listed too.
func Given(chain []Link, id string, keys Keys) bool {
	if len(chain) == 0 || chain[len(chain)-1].Spec == nil {
		return false
	}
	up := keys.Up(id)
	return slices.ContainsFunc(chain[len(chain)-1].Spec.Allow, func(r Rule) bool {
		return r.givesOneOf(chain, keys, func(top string) bool { return slices.Contains(up, top) })
	})
}

// givesOneOf says allow r of the last key of chain gives, for some action it names, a tree
// whose key is one of those in says. The ask is of no thing, so no except skips it.
func (r Rule) givesOneOf(chain []Link, keys Keys, in func(top string) bool) bool {
	return isTree(r.On) && r.covers(func(action string) bool {
		top := asked{Ask: Ask{Action: action, Keys: keys}}.given(chain, r.On)
		return top != "" && in(top)
	})
}

// GivesNothing are the fields of the allow lines on a tree of the last key of chain that
// give nothing now.
func GivesNothing(chain []Link, keys Keys) (fields []string) {
	if len(chain) == 0 || chain[len(chain)-1].Spec == nil {
		return nil
	}
	for i, r := range chain[len(chain)-1].Spec.Allow {
		if isTree(r.On) && !r.givesOneOf(chain, keys, func(string) bool { return true }) {
			fields = append(fields, at("allow", i)+".on")
		}
	}
	return fields
}

// treeWithin says the key tree a names is at or below the one tree b names.
func treeWithin(a, b string, keys Keys) bool {
	_, an := split(a)
	_, bn := split(b)
	return an == bn || keys != nil && slices.Contains(keys.Up(an), bn)
}
