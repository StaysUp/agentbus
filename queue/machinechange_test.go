package queue

import (
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/staysup/agentbus/policy"
)

// writesMachine is SQL that writes a machine's row, or a label set on a machine.
var writesMachine = regexp.MustCompile(`(?i)\b(UPDATE(\s+OR\s+\w+)?|INTO|DELETE\s+FROM)\s+(runners|machine_labels)\b`)

// unaskedMachineWrites are the functions, and the constants, of f that write a machine
// outside the body of a changeMachine. takes says that one takes its caller, a By.
func unaskedMachineWrites(f *ast.File) map[string]bool {
	out := map[string]bool{}
	for _, d := range f.Decls {
		name, takes := "", false
		if fn, is := d.(*ast.FuncDecl); is {
			name = fn.Name.Name
			ast.Inspect(fn.Type, func(n ast.Node) bool {
				id, is := n.(*ast.Ident)
				takes = takes || is && id.Name == "By"
				return true
			})
		}
		ast.Inspect(d, func(n ast.Node) bool {
			switch n := n.(type) {
			case *ast.ValueSpec:
				if _, top := d.(*ast.GenDecl); top {
					name = n.Names[0].Name
				}
			case *ast.CallExpr:
				s, is := n.Fun.(*ast.SelectorExpr)
				return !is || s.Sel.Name != "changeMachine"
			case *ast.BasicLit:
				if writesMachine.MatchString(n.Value) {
					out[name] = takes
				}
			}
			return true
		})
	}
	return out
}

// Every write of a machine that a caller asks for asks whose the machine is in its own
// transaction: it is the body of a changeMachine. Every other write is listed here with who
// makes it, and is no caller's: it takes no By. So a new one fails until it asks, or says
// here why it need not.
func TestEveryWriteOfAMachineAsks(t *testing.T) {
	t.Parallel()
	const own, control = "the machine's own runner, by its token", "control itself, asked by nobody"
	listed := map[string]string{
		"RegisterRunner": "agentbus up's own runner, by the enrollment token in up's memory: no key reaches it",
		"Join":           "a join code's: it asks mayTakeTx in the same transaction",
		"takeOverTx":     "part of a machine's join (Join, which asks mayTakeTx) or of up's own enroll",
		"Take":           own,
		"Heartbeat":      own,
		"RunnerBeat":     own,
		"stampHomes":     own,
		"RunnerRefused":  own,
		"RunnerSeen":     own,
		"NameMachine":    own + "; it claims a removed machine only as mayTakeTx says",
		"MarkGone":       control,
		"dueMarks":       control + ": triggers that mark what the record is owed",
	}
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	found, asked := map[string]bool{}, 0
	for _, path := range files {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(f, func(n ast.Node) bool {
			if s, is := n.(*ast.SelectorExpr); is && s.Sel.Name == "changeMachine" {
				asked++
			}
			return true
		})
		for name, takes := range unaskedMachineWrites(f) {
			found[name] = true
			if listed[name] == "" {
				t.Errorf("%s: %s writes a machine and asks nobody whose it is: make it the body of a changeMachine", path, name)
			} else if takes {
				t.Errorf("%s: %s takes its caller, so it is no write of %s", path, name, listed[name])
			}
		}
	}
	for name := range listed {
		if !found[name] {
			t.Errorf("%s writes no machine: take it off the list", name)
		}
	}
	if asked != 4 {
		t.Errorf("%d writes ask, want remove, turns at once, and a label's set and removal", asked)
	}
	// It sees each way to forget.
	for src, want := range map[string]int{
		"func (q *Queue) RenameBy(m string, by *By) error { return q.tx(func(tx T) error { return tx.Exec(`UPDATE runners SET name = ?`, m) }) }":                                     1,
		"func (q *Queue) Rename(m string) error { q.changeMachine(t, m, a, by, f); return q.db.Exec(`update runners SET name = ?`) }":                                                 1,
		"func (q *Queue) Drop(m string) error { return q.db.Exec(`DELETE FROM machine_labels WHERE machine = ?`, m) }":                                                                1,
		"const s = `INSERT OR REPLACE INTO runners(id) VALUES(?)`":                                                                                                                    1,
		"func (q *Queue) RenameBy(m string, by *By) error { return q.changeMachine(t, m, a, by, func(tx T, row string) error { return tx.Exec(`UPDATE runners SET name = ?`, m) }) }": 0,
		"func (q *Queue) Names() error { return q.db.Query(`SELECT name FROM runners`) }":                                                                                             0,
	} {
		f, err := parser.ParseFile(token.NewFileSet(), "x.go", "package queue\n"+src, 0)
		if err != nil {
			t.Fatal(err)
		}
		if got := unaskedMachineWrites(f); len(got) != want {
			t.Errorf("%s: found %v, want %d", src, got, want)
		}
	}
}

// The write asks by the lines the door asked by: a running turn's are those it started
// with, so a line its agent's key got since changes nothing for it, and a key's are its
// lines now. A turn of another key's agent may do nothing to the machine.
func TestAMachineWriteAsksByTheCallersLines(t *testing.T) {
	t.Parallel()
	q, _ := open(t)
	r := runner(t, q, 5)
	j := makeJob(t, q, inFolder("claude", "/a"))
	if _, err := takeStart(t, q, r); err != nil {
		t.Fatal(err)
	}
	own := j.Spec.AgentKey
	set := func(by *By) error {
		n := 3
		_, err := q.SetTurnsAtOnceBy(DefaultTeam, r.MachineID(), &n, by)
		return err
	}
	if err := set(byRef(j.Turn)); !errors.Is(err, ErrMachineRefused) {
		t.Errorf("a turn, on the root's machine: %v", err)
	}
	if _, err := q.db.Exec(`UPDATE runners SET key = ?`, own); err != nil {
		t.Fatal(err)
	}
	k, err := q.Key(DefaultTeam, own)
	if err != nil {
		t.Fatal(err)
	}
	setLines(t, q, own, k.Version, policy.Spec{Forbid: []policy.Rule{{Action: "setTurnsAtOnce"}}})
	if err := set(byRef(j.Turn)); err != nil {
		t.Errorf("a running turn, whose key got a line since: %v", err)
	}
	if err := set(byRef(own)); !errors.Is(err, ErrMachineRefused) {
		t.Errorf("the key itself, which a line forbids it: %v", err)
	}
	if err := set(byRef(testRoot(t, q).ID)); err != nil {
		t.Errorf("the root: %v", err)
	}
	if got, err := q.Machine(DefaultTeam, r.MachineID()); err != nil || got.Capacity != 3 || got.Key != own {
		t.Errorf("the machine: %+v %v", got, err)
	}
}
