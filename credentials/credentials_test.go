package credentials

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"strings"
	"testing"
)

// No code of this package removes a token file a Connect left before 0.6.11:
// AgentBus keeps it (decided 2026-12-03 with Connect's removal, and
// 2026-12-14 with the removal of the person's Remove), and no key file kept
// there before 0.7.1 either. The only removals are in secrets.go, the secret
// store, of a file of its own folder (Files.Dir), never the subscriptions'.
func TestNoTokenFileRemoved(t *testing.T) {
	fset := token.NewFileSet()
	names, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range names {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range f.Decls {
			fn, ok := d.(*ast.FuncDecl)
			if !ok {
				continue
			}
			ast.Inspect(fn, func(n ast.Node) bool {
				sel, ok := n.(*ast.SelectorExpr)
				if ok && (sel.Sel.Name == "Remove" || sel.Sel.Name == "RemoveAll") {
					if x, ok := sel.X.(*ast.Ident); ok && x.Name == "os" && !secretsAllowed[name+":"+fn.Name.Name] {
						t.Errorf("%s: %s calls os.%s", name, fn.Name.Name, sel.Sel.Name)
					}
				}
				return true
			})
		}
	}
}

// secretsAllowed are the functions of the secret store (secrets.go) that
// remove or read a file of its own folder, Files.Dir: a secret's file and a
// write's temp file. None of them takes a path of the subscriptions folder.
var secretsAllowed = map[string]bool{"secrets.go:Set": true, "secrets.go:Remove": true, "secrets.go:undo": true, "secrets.go:drop": true, "secrets.go:tidy": true, "secrets.go:temp": true, "secrets.go:read": true}

// openers are the calls that read a file's contents.
var openers = map[string]bool{"ReadFile": true, "Open": true, "OpenFile": true, "OpenRoot": true, "OpenInRoot": true}

// No code path of this package opens a file of the subscriptions folder: no
// token file (0.6.11), and no key file kept there before 0.7.1 (step 2 of the
// secret store; readKey read them). The only functions that read a file's
// contents are the secret store's, of its own folder. Before 0.6.11, read,
// ownSignin and runOwnArgs opened token files.
func TestOnlyKeyFilesAreOpened(t *testing.T) {
	fset := token.NewFileSet()
	names, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range names {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range f.Decls {
			fn, ok := d.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok {
					return true
				}
				sel, ok := call.Fun.(*ast.SelectorExpr)
				if !ok || !openers[sel.Sel.Name] {
					return true
				}
				if !secretsAllowed[name+":"+fn.Name.Name] {
					t.Errorf("%s: %s calls %s: only the secret store opens a file, of its own folder", fset.Position(call.Pos()), fn.Name.Name, sel.Sel.Name)
				}
				return true
			})
		}
	}
}
