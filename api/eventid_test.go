package api

import (
	"encoding/json"
	"go/ast"
	"go/parser"
	gotoken "go/token"
	"go/types"
	"io/fs"
	"path/filepath"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/policy"
	"github.com/staysup/agentbus/queue"
)

// An event's id is told the same to every reader, before and after a change of what it may
// read, in every field that names an event (names:"event"): one made of another thing's id
// as its hash, and one made of none as it is.
func TestAnEventsIDIsTheSameToEveryReader(t *testing.T) {
	t.Parallel()
	x := newSightEnv(t)
	x.joined(t, x.bob.key.Key, box1)
	made := map[string]string{"key": "evt_kr_" + x.bob.key.ID, "turn": "dr_on_0000000000000001_" + x.bob.turn, "run": "evt_ad_" + x.bob.run, "step": "evt_as_" + x.bob.run + "_scan",
		"agent": "evt_x_" + string(x.bob.agent), "machine": "evt_rm_evt_0000000000000001_" + box1, "session": "sc_" + x.bob.session, "left out": "e-0123abcd-7.left_out"}
	same := map[string]string{"random": "evt_0123456789abcdef", "the gateway's": "e-0123abcd-7"}
	own := onTree(x.alice.key.ID, "read", "getKey")
	hers := x.keyOf(t, token, "hers", own...)
	told := func(bearer string, e event.Event) map[string]any {
		t.Helper()
		e.Session, e.Kind, e.Time = x.alice.session, event.FilesRemoved, x.at
		data, err := json.Marshal(e)
		if err != nil {
			t.Fatal(err)
		}
		out, ok := x.api.eventsFor(x.callerWith(t, bearer), "streamEvents").serves(data)
		var v map[string]any
		if !ok || json.Unmarshal(out, &v) != nil {
			t.Fatalf("an event of a session it reads is not sent: %s", out)
		}
		return v
	}
	fields := 0
	each := map[string]bool{}
	walkIDs(reflect.TypeFor[event.Event](), nil, func(path []int, at string) {
		fields++
		ask := func(bearer, id string) any {
			var e event.Event
			v := reflect.ValueOf(&e).Elem()
			for _, i := range path {
				if v.Kind() == reflect.Pointer {
					v.Set(reflect.New(v.Type().Elem()))
					v = v.Elem()
				}
				v = v.Field(i)
			}
			v.SetString(id)
			var got any = told(bearer, e)
			for _, name := range strings.Split(at, ".") {
				got = got.(map[string]any)[name]
			}
			return got
		}
		want := map[string]string{}
		for what, id := range made {
			got, _ := ask(hers.Key, id).(string)
			if want[what] = got; got == id || len(got) != 20 || !strings.HasPrefix(got, "evt_") || got != toldID(id) {
				t.Errorf("%s made of a %s is told as %q", at, what, got)
			}
			each[got] = true
		}
		for what, id := range same {
			want[what] = id
		}
		x.lines(t, hers.ID, policy.Spec{Allow: append(onTree(x.bob.key.ID, "read", "getKey"), own...)})
		for who, bearer := range map[string]string{"the root": token, "alice": x.alice.key.Key, "one whose sight changed": hers.Key} {
			for what, id := range made {
				if got := ask(bearer, id); got != want[what] {
					t.Errorf("%s is told %v for a %s's in %s, not %s", who, got, what, at, want[what])
				}
			}
			for what, id := range same {
				if got := ask(bearer, id); got != id {
					t.Errorf("%s is told %v for %s in %s", who, got, what, at)
				}
			}
		}
		x.lines(t, hers.ID, policy.Spec{Allow: own})
	})
	if fields != 4 || len(each) != len(made) {
		t.Errorf("%d fields hold an event's id, and %d ids are told for %d", fields, len(each), len(made))
	}
}

// walkIDs hears of each field below ty that is tagged as an event's id, with its JSON path.
func walkIDs(ty reflect.Type, path []int, hear func(path []int, at string)) {
	var walk func(ty reflect.Type, path []int, at string, in []reflect.Type)
	walk = func(ty reflect.Type, path []int, at string, in []reflect.Type) {
		if ty.Kind() == reflect.Pointer {
			ty = ty.Elem()
		}
		for _, was := range in {
			if was == ty {
				return
			}
		}
		if ty.Kind() != reflect.Struct || !strings.HasSuffix(ty.PkgPath(), "/event") {
			return
		}
		for i := range ty.NumField() {
			f := ty.Field(i)
			p := append(append([]int(nil), path...), i)
			if kind, _, _ := named(f); kind == "event" {
				hear(p, at+jsonName(f))
			}
			walk(f.Type, p, at+jsonName(f)+".", append(in, ty))
		}
	}
	walk(ty, path, "", nil)
}

// What a page of events costs in reads of the keys does not grow with the ids its events
// are made of, nor with the keys that are not there.
func TestAnEventsIDAsksNothing(t *testing.T) {
	t.Parallel()
	x := newSightEnv(t)
	r := x.api.eventsFor(x.callerWith(t, x.keyOf(t, token, "hers", onTree(x.alice.key.ID, "read", "getKey")...).Key), "streamEvents")
	serve := func(e event.Event) bool {
		t.Helper()
		e.Time = x.at
		data, err := json.Marshal(e)
		if err != nil {
			t.Fatal(err)
		}
		_, ok := r.serves(data)
		return ok
	}
	if !serve(event.Event{ID: "evt_0123456789abcdef", Kind: event.FilesRemoved, Session: x.alice.session}) {
		t.Fatal("an event of a session it reads is not sent")
	}
	tree := r.c.sight.tree
	for range 100 {
		gone := queue.NewID("key_")
		if !serve(event.Event{ID: "evt_kr_" + gone, Kind: event.FilesRemoved, Session: x.alice.session}) {
			t.Fatal("an event is not sent for its id")
		}
		for range 2 {
			if serve(event.Event{ID: "evt_0123456789abcdef", Kind: event.KeyCreated, KeyID: gone}) {
				t.Fatal("an event of a key that is not there is sent")
			}
			if !r.c.sight.noKey[gone] {
				t.Fatal("that a key is not there is not remembered, so it is asked for again")
			}
		}
	}
	if r.c.sight.tree != tree {
		t.Error("the keys are read again for one that is not there")
	}
}

// An id told as it is has the shape of one made of nothing (opaque), and only what is listed
// here may make that shape. So every text of this repository that could begin such an id is
// looked at, wherever it stands and whatever it is given to: any other id, of a kind added
// later too, is told as its hash.
func TestOnlyARandomIDIsToldAsItIs(t *testing.T) {
	t.Parallel()
	random := map[string]string{ // what makes one, as it is written, with one it makes
		`"evt_" + randomHex(8)`: newEventID(), `queue.NewID("evt_")`: queue.NewID("evt_"), `NewID("evt_")`: queue.NewID("evt_"),
		`fmt.Sprintf("e-%s-%d", g.run, g.seq.Add(1))`:               "e-0123abcd-7",
		`"e-" + g.run + "-" + strconv.FormatUint(g.seq.Add(1), 10)`: "e-0123abcd-7",
		`"evt_" + hex.EncodeToString(sum[:8])`:                      toldID("evt_kr_x"),     // a hash already: toldID's, and recordUnoffered's
		`fmt.Sprintf("evt_%016x", v)`:                               "evt_0000000000000001", // a version of settingstest, which only tests use
	}
	for how, id := range random {
		if toldID(id) != id {
			t.Errorf("%s makes %s, told as %s", how, id, toldID(id))
		}
	}
	// What could begin an opaque id: up to where a value is put in.
	begins := regexp.MustCompile(`^(evt?_?|evt_[0-9a-f]{1,16}|e-[0-9a-f]{0,8}|e-[0-9a-f]{8}-[0-9]*)$`)
	found := map[string]bool{}
	fset := gotoken.NewFileSet()
	err := filepath.WalkDir("..", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && (d.Name() == "testdata" || d.Name() == ".git" || d.Name() == "node_modules" || strings.HasPrefix(d.Name(), "_")) {
			return filepath.SkipDir
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		file, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			return err
		}
		var above []ast.Node
		ast.Inspect(file, func(n ast.Node) bool {
			if n == nil {
				above = above[:len(above)-1]
				return true
			}
			above = append(above, n)
			lit, ok := n.(*ast.BasicLit)
			if !ok || lit.Kind != gotoken.STRING {
				return true
			}
			text, err := strconv.Unquote(lit.Value)
			if err != nil {
				return true
			}
			text, _, _ = strings.Cut(text, "%")
			if !begins.MatchString(text) {
				return true
			}
			// The whole text it is part of: what it is joined with, and the call that is given it.
			how := ast.Expr(lit)
			for i := len(above) - 2; i >= 0; i-- {
				if sum, ok := above[i].(*ast.BinaryExpr); ok && sum.Op == gotoken.ADD {
					how = sum
				} else if call, ok := above[i].(*ast.CallExpr); ok && how == ast.Expr(lit) {
					how = call
				} else {
					break
				}
			}
			if _, ok := random[types.ExprString(how)]; !ok {
				t.Errorf("%s: %s may make an id that is told as it is: say here that it is made of no other thing, or begin it with a word", fset.Position(lit.Pos()), types.ExprString(how))
			}
			found[types.ExprString(how)] = true
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for how := range random {
		if !found[how] {
			t.Errorf("nothing makes an id as %s any more: this test no longer finds it", how)
		}
	}
}
