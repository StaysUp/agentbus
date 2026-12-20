package credentials

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// shown are the exported functions of this package that return a string,
// bytes, a Value, or a type that holds one, and why none of them is a stored
// secret's value. A new one must be placed here, with its reason, or the
// shape test fails.
var shown = map[string]string{
	"Missing.Error":         "fixed words that never quote a value",
	"Plug.Ready":            "fixed words, as Missing",
	"Env.Ready":             "fixed words, as Missing",
	"KeyFirst.Ready":        "fixed words, as Missing",
	"APIKeys.Ready":         "fixed words, as Missing",
	"ProviderKey.Ready":     "fixed words, as Missing",
	"Subscriptions.KeyFile": "a file's path",
	"CleanKey":              "the caller's own input, cleaned; nothing stored",
	"NewValue":              "made from the caller's own input: the one way in",
	"Name.String":           "the secret's name",
	"Value.String":          "Hidden, never the value",
	"Value.GoString":        "Hidden, never the value",
	"Value.MarshalJSON":     "Hidden, never the value",
	"Value.MarshalText":     "Hidden, never the value",
	"Files.Set":             "a Status: name, time, who, source and version",
	"Files.Status":          "a Status: name, time, who, source and version",
	"Files.List":            "Statuses: name, time, who, source and version",
}

// stepTwo are today's read-backs of a stored key, which step 2 of the
// secret store's design removes with the model keys' move behind Use
// (Plug, KeyFirst, APIKeys, ProviderKey, Subscriptions.Key and key_env go).
// They are the known exceptions until then. Step 2 empties this list; an
// entry no function needs fails the test.
var stepTwo = map[string]string{
	"Subscriptions.Key":      "the key's value, for control's model-list call",
	"Plug.Credential":        "Cred.Token, for the relay's swap",
	"Env.Credential":         "Cred.Token, read from key_env",
	"KeyFirst.Credential":    "Cred.Token, for the relay's swap",
	"APIKeys.Credential":     "Cred.Token, for the relay's swap",
	"ProviderKey.Credential": "Cred.Token, for the relay's swap",
}

// No exported function or method of this package hands out a stored
// secret: whatever returns a string, bytes, a Value, or a type that holds
// one is placed in shown with why it is no secret's value, or is one of
// stepTwo's known read-backs. Subscriptions.Key, a read-back, is the reason
// stepTwo exists.
func TestNoExportedReadBack(t *testing.T) {
	fset := token.NewFileSet()
	names, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	types := map[string]ast.Expr{}
	var funcs []*ast.FuncDecl
	for _, n := range names {
		if strings.HasSuffix(n, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, n, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range f.Decls {
			switch d := d.(type) {
			case *ast.FuncDecl:
				funcs = append(funcs, d)
			case *ast.GenDecl:
				for _, s := range d.Specs {
					if ts, ok := s.(*ast.TypeSpec); ok {
						types[ts.Name.Name] = ts.Type
					}
				}
			}
		}
	}
	var leaks func(e ast.Expr, seen map[string]bool) bool
	leaks = func(e ast.Expr, seen map[string]bool) bool {
		switch e := e.(type) {
		case *ast.Ident:
			if e.Name == "string" || e.Name == "Value" {
				return true
			}
			def, ok := types[e.Name]
			if !ok || seen[e.Name] {
				return false
			}
			seen[e.Name] = true
			return leaks(def, seen)
		case *ast.SelectorExpr:
			x, _ := e.X.(*ast.Ident)
			return x != nil && ((x.Name == "json" && e.Sel.Name == "RawMessage") || (x.Name == "http" && e.Sel.Name == "Header"))
		case *ast.StarExpr:
			return leaks(e.X, seen)
		case *ast.ArrayType:
			if id, ok := e.Elt.(*ast.Ident); ok && id.Name == "byte" {
				return true
			}
			return leaks(e.Elt, seen)
		case *ast.MapType:
			return leaks(e.Key, seen) || leaks(e.Value, seen)
		case *ast.StructType:
			for _, f := range e.Fields.List {
				exported := len(f.Names) == 0 // embedded
				for _, n := range f.Names {
					exported = exported || n.IsExported()
				}
				if exported && leaks(f.Type, seen) {
					return true
				}
			}
		}
		return false
	}
	found := map[string]bool{}
	for _, fn := range funcs {
		if !fn.Name.IsExported() || fn.Type.Results == nil {
			continue
		}
		key := fn.Name.Name
		if fn.Recv != nil && len(fn.Recv.List) == 1 {
			r := fn.Recv.List[0].Type
			if s, ok := r.(*ast.StarExpr); ok {
				r = s.X
			}
			if id, ok := r.(*ast.Ident); ok {
				key = id.Name + "." + key
			}
		}
		for _, res := range fn.Type.Results.List {
			if leaks(res.Type, map[string]bool{}) {
				found[key] = true
			}
		}
	}
	var keys []string
	for k := range found {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if shown[k] == "" && stepTwo[k] == "" {
			t.Errorf("%s returns a string, bytes or a Value, or a type holding one: a secret store has no read; if it is no secret's value, place it in shown with why", k)
		}
	}
	for _, list := range []map[string]string{shown, stepTwo} {
		for k := range list {
			if !found[k] {
				t.Errorf("%s is placed, but no exported function by that name returns a string, bytes or a Value: take it out", k)
			}
		}
	}
}
