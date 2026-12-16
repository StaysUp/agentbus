package credentials

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A key not set names its variable, and an access with no source is never
// ready: control has none for a plan turn since 0.6.11.
func TestReady(t *testing.T) {
	p := Plug{AccessOpenRouter: Env{Getenv: func(string) string { return "" }}}
	if why := p.Ready(Need{Access: AccessOpenRouter, KeyEnv: "AB_UNSET"}); !strings.Contains(why, "AB_UNSET") {
		t.Fatalf("key not set: %q", why)
	}
	for _, n := range []Need{{Access: "api"}, {Access: AccessSubscription, Harness: "claude"}} {
		if why := p.Ready(n); why == "" {
			t.Fatalf("%+v: an access with no source is ready", n)
		}
	}
}

func TestEnvByName(t *testing.T) {
	e := Env{Getenv: func(k string) string {
		if k == "AB_KEY" {
			return "fake-key"
		}
		return ""
	}}
	p := Plug{AccessOpenRouter: e}
	if v, err := p.Credential(Need{Access: AccessOpenRouter, KeyEnv: "AB_KEY"}); err != nil || v.Token != "fake-key" {
		t.Fatalf("%q %v", v, err)
	}
	for _, name := range []string{"", "AB_UNSET", "1X", "A-B"} {
		if _, err := p.Credential(Need{Access: AccessOpenRouter, KeyEnv: name}); err == nil {
			t.Fatalf("%q gave a key", name)
		}
	}
	// Control adds no credential for a plan turn since 0.6.11: the turn
	// uses its tool's own login on its machine.
	if _, err := p.Credential(Need{Access: AccessSubscription, Harness: "claude"}); err == nil {
		t.Fatal("no source, a credential")
	}
}

// A token file a Connect left before 0.6.11 is listed by its harness and its
// time, read from the folder: never opened, and never removed (keep data).
// A file no one may read (mode 000) is listed all the same. A name that is
// not a harness's is refused.
func TestLeftTokenFileNeverOpened(t *testing.T) {
	dir := t.TempDir()
	s := &Subscriptions{Dir: dir}
	if _, ok := s.Left("claude", ""); ok {
		t.Fatal("no file, yet one is left")
	}
	at := time.Date(2026, 11, 20, 8, 0, 0, 0, time.UTC)
	p := filepath.Join(dir, "claude.json")
	if err := os.WriteFile(p, []byte(`{"token":"FAKE-left-token-0123456789"}`), 0o000); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(p, at, at); err != nil {
		t.Fatal(err)
	}
	l, ok := s.Left("claude", "")
	if !ok || l.Harness != "claude" || !l.At.Equal(at) {
		t.Fatalf("left %+v %v, want claude at %v", l, ok, at)
	}
	if _, ok := s.Left("../x", ""); ok {
		t.Fatal("a path as a harness name was listed")
	}
	if _, ok := s.Left("claude", "../x"); ok {
		t.Fatal("a path as a kept home was listed")
	}
}

// RemoveStoredToken removes the token file and the home kept beside it, and only
// them: a key beside them stays, a link is removed as a link with its target
// kept, a folder where the token file should be is left, and nothing left is
// not an error.
func TestRemoveStoredToken(t *testing.T) {
	dir := t.TempDir()
	s := &Subscriptions{Dir: dir}
	if err := s.RemoveStoredToken("agy", "agy-home"); err != nil {
		t.Fatalf("nothing left: %v", err)
	}
	home := filepath.Join(dir, "agy-home", ".gemini")
	if err := os.MkdirAll(home, 0o700); err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir()
	keep := filepath.Join(outside, "keep")
	if err := os.WriteFile(keep, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(home, "link")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "agy.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := s.SetKey("gemini", "FAKE-gemini-key-0123456789"); err != nil {
		t.Fatal(err)
	}
	if _, ok := s.Left("agy", "agy-home"); !ok {
		t.Fatal("left not listed")
	}
	if err := s.RemoveStoredToken("agy", "agy-home"); err != nil {
		t.Fatal(err)
	}
	if _, ok := s.Left("agy", "agy-home"); ok {
		t.Fatal("still left after Remove")
	}
	if _, err := os.Stat(keep); err != nil {
		t.Fatalf("a file a link in the home pointed to went: %v", err)
	}
	if st, _ := s.KeyStatus("gemini"); !st.Set {
		t.Fatal("the key beside the token went")
	}
	// Only a kept home was there: it is listed, by its own time, and goes.
	if err := os.Mkdir(filepath.Join(dir, "agy-home"), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, ok := s.Left("agy", "agy-home"); !ok {
		t.Fatal("a kept home alone was not listed")
	}
	if err := s.RemoveStoredToken("agy", "agy-home"); err != nil {
		t.Fatal(err)
	}
	// A folder named as the token file is not a token: left in place,
	// empty or not, and the home beside it still goes.
	if err := os.MkdirAll(filepath.Join(dir, "claude.json", "x"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "agy.json"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "agy-home"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := s.RemoveStoredToken("claude", ""); err != nil {
		t.Fatalf("a folder in the token file's place: %v", err)
	}
	if err := s.RemoveStoredToken("agy", "agy-home"); err != nil {
		t.Fatalf("an empty folder in the token file's place: %v", err)
	}
	for _, p := range []string{filepath.Join("claude.json", "x"), "agy.json"} {
		if fi, err := os.Lstat(filepath.Join(dir, p)); err != nil || !fi.IsDir() {
			t.Fatalf("the folder %s in the token's place went: %v", p, err)
		}
	}
	if _, err := os.Lstat(filepath.Join(dir, "agy-home")); !os.IsNotExist(err) {
		t.Fatalf("the home beside a folder in the token's place stayed: %v", err)
	}
	if err := s.RemoveStoredToken("../x", ""); err == nil {
		t.Fatal("a path as a harness name was taken")
	}
}

// No code of this package removes a token file a Connect left, but
// RemoveStoredToken, which only the person's Remove calls (api's
// TestStoredTokenRemovedOnlyByThePerson): AgentBus keeps it for the person
// (his call, 2026-12-03, with Connect's removal). The other removals are of a
// key's file and a write's temp file.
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
					if x, ok := sel.X.(*ast.Ident); ok && x.Name == "os" && fn.Name.Name != "RemoveKey" && fn.Name.Name != "writeFile" && fn.Name.Name != "RemoveStoredToken" {
						t.Errorf("%s: %s calls os.%s", name, fn.Name.Name, sel.Sel.Name)
					}
				}
				return true
			})
		}
	}
}

// openers are the calls that read a file's contents.
var openers = map[string]bool{"ReadFile": true, "Open": true, "OpenFile": true, "OpenRoot": true, "OpenInRoot": true}

// No code path of this package opens a stored token file (0.6.11): the only
// function that reads a file's contents is readKey, and it reads only a
// key's file (KeyFile), whose name no token file has. Before the switch,
// read, ownSignin and runOwnArgs opened token files.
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
				if fn.Name.Name != "readKey" {
					t.Errorf("%s: %s calls %s: only readKey may open a file of the subscriptions folder", fset.Position(call.Pos()), fn.Name.Name, sel.Sel.Name)
				}
				return true
			})
		}
	}
}
