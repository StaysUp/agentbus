package main

import (
	"errors"
	"go/ast"
	gobuild "go/build"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/staysup/agentbus/credentials"
	"github.com/staysup/agentbus/harness"
)

const module = "github.com/staysup/agentbus"

// The package rule of one program: control and each machine's runner in one
// codebase. Control
// (api, jobs, queue, agents, store, the gateway, replay, settings) keeps the
// record, the queue, the settings and the saved agents, and never touches a
// person's folder: it knows a folder by its reference only. The folder side
// (folders, connector) reads and writes the person's folders. The runner
// side (runner, run, isolation) works in copies, and never imports the
// folder side: each machine's runner reaches it through interfaces the
// command wires (plans/IDENTITIES.md and plans/ARCHITECTURE.md in the
// notes).
//
// Within that: harness, what differs per harness, and
// settings, the person's settings, are at the bottom and use nothing of the
// module; the gateway and the record know
// nothing about jobs; run, which starts one turn, knows nothing about queues
// or saved agents; agents, the saved agents, may use run and nothing of the
// queue side; isolation, the session's copies, may use workspace and
// nothing of the turn or queue side; the queue may use run and workspace,
// never the reverse. folders, a machine's folders by path, uses nothing
// of the module, and the control side (api, jobs, queue, agents, store, the
// gateway, replay, settings) never uses it: control knows a folder by its
// reference only (plans/IDENTITIES.md in the notes).
// Checked over every import, direct or not.
func TestPackageLayers(t *testing.T) {
	t.Parallel()
	jobSide := []string{"queue", "jobs", "runner"}
	controlSide := controlPackages
	for _, c := range []struct {
		pkgs      []string // these packages, and every subpackage
		mayNotUse []string
	}{
		{[]string{"harness"}, append([]string{"run", "agents", "workspace", "isolation", "api", "gateway", "adapter", "event",
			"cost", "replay", "store", "body", "logfile", "settings", "cmd"}, jobSide...)},
		{[]string{"settings"}, append([]string{"harness", "run", "agents", "workspace", "isolation", "api", "gateway", "adapter", "event",
			"cost", "replay", "store", "body", "logfile", "cmd"}, jobSide...)},
		{[]string{"gateway", "adapter", "event", "cost", "replay", "store", "body", "logfile"},
			append([]string{"run", "agents", "workspace", "isolation", "api"}, jobSide...)},
		{[]string{"run"}, append([]string{"agents", "workspace", "isolation", "api"}, jobSide...)},
		{[]string{"agents"}, append([]string{"workspace", "isolation", "api"}, jobSide...)},
		// packages, the package record and its one check, may use agents
		// for the agent kind's check, and nothing of the queue side, the
		// API or a folder.
		{[]string{"packages"}, append([]string{"workspace", "isolation", "api", "folders", "connector"}, jobSide...)},
		{[]string{"workspace"}, append([]string{"run", "agents", "isolation", "api"}, jobSide...)},
		{[]string{"isolation"}, append([]string{"run", "agents", "api", "gateway", "adapter", "event", "cost", "replay",
			"store", "body", "logfile", "harness", "settings"}, jobSide...)},
		{[]string{"queue"}, []string{"jobs", "runner", "api"}},
		{[]string{"jobs"}, []string{"runner", "api"}},
		{[]string{"runner"}, []string{"api"}},
		{[]string{"folders"}, append([]string{"harness", "run", "agents", "workspace", "isolation", "api", "gateway", "adapter", "event",
			"cost", "replay", "store", "body", "logfile", "settings", "cmd"}, jobSide...)},
		{controlSide, []string{"folders", "connector", "isolation", "runner"}},
		// The folder side uses the queue's types for its answers (and
		// through them harness), and nothing of the runner side or of the
		// record.
		{[]string{"connector"}, []string{"run", "agents", "isolation", "api", "gateway", "adapter", "event",
			"cost", "replay", "store", "body", "logfile", "settings", "cmd", "jobs", "runner"}},
		{[]string{"isolation", "run"}, []string{"folders", "connector"}},
		{[]string{"runner"}, []string{"connector"}},
		// applied, a workspace's applied state and its fold, uses nothing of
		// the module: the record folds it, the queue holds it, and the folder
		// side, which uses the queue's types, must not reach the record.
		{[]string{"applied"}, append([]string{"harness", "run", "agents", "workspace", "isolation", "api", "gateway", "adapter", "event",
			"cost", "replay", "store", "body", "logfile", "settings", "cmd", "folders", "connector", "blobs", "credentials", "ids"}, jobSide...)},
		// credentials, where control's gateway gets a credential, uses
		// nothing of the module.
		{[]string{"credentials"}, append([]string{"harness", "run", "agents", "workspace", "isolation", "api", "gateway", "adapter", "event",
			"cost", "replay", "store", "body", "logfile", "settings", "cmd", "folders", "connector", "blobs"}, jobSide...)},
		// models, the lists of models control reads, uses nothing of the
		// module.
		{[]string{"models"}, append([]string{"harness", "run", "agents", "workspace", "isolation", "api", "gateway", "adapter", "event",
			"cost", "replay", "store", "body", "logfile", "settings", "cmd", "folders", "connector", "blobs", "credentials"}, jobSide...)},
		// netjail, which closes an agent off from the network, uses
		// nothing of the module.
		{[]string{"netjail"}, append([]string{"harness", "run", "agents", "workspace", "isolation", "api", "gateway", "adapter", "event",
			"cost", "replay", "store", "body", "logfile", "settings", "cmd", "folders", "connector", "blobs", "credentials"}, jobSide...)},
		// homefiles, which copies the policy's home_files into a session's
		// home, uses nothing of the module.
		{[]string{"homefiles"}, append([]string{"harness", "run", "agents", "workspace", "isolation", "api", "gateway", "adapter", "event",
			"cost", "replay", "store", "body", "logfile", "settings", "cmd", "folders", "connector", "blobs", "credentials", "netjail"}, jobSide...)},
		{[]string{"blobs"}, append([]string{"harness", "run", "agents", "workspace", "isolation", "api", "gateway", "adapter", "event",
			"cost", "replay", "store", "body", "logfile", "settings", "cmd", "folders", "connector"}, jobSide...)},
		// wall, the wall around a turn's processes, uses nothing of the
		// module but proctag (a turn's tag passes the wall), and only the
		// runner side uses it: control knows a wall by its level and the
		// runner's report, never builds one.
		{[]string{"wall"}, append([]string{"harness", "run", "agents", "workspace", "isolation", "api", "gateway", "adapter", "event",
			"cost", "replay", "store", "body", "logfile", "settings", "cmd", "folders", "connector", "blobs", "credentials", "netjail",
			"homefiles", "applied", "models", "ids"}, jobSide...)},
		{controlSide, []string{"wall"}},
		// testwait, the one way a test waits, proctest, how a test reads a
		// process's state, racetest, the race setting of a test's
		// children, and testchild, the stacks of a test's children, use
		// nothing of the module, so every package's tests may use them.
		{[]string{"testwait", "proctest", "racetest", "testchild"}, append([]string{"harness", "run", "agents", "workspace", "isolation", "api", "gateway", "adapter", "event",
			"cost", "replay", "store", "body", "logfile", "settings", "cmd", "folders", "connector", "blobs", "credentials", "netjail",
			"homefiles", "applied", "models", "ids", "wall", "machine", "toolreg", "tools", "redact"}, jobSide...)},
		// proctag, a turn's tag on its processes, uses nothing of the
		// module, so every package may use it.
		{[]string{"proctag"}, append([]string{"harness", "run", "agents", "workspace", "isolation", "api", "gateway", "adapter", "event",
			"cost", "replay", "store", "body", "logfile", "settings", "cmd", "folders", "connector", "blobs", "credentials", "netjail",
			"homefiles", "applied", "models", "ids", "wall", "machine", "toolreg", "tools", "redact", "testwait", "proctest", "racetest", "testchild"}, jobSide...)},
		// brand, the brand kit's icons, uses nothing of the module, so
		// every package may use it.
		{[]string{"brand"}, append([]string{"harness", "run", "agents", "workspace", "isolation", "api", "gateway", "adapter", "event",
			"cost", "replay", "store", "body", "logfile", "settings", "cmd", "folders", "connector", "blobs", "credentials", "netjail",
			"homefiles", "applied", "models", "ids", "wall", "machine", "toolreg", "tools", "redact", "cockpit"}, jobSide...)},
		// redact, the one redactor of secrets in text, uses nothing of the
		// module, so every package may use it.
		{[]string{"redact"}, append([]string{"harness", "run", "agents", "workspace", "isolation", "api", "gateway", "adapter", "event",
			"cost", "replay", "store", "body", "logfile", "settings", "cmd", "folders", "connector", "blobs", "credentials", "netjail",
			"homefiles", "applied", "models", "ids", "wall", "machine", "toolreg", "tools"}, jobSide...)},
	} {
		for _, top := range c.pkgs {
			pkgs := packagesUnder(t, top)
			if len(pkgs) == 0 {
				t.Fatalf("no package %s: the rule would check nothing", top)
			}
			for _, pkg := range pkgs {
				for _, dep := range deps(t, pkg) {
					for _, bad := range c.mayNotUse {
						if dep == module+"/"+bad || strings.HasPrefix(dep, module+"/"+bad+"/") {
							t.Errorf("%s uses %s", strings.TrimPrefix(pkg, module+"/"), strings.TrimPrefix(dep, module+"/"))
						}
					}
				}
			}
		}
	}
}

// controlPackages are the control side: they never touch a person's folder.
var controlPackages = []string{"api", "jobs", "queue", "agents", "packages", "store", "gateway", "replay", "settings", "credentials", "models"}

// The calls that touch files or start programs. A control package makes
// none of them, but where an entry of controlAllowed names it: its own data
// folder's files (the record, the saved agents, the settings). The list only
// shrinks: an entry no call needs any more fails the test, so it is removed.
var touchCalls = map[string][]string{
	"os": {"Stat", "Lstat", "Open", "OpenFile", "ReadDir", "ReadFile", "OpenRoot", "OpenInRoot", "Readlink", "Remove", "RemoveAll",
		"Mkdir", "MkdirAll", "MkdirTemp", "WriteFile", "Rename", "Chmod", "Chtimes", "Chown", "Lchown", "Symlink", "Link",
		"Create", "CreateTemp", "Truncate", "StartProcess", "DirFS", "CopyFS"},
	"path/filepath": {"EvalSymlinks", "Walk", "WalkDir", "Glob"},
	"os/exec":       {"Command", "CommandContext", "LookPath"},
	"syscall":       {"Exec", "ForkExec", "Open", "Stat", "Lstat"},
	// The same calls through x/sys, which a package may use in place of
	// syscall (the login's terminal opens /dev/ptmx that way).
	"golang.org/x/sys/unix": {"Exec", "Open", "Openat", "Stat", "Lstat", "Unlink", "Rmdir", "Mkdir", "Rename", "Renameat", "Clonefile", "Clonefileat"},
}

// controlAllowed are "file function package.call" in control packages that
// may touch files: each reads or writes the control plane's own data
// folder, never a person's.
var controlAllowed = []string{
	// The subscriptions folder: the keys set in Settings, written whole,
	// read and removed. The token files a Connect kept there before 0.6.11
	// are never opened, listed or removed.
	"credentials/subscriptions.go Subscriptions.writeFile os.CreateTemp",
	"credentials/subscriptions.go Subscriptions.writeFile os.MkdirAll",
	"credentials/subscriptions.go Subscriptions.writeFile os.Remove",
	"credentials/subscriptions.go Subscriptions.writeFile os.Rename",
	"credentials/keys.go Subscriptions.RemoveKey os.Remove",
	"credentials/keys.go Subscriptions.readKey os.ReadFile",
	// Control's secret store: one file per secret in the secrets folder of
	// its data folder (credentials.Files).
	"credentials/secrets.go Files.read os.Lstat",
	"credentials/secrets.go Files.read os.ReadFile",
	"credentials/secrets.go Files.List os.ReadDir",
	"credentials/secrets.go Files.Set os.Remove",
	"credentials/secrets.go Files.Set os.Rename",
	"credentials/secrets.go Files.linkAside os.Link",
	"credentials/secrets.go Files.moveAside os.Rename",
	"credentials/secrets.go Files.undo os.Rename",
	"credentials/secrets.go Files.undo os.Remove",
	"credentials/secrets.go Files.drop os.Remove",
	"credentials/secrets.go Files.Remove os.Rename",
	"credentials/secrets.go Files.tidy os.ReadDir",
	"credentials/secrets.go Files.tidy os.Remove",
	"credentials/secrets.go Files.temp os.MkdirAll",
	"credentials/secrets.go Files.temp os.Chmod",
	"credentials/secrets.go Files.temp os.CreateTemp",
	"credentials/secrets.go Files.temp os.Remove",
	"settings/files.go Files.write filepath.EvalSymlinks",
	"settings/files.go Files.write os.CreateTemp",
	"settings/files.go Files.write os.Remove",
	"settings/files.go Files.write os.Rename",
	"settings/files.go Files.write os.Stat",
	"settings/files.go isDir os.Stat",
	"settings/files.go makeStarter os.OpenFile",
	"settings/files.go readFile os.Lstat",
	"settings/files.go readFile os.ReadFile",
	"store/store.go Open os.OpenFile",
	// The record's size: its file and write-ahead log.
	"store/size.go Store.Size os.Stat",
}

// Control never touches a person's folder: no control package calls a
// function that reads or writes files or starts a program, but those its
// own data folder needs (controlAllowed). An import rule cannot see an
// os.Stat on a folder; this reads every call.
// Only tests use racetest: no product package imports it, directly or
// through another, and no product file names GORACE, so the race setting a
// test gives its children never reaches a real agent's environment.
// walltest, which only tests import, starts a test binary with it.
func TestOnlyTestsUseRacetest(t *testing.T) {
	t.Parallel()
	const racetest = module + "/racetest"
	for _, pkg := range packagesUnder(t, ".") {
		if pkg == racetest || pkg == module+"/wall/walltest" {
			continue
		}
		if slices.Contains(deps(t, pkg), racetest) {
			t.Errorf("%s uses racetest, which is for tests only", pkg)
		}
		dir := filepath.Join(root(t), filepath.FromSlash(strings.TrimPrefix(strings.TrimPrefix(pkg, module), "/")))
		bp, err := gobuild.ImportDir(dir, 0)
		if err != nil {
			t.Fatalf("%s: %v", pkg, err)
		}
		for _, name := range slices.Concat(bp.GoFiles, bp.CgoFiles, bp.IgnoredGoFiles) {
			if strings.HasSuffix(name, "_test.go") {
				continue
			}
			b, err := os.ReadFile(filepath.Join(dir, name))
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(string(b), "GORACE") {
				t.Errorf("%s/%s names GORACE: only tests set it, through racetest", pkg, name)
			}
		}
	}
}

func TestControlTouchesNoFolder(t *testing.T) {
	t.Parallel()
	seen := map[string]bool{}
	allowed := map[string]bool{}
	for _, a := range controlAllowed {
		allowed[a] = true
	}
	for _, top := range controlPackages {
		for _, pkg := range packagesUnder(t, top) {
			for _, call := range touches(t, pkg) {
				seen[call] = true
				if !allowed[call] {
					t.Errorf("%s: a control package touches files or starts a program; the folder side does that, or add it to controlAllowed if it is the data folder's own", call)
				}
			}
		}
	}
	for _, a := range controlAllowed {
		if !seen[a] {
			t.Errorf("controlAllowed lists %s, which no call needs any more: remove it", a)
		}
	}
}

// The check itself must see a call: the folder side makes many.
func TestControlTouchesSeesCalls(t *testing.T) {
	t.Parallel()
	calls := touches(t, module+"/connector")
	found := false
	for _, c := range calls {
		if strings.HasSuffix(c, " os.OpenRoot") {
			found = true
		}
	}
	if !found {
		t.Fatalf("the connector's calls %v lack os.OpenRoot", calls)
	}
}

// touches are the calls of touchCalls in pkg's files, tests left out, as
// "file function package.call" with the file from the module's folder.
func touches(t *testing.T, pkg string) []string {
	t.Helper()
	dir := filepath.Join(root(t), filepath.FromSlash(strings.TrimPrefix(strings.TrimPrefix(pkg, module), "/")))
	// The files of every system a release is built for, whichever this
	// machine is, so an entry of controlAllowed in a _linux file holds on
	// a Mac too.
	var names []string
	got := map[string]bool{}
	for _, goos := range []string{"linux", "darwin"} {
		ctx := gobuild.Default
		ctx.GOOS = goos
		bp, err := ctx.ImportDir(dir, 0)
		if err != nil {
			t.Fatalf("%s: %v", pkg, err)
		}
		for _, name := range append(append([]string{}, bp.GoFiles...), bp.CgoFiles...) {
			if !got[name] {
				got[name] = true
				names = append(names, name)
			}
		}
	}
	var out []string
	for _, name := range names {
		fs := token.NewFileSet()
		f, err := parser.ParseFile(fs, filepath.Join(dir, name), nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		local := map[string]string{} // the name a file gives an import, to its path
		for _, im := range f.Imports {
			p := strings.Trim(im.Path.Value, `"`)
			n := path.Base(p)
			if im.Name != nil {
				n = im.Name.Name
			}
			local[n] = p
		}
		rel, _ := filepath.Rel(root(t), filepath.Join(dir, name))
		rel = filepath.ToSlash(rel)
		for _, d := range f.Decls {
			fn := "init"
			if fd, ok := d.(*ast.FuncDecl); ok {
				fn = fd.Name.Name
				if fd.Recv != nil && len(fd.Recv.List) > 0 {
					rt := fd.Recv.List[0].Type
					if st, ok := rt.(*ast.StarExpr); ok {
						rt = st.X
					}
					if id, ok := rt.(*ast.Ident); ok {
						fn = id.Name + "." + fn
					}
				}
			}
			ast.Inspect(d, func(n ast.Node) bool {
				sel, ok := n.(*ast.SelectorExpr)
				if !ok {
					return true
				}
				id, ok := sel.X.(*ast.Ident)
				if !ok {
					return true
				}
				p, ok := local[id.Name]
				if !ok {
					return true
				}
				for _, c := range touchCalls[p] {
					if sel.Sel.Name == c {
						out = append(out, rel+" "+fn+" "+path.Base(p)+"."+c)
					}
				}
				return true
			})
		}
	}
	return out
}

// The test itself must see a breach: run importing queue would be one.
func TestPackageLayersSeesTheGraph(t *testing.T) {
	t.Parallel()
	got := deps(t, module+"/runner")
	for _, want := range []string{module + "/run", module + "/queue", module + "/store"} {
		if i := sort.SearchStrings(got, want); i == len(got) || got[i] != want {
			t.Fatalf("runner's imports %v lack %s", got, want)
		}
	}
}

// root is the module's folder: a test runs in its package's folder,
// cmd/agentbus.
func root(t *testing.T) string {
	t.Helper()
	dir, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

// packagesUnder lists the module's packages at dir and at every depth below
// it. Folders Go's own tools skip (_ or . first, and testdata) are skipped.
func packagesUnder(t *testing.T, dir string) []string {
	t.Helper()
	var out []string
	top := filepath.Join(root(t), dir)
	err := filepath.WalkDir(top, func(path string, d fs.DirEntry, err error) error {
		if err != nil || !d.IsDir() {
			return err
		}
		if name := d.Name(); path != top && (strings.HasPrefix(name, "_") || strings.HasPrefix(name, ".") || name == "testdata") {
			return filepath.SkipDir
		}
		if matches, _ := filepath.Glob(filepath.Join(path, "*.go")); len(matches) > 0 {
			rel, _ := filepath.Rel(root(t), path)
			out = append(out, module+"/"+filepath.ToSlash(rel))
		}
		return nil
	})
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}
	return out
}

// deps lists every package of the module that pkg imports, directly or not,
// sorted. Test files do not count.
func deps(t *testing.T, pkg string) []string {
	t.Helper()
	seen := map[string]bool{}
	var walk func(string)
	walk = func(p string) {
		dir := filepath.Join(root(t), filepath.FromSlash(strings.TrimPrefix(strings.TrimPrefix(p, module), "/")))
		bp, err := gobuild.ImportDir(dir, 0)
		if err != nil {
			t.Fatalf("%s: %v", p, err)
		}
		for _, imp := range bp.Imports {
			if (imp == module || strings.HasPrefix(imp, module+"/")) && !seen[imp] {
				seen[imp] = true
				walk(imp)
			}
		}
	}
	walk(pkg)
	out := make([]string, 0, len(seen))
	for p := range seen {
		out = append(out, p)
	}
	sort.Strings(out)
	return out
}

// No turn may edit the OpenRouter key set in Settings, as no turn may edit
// a subscription's sign-in: both are in the paths every turn is denied.
func TestSubscriptionsProtectedHoldsTheKey(t *testing.T) {
	t.Parallel()
	subs := subscriptionStore(t.TempDir())
	got := subscriptionsProtected(subs)
	for _, name := range credentials.KeyNames {
		key, err := subs.KeyFile(name)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Contains(got, key) {
			t.Errorf("%s's key is not protected: %v", name, got)
		}
	}
	if !slices.Contains(got, filepath.Join(subs.Dir, "claude.json")) {
		t.Fatalf("protected: %v", got)
	}
	// Every harness's access api names a key that can be set.
	for _, h := range harness.All() {
		if k := h.Info().APIKey; k != nil && !slices.Contains(credentials.KeyNames, k.Name) {
			t.Errorf("%s names key %s, which cannot be set", h.Info().Name, k.Name)
		}
	}
}

// dbOpens are the calls that open a service's database, by package: queue
// (jobs.db), store (the record, events.db) and settings (settings.db). Each
// one writes as it opens (its schema, its owner, its default rows), so an
// open is a write, whatever the test then does with it. database/sql's Open
// is one too, unless its address asks for a read-only connection.
var dbOpens = map[string][]string{
	"queue":    {"Open"},
	"store":    {"Open"},
	"settings": {"Open", "OpenDB"},
	"sql":      {"Open"},
}

// serviceStarts are the test helpers that start a service, in this process
// or another: from one of them on, a database of the test's may be a
// running service's.
var serviceStarts = []string{"startProc", "startUp", "spawn", "spawnCmd", "startServer", "startServerEnv",
	"startServerUpstream", "runService", "runServiceWith", "startT", "startService", "addRunner",
	"startNoSecrets", "newUnrecordedCopy", "restart", "startersService"}

// serviceEnds are the method names after which a test's service has
// ended: a service's or a test process's stop, a runner's kill. A receive
// from a .done channel ends one too.
var serviceEnds = []string{"stop", "kill"}

// TestNoTestWritesARunningServicesDatabase holds every test file of this
// package to one rule: a test never writes the database of a service that
// is running. A second writer of jobs.db can be refused at once by SQLite
// (SQLITE_BUSY_SNAPSHOT, past busy_timeout: 3dd2155), and its write lands
// between two of the service's own, which the service never planned for
// (TestXProcNoteLife's notes, flaky through 12-08). A test goes through the
// API, opens the database while its service is stopped (in a whileStopped
// callback, or after the service's stop), opens it before any service
// starts, or reads it read-only.
func TestNoTestWritesARunningServicesDatabase(t *testing.T) {
	t.Parallel()
	files, err := filepath.Glob("*_test.go")
	if err != nil {
		t.Fatal(err)
	}
	var found []string
	for _, name := range files {
		fset := token.NewFileSet()
		f, err := parser.ParseFile(fset, name, nil, parser.SkipObjectResolution)
		if err != nil {
			t.Fatal(err)
		}
		found = append(found, runningDBWrites(fset, f)...)
	}
	sort.Strings(found)
	for _, w := range found {
		t.Errorf("%s: opens a database while a service the test started may run: go through the API, open it in whileStopped or after the service's stop, or read it read-only (mode=ro)", w)
	}
}

// runningDBWrites lists, as "file:line: pkg.Call", each dbOpens call in f
// that is not read-only, not inside a whileStopped callback, and comes
// after a serviceStarts call with no service end since, in the functions
// that hold it (the innermost and those around it, in source order).
func runningDBWrites(fset *token.FileSet, f *ast.File) []string {
	names := map[string]string{} // the name each package is imported under
	for _, im := range f.Imports {
		p := strings.Trim(im.Path.Value, `"`)
		base := path.Base(p)
		if p == "database/sql" {
			base = "sql"
		} else if !strings.HasPrefix(p, module+"/") {
			continue
		}
		if _, ok := dbOpens[base]; !ok {
			continue
		}
		name := base
		if im.Name != nil {
			name = im.Name.Name
		}
		names[name] = base
	}
	var out []string
	// marks are the starts (true) and ends (false) of services seen so far
	// in the functions that hold the node being read, in source order. A
	// function's own marks go when it is left.
	type mark struct {
		pos   token.Pos
		start bool
	}
	var marks []mark
	var walk func(n ast.Node, safe bool)
	walk = func(n ast.Node, safe bool) {
		ast.Inspect(n, func(m ast.Node) bool {
			switch m := m.(type) {
			case *ast.FuncDecl:
				if m.Body != nil {
					keep := len(marks)
					walk(m.Body, false)
					marks = marks[:keep]
				}
				return false
			case *ast.FuncLit:
				keep := len(marks)
				walk(m.Body, safe)
				marks = marks[:keep]
				return false
			case *ast.DeferStmt:
				// A deferred stop runs only when the function returns, so
				// it ends nothing at the line it is written on. Its
				// arguments and receiver are evaluated there, so they are
				// read; a deferred func literal's marks go when it is left.
				for _, a := range m.Call.Args {
					walk(a, safe)
				}
				walk(m.Call.Fun, safe)
				return false
			case *ast.UnaryExpr:
				if sel, ok := m.X.(*ast.SelectorExpr); ok && m.Op == token.ARROW && sel.Sel.Name == "done" {
					marks = append(marks, mark{m.Pos(), false})
				}
			case *ast.CallExpr:
				fun := ""
				switch f := m.Fun.(type) {
				case *ast.Ident:
					fun = f.Name
				case *ast.SelectorExpr:
					fun = f.Sel.Name
				}
				if fun == "whileStopped" {
					for _, a := range m.Args {
						if lit, ok := a.(*ast.FuncLit); ok {
							keep := len(marks)
							walk(lit.Body, true)
							marks = marks[:keep]
						} else {
							walk(a, safe)
						}
					}
					return false
				}
				// The arguments first: a start's own arguments run before it.
				for _, a := range m.Args {
					walk(a, safe)
				}
				switch {
				case slices.Contains(serviceStarts, fun):
					marks = append(marks, mark{m.Pos(), true})
				case slices.Contains(serviceEnds, fun):
					marks = append(marks, mark{m.Pos(), false})
				case isDBOpen(m, names) && !safe && !readOnly(m) && len(marks) > 0 && marks[len(marks)-1].start:
					sel := m.Fun.(*ast.SelectorExpr)
					p := fset.Position(m.Pos())
					out = append(out, p.Filename+":"+strconv.Itoa(p.Line)+": "+sel.X.(*ast.Ident).Name+"."+sel.Sel.Name)
				}
				walk(m.Fun, safe)
				return false
			}
			return true
		})
	}
	walk(f, false)
	return out
}

func isDBOpen(call *ast.CallExpr, names map[string]string) bool {
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok {
		return false
	}
	id, ok := sel.X.(*ast.Ident)
	if !ok {
		return false
	}
	pkg, ok := names[id.Name]
	return ok && slices.Contains(dbOpens[pkg], sel.Sel.Name)
}

// readOnly says whether call opens its database read-only: an address that
// asks for mode=ro or query_only.
func readOnly(call *ast.CallExpr) bool {
	ro := false
	for _, a := range call.Args {
		ast.Inspect(a, func(n ast.Node) bool {
			if lit, ok := n.(*ast.BasicLit); ok && lit.Kind == token.STRING &&
				(strings.Contains(lit.Value, "mode=ro") || strings.Contains(lit.Value, "query_only(1)")) {
				ro = true
			}
			return true
		})
	}
	return ro
}

// The check itself must see a write: an open after a start, and not one
// before any start, after a stop, in whileStopped, or read-only. A
// deferred stop or kill ends nothing before the function returns.
func TestNoTestWritesARunningServicesDatabaseSeesAWrite(t *testing.T) {
	t.Parallel()
	src := `package main
import (
	"database/sql"
	"github.com/staysup/agentbus/queue"
)
func TestA(t *testing.T) {
	queue.Open("before", nil, "")
	x := startServer(t)
	queue.Open("running", nil, "")
	sql.Open("sqlite", "file:x?mode=ro")
	x.whileStopped(func() { queue.Open("stopped", nil, "") })
	t.Run("in", func(t *testing.T) { queue.Open("running too", nil, "") })
	x.stop()
	queue.Open("after", nil, "")
}
func TestB(t *testing.T) {
	x := startServer(t)
	defer x.stop()
	defer func() { x.kill() }()
	queue.Open("running, its stop deferred", nil, "")
}
`
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "a_test.go", src, parser.SkipObjectResolution)
	if err != nil {
		t.Fatal(err)
	}
	got := strings.Join(runningDBWrites(fset, f), "; ")
	if want := "a_test.go:9: queue.Open; a_test.go:12: queue.Open; a_test.go:20: queue.Open"; got != want {
		t.Fatalf("found %q, want %q", got, want)
	}
}
