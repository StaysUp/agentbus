package credentials

import (
	"go/ast"
	"go/parser"
	"go/token"
	"net/url"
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

// A local model endpoint's plug: it gives no credential, ever, and says why
// a turn on it cannot start while the endpoint is not set.
func TestLocalKey(t *testing.T) {
	if why := (Plug{}).Ready(Need{Access: "local"}); why == "" {
		t.Fatal("an access with no source is ready")
	}
	p := Plug{"local": LocalKey{}}
	if why := p.Ready(Need{Access: "local"}); why != LocalNotSet {
		t.Fatalf("no endpoint: %q", why)
	}
	u, err := url.Parse("http://127.0.0.1:11434/v1")
	if err != nil {
		t.Fatal(err)
	}
	p = Plug{"local": LocalKey{URL: u}}
	if why := p.Ready(Need{Access: "local"}); why != "" {
		t.Fatalf("an endpoint set is not ready: %q", why)
	}
	if _, err := p.Credential(Need{Access: "local"}); err == nil {
		t.Fatal("a keyless source gave a credential")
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

// A token file a Connect kept before 0.6.11, and agy's home beside it, stay
// as they are while keys are set and removed in the same folder.
func TestTokenFileStays(t *testing.T) {
	dir := t.TempDir()
	s := &Subscriptions{Dir: dir}
	token := filepath.Join(dir, "claude.json")
	home := filepath.Join(dir, "agy-home", ".gemini")
	if err := os.MkdirAll(home, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(token, []byte(`{"token":"FAKE-left-token-0123456789"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 11, 20, 8, 0, 0, 0, time.UTC)
	if err := os.Chtimes(token, at, at); err != nil {
		t.Fatal(err)
	}
	if err := s.SetKey("gemini", "FAKE-gemini-key-0123456789"); err != nil {
		t.Fatal(err)
	}
	if err := s.RemoveKey("gemini"); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(token); err != nil || string(b) != `{"token":"FAKE-left-token-0123456789"}` {
		t.Fatalf("the token file changed: %v", err)
	}
	if fi, err := os.Stat(token); err != nil || !fi.ModTime().Equal(at) {
		t.Fatalf("the token file was written: %v", err)
	}
	if fi, err := os.Stat(home); err != nil || !fi.IsDir() {
		t.Fatalf("agy's home went: %v", err)
	}
}

// No code of this package removes a token file a Connect left before 0.6.11:
// AgentBus keeps it (decided 2026-12-03 with Connect's removal, and
// 2026-12-14 with the removal of the person's Remove). The only removals are
// of a key's file and a write's temp file, and in secrets.go, the secret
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
					if x, ok := sel.X.(*ast.Ident); ok && x.Name == "os" && fn.Name.Name != "RemoveKey" && fn.Name.Name != "writeFile" && !secretsAllowed[name+":"+fn.Name.Name] {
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
				if fn.Name.Name != "readKey" && !secretsAllowed[name+":"+fn.Name.Name] {
					t.Errorf("%s: %s calls %s: only readKey may open a file of the subscriptions folder", fset.Position(call.Pos()), fn.Name.Name, sel.Sel.Name)
				}
				return true
			})
		}
	}
}
