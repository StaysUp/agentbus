package api

import (
	"go/ast"
	"go/parser"
	gotoken "go/token"
	"io/fs"
	"reflect"
	"slices"
	"strings"
	"testing"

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
