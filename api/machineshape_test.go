package api

import (
	"encoding/json"
	"go/ast"
	"go/parser"
	gotoken "go/token"
	"io/fs"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/queue"
)

// machineReads are the functions that read machines, all of them, and what each does so that
// its caller is told of none its own list leaves out. A new one is looked at and added here.
var machineReads = map[string]string{
	"runnerReports":      "the one source of the rows: runnersFor and runnersThere alone call it",
	"runnersFor":         "keeps the rows its caller's lines let it read, and counts over those",
	"runnersThere":       "keeps those of machinesFor",
	"runnerViews":        "counts: runnersFor counts again where a row was left out",
	"writeRunner":        "the row of a machine the caller has just changed",
	"setTurnsAtOnce":     "a change of a machine, asked in its write",
	"changeMachineLabel": "a change of a machine, asked in its write",
	"labelNotSet":        "a label of a machine the caller may change: its door has asked",
	"reportedRunners":    "no answer: its two callers keep what machinesFor or runnersFor does",
	"listHarnesses":      "waits for a first report, and tells runnersFor's rows",
	"reportedModels":     "keeps those of machinesFor",
	"onRunners":          "keeps those of machinesFor",
	"mayOpenOn":          "tells why in needsWhy's words, which are those of machinesFor",
	"withMachines":       "asks the view of each name, and places a turn over its machines",
	"typedMachine":       "asks the view of the machine named, and of each that is online",
	"homeFiles":          "keeps the folders of machinesFor",
	"machineOfRef":       "keeps the folders of machinesFor",
	"told":               "the names of those machinesFor keeps",
	"mayName":            "keeps those of machinesFor",
	"scratchMachine":     "the machine was asked of mayName or namedMachine before",
	"machinesFor":        "the machine of the caller's own turn",
	"turnProcesses":      "the machine of a turn the caller reads",
	"newJoinCode":        "asked of the machine, by approveMachine, before",
	"machine":            "sight.go: whether a machine is there, for one who sees them all",
}

// queueReads are the methods of the queue that tell of machines: each that answers with a
// type of these, whatever it is called, and those that say of one that it is there.
func queueReads() map[string]bool {
	tells := []reflect.Type{reflect.TypeFor[queue.Runner](), reflect.TypeFor[queue.OnlineMachine](), reflect.TypeFor[queue.RunnerFolder](),
		reflect.TypeFor[queue.Placement](), reflect.TypeFor[queue.DelegatedCount]()}
	out := map[string]bool{"MachineSeen": true, "MachineKnown": true, "PlaceRefusal": true, "TurnMachine": true}
	q := reflect.TypeFor[*queue.Queue]()
	for i := range q.NumMethod() {
		m := q.Method(i)
		for j := range m.Type.NumOut() {
			if typeHas(m.Type.Out(j), func(ty reflect.Type) bool { return slices.Contains(tells, ty) }, map[reflect.Type]bool{}) {
				out[m.Name] = true
			}
		}
	}
	return out
}

// Every read of the machines or their reports is in a function that is listed, with why it
// tells its caller of none that the caller's own list leaves out.
func TestEveryReadOfMachinesIsLookedAt(t *testing.T) {
	t.Parallel()
	reads := queueReads()
	for _, name := range []string{"Runners", "MachineRows", "Machine", "Machines", "Folders", "Placements", "Delegated"} {
		if !reads[name] {
			t.Errorf("the queue's %s is not found as a read of machines", name)
		}
	}
	set := gotoken.NewFileSet()
	pkgs, err := parser.ParseDir(set, ".", func(f fs.FileInfo) bool { return !strings.HasSuffix(f.Name(), "_test.go") }, 0)
	if err != nil {
		t.Fatal(err)
	}
	used := map[string]bool{}
	for _, f := range pkgs["api"].Files {
		for _, d := range f.Decls {
			fn, ok := d.(*ast.FuncDecl)
			if !ok {
				continue
			}
			ast.Inspect(fn, func(n ast.Node) bool {
				s, ok := n.(*ast.SelectorExpr)
				if !ok {
					return true
				}
				w, name := word(s), s.Sel.Name
				unfiltered := name == "runnerReports" || name == "runnerViews" || name == "reportedRunners"
				if !unfiltered && !(reads[name] && strings.HasSuffix(w, "cfg.Queue."+name)) {
					return true
				}
				if used[fn.Name.Name] = true; machineReads[fn.Name.Name] == "" {
					t.Errorf("%s: %s reads %s: start from the machines there for the caller (machinesFor), and say so in machineReads", set.Position(n.Pos()), fn.Name.Name, name)
				}
				return true
			})
		}
	}
	for name := range machineReads {
		if !used[name] {
			t.Errorf("%s reads no machines: take it off the list", name)
		}
	}
}

// machineRows are the answers that are rows of machines or of what one reports, each kept
// or left out whole by its route: the machine is what the row is of.
var machineRows = map[string]string{
	"RunnerInfo.ID":          "runnersFor keeps the row",
	"RunnerInfo.Machine":     "runnersFor keeps the row",
	"RunnerHarness.Runner":   "runnersFor keeps the row, for listHarnesses",
	"RunnerFolder.Machine":   "runnersFor keeps the row, for listFolders",
	"RunnerFolder.Runner":    "runnersFor keeps the row, for listFolders",
	"HomeFileList.Machine":   "homeFiles finds the folder among those machinesFor keeps",
	"PlanReading.Runner":     "planUsage keeps the reading",
	"MachineRefusal.Machine": "cannotRunOn keeps the row",
}

// saysMachine says f may hold the id of a machine, by its name or by what it says of itself.
func saysMachine(f reflect.StructField) bool {
	name, doc := jsonName(f), f.Tag.Get("doc")
	return slices.Contains([]string{"machine", "runner", "connector"}, name) || strings.HasSuffix(name, "_machine") || strings.HasSuffix(name, "_runner") ||
		strings.Contains(doc, "con_ and 16") || strings.Contains(doc, "machine's id") || strings.Contains(doc, "the machine, by its")
}

// Every field of an answer or an event that can hold a machine's id is tagged as one, or is of
// a row listed above. A tagged one is left out for who may not list that machine, whatever
// route or event holds it: each is filled here and sent, one at a time.
func TestEveryFieldThatNamesAMachineIsAsked(t *testing.T) {
	t.Parallel()
	x := newSightEnv(t)
	boxOf(t, x.env, "walrus-box", x.bob.key.ID, queue.Capabilities{Machine: box1, OS: "linux"})
	boxOf(t, x.env, "alices-box", x.alice.key.ID, queue.Capabilities{Machine: box2, OS: "linux"})
	but := `"policy":{"allow":[{"action":"read","on":"Tree::` + x.keyID(t) + `"}],"forbid":[{"action":"read","on":"Tree::` + x.bob.key.ID + `"}]}`
	c := x.callerWith(t, keyWith(t, x.env, token, "not his", but).Key)
	see := x.api.seenBy(c)
	ofEvent := reflect.TypeFor[event.Event]()
	seen, used, tagged := map[reflect.Type]bool{}, map[string]bool{}, 0
	// fill makes a value of the type that path starts at, with word in the field it ends at.
	var fill func(ty reflect.Type, path []int, word string) reflect.Value
	fill = func(ty reflect.Type, path []int, word string) reflect.Value {
		v := reflect.New(ty).Elem()
		switch ty.Kind() {
		case reflect.Pointer:
			v.Set(reflect.New(ty.Elem()))
			v.Elem().Set(fill(ty.Elem(), path, word))
		case reflect.Slice:
			v.Set(reflect.Append(v, fill(ty.Elem(), path, word)))
		case reflect.Map:
			v.Set(reflect.MakeMap(ty))
			v.SetMapIndex(reflect.New(ty.Key()).Elem(), fill(ty.Elem(), path, word))
		case reflect.Struct:
			v.Field(path[0]).Set(fill(ty.Field(path[0]).Type, path[1:], word))
		default:
			v.SetString(word)
		}
		return v
	}
	sent := func(top reflect.Type, path []int, word string) string {
		v := fill(top, path, word)
		if top != ofEvent {
			out, err := json.Marshal(see.tell(v.Interface()))
			if err != nil {
				t.Fatal(err)
			}
			return string(out)
		}
		e := v.Interface().(event.Event)
		e.Session, e.Kind = x.alice.session, event.TurnCompleted
		out, ok := see.serves(mustJSON(t, e))
		if !ok {
			t.Fatalf("an event of a session it reads is not served: %v", path)
		}
		return string(out)
	}
	var look func(top, ty reflect.Type, path []int)
	look = func(top, ty reflect.Type, path []int) {
		for ty.Kind() == reflect.Pointer || ty.Kind() == reflect.Slice || ty.Kind() == reflect.Map {
			ty = ty.Elem()
		}
		if ty.Kind() != reflect.Struct || seen[ty] || !strings.Contains(ty.PkgPath(), "agentbus") {
			return
		}
		seen[ty] = true
		for i := range ty.NumField() {
			f, at := ty.Field(i), append(slices.Clone(path), i)
			if !f.IsExported() && !f.Anonymous || jsonName(f) == "-" {
				continue
			}
			name := ty.Name() + "." + f.Name
			switch {
			case machineRows[name] != "":
				if used[name] = true; namesMachine(f) {
					t.Errorf("%s is tagged and excused", name)
				}
			case namesMachine(f):
				tagged++
				if got := sent(top, at, box1); strings.Contains(got, box1) {
					t.Errorf("%s of a %s tells of a machine that is not listed: %s", name, top, got)
				}
				if got := sent(top, at, box2); !strings.Contains(got, box2) {
					t.Errorf("%s of a %s leaves out one that is: %s", name, top, got)
				}
			case f.Type.Kind() == reflect.String && saysMachine(f):
				t.Errorf("%s can hold a machine's id: tag it names:\"machine,leave\", or say in machineRows who keeps its row", name)
			}
			look(top, f.Type, at)
		}
	}
	look(ofEvent, ofEvent, nil)
	for _, rt := range routes {
		if rt.self {
			continue // a runner's own: what it is told of its own machine and jobs
		}
		for _, re := range rt.replies {
			if re.body != nil {
				look(reflect.TypeOf(re.body), reflect.TypeOf(re.body), nil)
			}
		}
	}
	for name := range machineRows {
		if !used[name] {
			t.Errorf("%s is excused and is no field of an answer", name)
		}
	}
	if tagged < 8 {
		t.Errorf("%d fields are tagged: the walk misses some", tagged)
	}
}
