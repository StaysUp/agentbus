package api

import (
	"go/ast"
	"go/parser"
	gotoken "go/token"
	"io/fs"
	"slices"
	"strings"
	"testing"
)

// The compiler refuses a name where an id is asked, and a policy.Ask where a question is.
// What it cannot refuse is held here, over the source: an object with a maker, or an ask
// of the policy itself, is made in sight.go alone; making says a thing is the caller's
// own, so only what makes one, or gives one a new name, says it; a text becomes an agent's
// id only where one is read as such; and a view is stamped as asked by its one reader.
func TestOnlySightSaysWhatAnObjectIs(t *testing.T) {
	t.Parallel()
	set := gotoken.NewFileSet()
	pkgs, err := parser.ParseDir(set, ".", func(f fs.FileInfo) bool { return !strings.HasSuffix(f.Name(), "_test.go") }, 0)
	if err != nil {
		t.Fatal(err)
	}
	only := map[string][]string{
		// a new agent or its new name, a new automation, a new key
		"making": {"createAgent", "updateSaved", "addAutomation", "createKey"},
		// the turn that asked for this one
		"ownSession": {"askOf"},
		// {id} of a route, the record's own ids, and a text that is one already
		"ids.AgentID": {"agentOf", "getSaved", "updateSaved", "removeSaved", "getAgentFile", "putAgentFile", "removeAgentFile", "askOf", "openSession", "readsAgentName", "eventGuards", "namedAgents", "sessionWhys", "readAgents", "originTold", "callerTold"},
	}
	used := map[string][]string{}
	for name, f := range pkgs["api"].Files {
		in := ""
		sight := name == "sight.go"
		ast.Inspect(f, func(n ast.Node) bool {
			at := func(why string) { t.Errorf("%s: %s", set.Position(n.Pos()), why) }
			switch n := n.(type) {
			case *ast.FuncDecl:
				in = n.Name.Name
			case *ast.ValueSpec:
				if len(n.Names) == 1 && f.Scope.Lookup(n.Names[0].Name) != nil {
					in = n.Names[0].Name
				}
			case *ast.CompositeLit:
				switch ty := word(n.Type); {
				case ty == "object" && len(n.Elts) > 0 && !sight:
					at("an object is made by its constructors, from an id (sight.go)")
				case ty == "viewed" && name != "names.go":
					at("a view is stamped by shows alone")
				}
			case *ast.AssignStmt:
				for _, x := range n.Lhs {
					if s, ok := x.(*ast.SelectorExpr); ok && slices.Contains([]string{"made", "words", "also"}, s.Sel.Name) && !sight {
						at("an object is not changed once it is made")
					}
				}
			case *ast.SelectorExpr:
				if w := word(n); slices.Contains([]string{"policy.Ask", "policy.Decide", "policy.DecideIn", "policy.Made"}, w) && !sight || strings.HasSuffix(w, "Grant.Decide") && !sight {
					at(w + " is asked through caller.Decide")
				}
			case *ast.CallExpr:
				w := word(n.Fun)
				if i := strings.LastIndex(w, "."); i >= 0 && only[w[i+1:]] != nil {
					w = w[i+1:] // a caller's
				}
				if only[w] != nil && (w != "making" && w != "ownSession" || !sight) {
					if used[w] = append(used[w], in); !slices.Contains(only[w], in) {
						at(w + " is not for " + in)
					}
				}
			}
			return true
		})
	}
	for w, fns := range only {
		for _, fn := range fns {
			if !slices.Contains(used[w], fn) {
				t.Errorf("%s uses no %s: take it off the list", fn, w)
			}
		}
	}
}

func word(x ast.Expr) string {
	switch x := x.(type) {
	case *ast.Ident:
		return x.Name
	case *ast.SelectorExpr:
		return word(x.X) + "." + x.Sel.Name
	}
	return ""
}
