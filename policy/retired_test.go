package policy

import (
	"encoding/json"
	"math/rand"
	"slices"
	"strings"
	"testing"
)

// boxForms are the forms of a line that named the box, which 0.8 took out of
// the vocabulary, as keys and packages of an earlier release hold them.
var boxForms = []string{
	`{"allow":[{"action":"box"}]}`,
	`{"allow":[{"action":"box","on":"Box::none"}]}`,
	`{"allow":[{"action":"read"},{"action":"box","on":"Box::none"}]}`,
	`{"allow":[{"action":"permissions","except":["box"]}]}`,
	`{"allow":[{"action":"permissions","on":"Box::none"}]}`,
	`{"forbid":[{"action":"box"}]}`,
	`{"forbid":[{"action":"box","on":"Box::*"}]}`,
	`{"forbid":[{"action":"permissions","on":"Box::none"}]}`,
	`{"forbid":[{"action":"permissions","except":["box"]}]}`,
	`{"forbid":[{"action":"permissions","except":["createAgent","box"]}]}`,
	`{"forbid":[{"action":"permissions","except":["Box::none"]}]}`,
}

// stored is doc read as a key's row is.
func stored(t *testing.T, doc string) Spec {
	t.Helper()
	var s Spec
	if err := json.Unmarshal([]byte(doc), &s); err != nil {
		t.Fatalf("%s does not load: %v", doc, err)
	}
	return s
}

// withoutBox is s with every word of the box taken out: a line on it goes, and a line
// that skips it skips the rest.
func withoutBox(s Spec) Spec {
	s = s.Clone()
	lines := func(in []Rule) []Rule {
		out := slices.DeleteFunc(in, func(r Rule) bool { return r.Action == "box" || typeOf(r.On) == "Box" })
		for i := range out {
			out[i].Except = slices.DeleteFunc(out[i].Except, func(x string) bool { return x == "box" || typeOf(x) == "Box" })
		}
		return out
	}
	s.Allow, s.Forbid = lines(s.Allow), lines(s.Forbid)
	return s
}

// everyAsk is every action of the vocabulary, and use at each level, on no object
// and on each type's: one, one with no name yet, and any.
func everyAsk() []Ask {
	on := []string{""}
	for _, typ := range ResourceTypes {
		on = append(on, Named(typ, "a"), New(typ), Every(typ))
	}
	var out []Ask
	for _, o := range on {
		for action := range Actions() {
			out = append(out, Ask{Action: action, On: o, Made: own})
		}
		for _, l := range Levels() {
			out = append(out, Ask{Action: l.String(), On: o, Made: own})
		}
		for _, l := range useLevels {
			out = append(out, Ask{Action: Use, Level: l, On: o, Made: own})
		}
	}
	return out
}

// Each form loads and is written back as it was, matches nothing, and is said to in
// the words any unknown one gets.
func TestALineOnTheBoxLoadsAndMatchesNothing(t *testing.T) {
	t.Parallel()
	root := Root()
	for _, doc := range boxForms {
		s := stored(t, doc)
		if b, err := json.Marshal(s); err != nil || string(b) != doc {
			t.Errorf("%s is written back as %s, %v", doc, b, err)
		}
		if d := Decide([]Link{{"key_root", &root}, {"key_a", &s}}, Ask{Action: "box", On: "Box::none"}); d.Allow || d.Rule != "box is no action of the vocabulary" {
			t.Errorf("%s: asked of the box: %+v", doc, d)
		}
		if w := strings.Join(s.Warnings(nil), "; "); !strings.Contains(w, `"box" is no action AgentBus knows`) && !strings.Contains(w, `"Box" is no type AgentBus knows`) {
			t.Errorf("%s: warnings %q", doc, w)
		}
	}
	for name := range Actions() {
		if retired[name] {
			t.Errorf("%s is in the vocabulary and retired", name)
		}
	}
	if slices.Contains(ResourceTypes, "Box") {
		t.Error("Box is a type of object")
	}
}

// Nothing else a key allows or forbids changes: every other action is decided the
// same with the box's words as without them, on the acting key and on one above it.
func TestTheBoxLinesChangeNoOtherDecision(t *testing.T) {
	t.Parallel()
	asks := everyAsk()
	yes, no := 0, 0
	same := func(what string, with, without []Link, asks []Ask) {
		t.Helper()
		for _, ask := range asks {
			a, b := Decide(with, ask).Allow, Decide(without, ask).Allow
			if a != b {
				t.Errorf("%s: %+v is %v, and %v without the box's words", what, ask, a, b)
			}
			if a {
				yes++
			} else {
				no++
			}
		}
	}
	root := Root()
	below := Spec{Allow: []Rule{{Action: "read"}, {Action: "permissions"}}}
	for _, doc := range boxForms {
		with := stored(t, doc)
		without := withoutBox(with)
		same(doc, []Link{{"key_root", &root}, {"key_a", &with}}, []Link{{"key_root", &root}, {"key_a", &without}}, asks)
		same(doc+" above", []Link{{"key_a", &with}, {"key_b", &below}}, []Link{{"key_a", &without}, {"key_b", &below}}, asks)
	}
	// And in generated keys, a word of the box put anywhere.
	r := rand.New(rand.NewSource(20261230))
	for range 5000 {
		base := genSpec(r)
		with := base.Clone()
		if len(with.Allow) > 0 {
			i := r.Intn(len(with.Allow))
			with.Allow[i].Except = append(with.Allow[i].Except, "box")
			with.Allow = append(with.Allow, Rule{Action: "box", On: "Box::none"})
		}
		if len(with.Forbid) > 0 {
			with.Forbid[0].Except = append(with.Forbid[0].Except, "box", "Box::none")
		}
		with.Forbid = append(with.Forbid, Rule{Action: "box"})
		some := make([]Ask, 0, 6)
		for range 6 {
			some = append(some, genAsk(r))
		}
		same("a generated key", []Link{{"key_a", &with}}, []Link{{"key_a", base}}, some)
	}
	if yes < 2000 || no < 2000 {
		t.Fatalf("too few cases met: %d yes, %d no", yes, no)
	}
}

// A key below still fits with a line on the box, whatever the keys above hold, and
// one that has such a line may be edited, by itself too: the line kept, taken off,
// or left out of an except. A word that never was one is held to as before.
func TestAKeyWithABoxLineStillFits(t *testing.T) {
	t.Parallel()
	some := stored(t, `{"allow":[{"action":"read"},{"action":"write"},{"action":"permissions"}]}`)
	steward := stored(t, `{"allow":[{"action":"read","on":"Integration::github"},{"action":"box","on":"Box::none"}]}`)
	above := []Link{{"key_above", &some}}
	if gap := Covered(above, steward, nil); gap != nil {
		t.Errorf("the box's line under a key of some levels: %v", gap)
	}
	for _, doc := range boxForms {
		s := stored(t, doc)
		if gap := Covered([]Link{{"key_above", &s}}, s, nil); gap != nil {
			t.Errorf("%s: the same lines below it: %v", doc, gap)
		}
		narrower := s.Clone()
		narrower.Forbid = append(narrower.Forbid, Rule{Action: "delete"})
		if why := Narrows(s, narrower, nil); why != "" {
			t.Errorf("%s: with a forbid more: %s", doc, why)
		}
		bare := withoutBox(s)
		if gap := Covered([]Link{{"key_above", &s}}, bare, nil); gap != nil {
			t.Errorf("%s: the same lines with the box's words out: %v", doc, gap)
		}
		if why := Narrows(s, bare, nil); why != "" {
			t.Errorf("%s: the box's words taken off: %s", doc, why)
		}
	}
	if gap := Covered(above, Spec{Allow: []Rule{{Action: "launchRocket"}}}, nil); gap == nil {
		t.Error("a word that never was an action is covered by some levels")
	}
}
