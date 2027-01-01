package policy

import "slices"

// A key's whole tree: on Tree::<key>, by the key's id or its name, is every thing that key
// and every key below it made, of each type whose maker is asked (held), those made later
// too. Key::<key> is the key object alone. A tree is of one key, so its name holds no *.
//
// On the key that holds it, an allow line on a tree also gives sight of it, for the actions
// it names. It counts only while the key directly above sees that thing by the same tree or
// a wider one: by its place, being the named key or above it, or by such a line of its own,
// and so on up to the root. Decide asks that each time. No key below is given it, and a key
// gives it to itself never (Narrows).
//
// A name is not a key's alone, and a key may end. So in doubt a line on a tree gives less:
// what gives (an allow's on, a forbid's except) names one live key or nothing, and what
// takes away (a forbid's on, an allow's except) names each key that has or had the name.

// Tree is the type of an on that names a key's whole tree. No thing is of this type.
const Tree = "Tree"

// Keys is the tree of keys, as it is now, for what a line on a Tree names.
type Keys interface {
	// Up is key id and every key above it, none for one that is not there.
	Up(id string) []string
	// Live says neither id nor a key above it has ended.
	Live(id string) bool
	// Called are the keys word names, by id or by name, the ended ones too.
	Called(word string) []string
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

// calledIn says a key object names, live or not, is one ask's thing belongs to.
func (ask asked) calledIn(object string) bool {
	_, word := split(object)
	return slices.Contains(ask.of, word) || ask.Keys != nil &&
		slices.ContainsFunc(ask.Keys.Called(word), func(id string) bool { return slices.Contains(ask.of, id) })
}

// oneIn says object names one live key, and ask's thing belongs to it.
func (ask asked) oneIn(object string) bool {
	if ask.Keys == nil {
		return false
	}
	_, word := split(object)
	live := slices.DeleteFunc(slices.Clone(ask.Keys.Called(word)), func(id string) bool { return !ask.Keys.Live(id) })
	return len(live) == 1 && slices.Contains(ask.of, live[0])
}

// given is the key whose tree on, of an allow line of the last key of chain, gives for ask:
// the one live key of that name whose tree the key above sees. "" when it gives none.
func (ask asked) given(chain []Link, on string) string {
	holder, above := chain[len(chain)-1], chain[:len(chain)-1]
	if ask.Keys == nil || !ask.Keys.Live(holder.Key) {
		return ""
	}
	_, word := split(on)
	one := ""
	for _, id := range ask.Keys.Called(word) {
		if !ask.Keys.Live(id) || !ask.seesTree(above, id) {
			continue
		}
		if one != "" {
			return ""
		}
		one = id
	}
	return one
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
		return isTree(r.On) && r.names(ask.Action, level) && !r.skipsThing(ask, true) && slices.Contains(up, ask.given(chain, r.On))
	})
}

// givenTo says allow r of the last key of chain gives it the tree ask's thing is in, for
// the action r itself names.
func (r Rule) givenTo(chain []Link, ask asked) bool {
	if !isTree(r.On) {
		return false
	}
	ask.Action = r.Action
	return !r.skipsThing(ask, true) && slices.Contains(ask.of, ask.given(chain, r.On))
}

// Given says a line of the last key of chain gives it sight over key id, and so over what
// id made, for some action: for the row of id, which lists who was given it.
func Given(chain []Link, id string, keys Keys) bool {
	if len(chain) == 0 || chain[len(chain)-1].Spec == nil {
		return false
	}
	ask := asked{Ask{On: Named(KeyType, id), Keys: keys}, keys.Up(id)}
	return slices.ContainsFunc(chain[len(chain)-1].Spec.Allow, func(r Rule) bool { return r.givenTo(chain, ask) })
}

// GivesNothing are the fields of the allow lines on a tree of the last key of chain that
// give nothing now.
func GivesNothing(chain []Link, keys Keys) (fields []string) {
	if len(chain) == 0 || chain[len(chain)-1].Spec == nil {
		return nil
	}
	for i, r := range chain[len(chain)-1].Spec.Allow {
		if isTree(r.On) && (asked{Ask: Ask{Action: r.Action, Keys: keys}}).given(chain, r.On) == "" {
			fields = append(fields, at("allow", i)+".on")
		}
	}
	return fields
}

// treeWithin says each key tree a names is at or below the one key tree b names.
func treeWithin(a, b string, keys Keys) bool {
	_, an := split(a)
	_, bn := split(b)
	if an == bn {
		return true
	}
	if keys == nil {
		return false
	}
	in, top := keys.Called(an), keys.Called(bn)
	return len(in) > 0 && len(top) == 1 && !slices.ContainsFunc(in, func(id string) bool { return !slices.Contains(keys.Up(id), top[0]) })
}
