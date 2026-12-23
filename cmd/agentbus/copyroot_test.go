package main

import (
	"fmt"
	"go/ast"
	gobuild "go/build"
	"go/importer"
	"go/parser"
	"go/token"
	"go/types"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"testing"
)

// The runner side reads a copy only through an os.Root. A copy is a folder a
// turn writes while the runner reads it, and the runner runs outside the
// turn's wall: a read by path there follows whatever link the turn put on
// the way, out of the copy, to what the wall hides from it (the data
// folder's token). So code outside the wall opens a path inside a copy only
// through an os.Root opened on it (workspace.OpenIn and the like), and hands
// git no path in a copy to read a file by.
//
// The check follows every value that names a place a turn writes, from
// where it is made (copySources: Space.Dir, the overlay's upper layer, a
// session's cache and temp folders) through assignments, struct fields,
// calls, returns, joins and string building, across the runner-side
// packages, and fails where one reaches a call that looks a path up
// (touchCalls; os.OpenRoot too, as a root opened through a link a turn made
// would stand outside the copy), the folder of a program it starts
// (exec.Cmd.Dir), or a call it cannot see into (another package of the
// module, an interface, a func value). An exact rule is not possible
// statically: the analysis cannot tell a branch taken for the person's
// folder from one taken for a copy, nor a path's top (the copy's own
// folder, which no turn can swap) from a path inside it. copyAllowed names
// each such call, with why it is safe; it only shrinks, as an entry no
// call needs fails the test.
var copyPackages = []string{"harness", "workspace", "isolation", "run", "runner"}

// copySources are what names a folder a turn writes: fields, and functions
// whose result is one.
var copySources = map[string]bool{
	"isolation.Space.Dir":      true,
	"isolation.Space.Root":     true,
	"isolation.Space.upperDir": true,
	"isolation.CacheDir":       true,
	"isolation.TempDir":        true,
}

// copyAllowed are "file function call" where a copy's path may reach a call
// that looks a path up, as copyReads reports them, each with why it is safe.
var copyAllowed = []string{
	// Programs that must run in a copy: the agent, run_command, and git's
	// reset of a copy to a checkpoint (resetTo: a discard's candidate, a new
	// fork, an update's advance) and a new fork's index refresh. Every other
	// private git run has an empty folder of the runner's as its work tree
	// (Space.noWork).
	"run/run.go Engine.start exec.Cmd.Dir",
	"run/command.go RunCommand exec.Cmd.Dir",
	"isolation/gitshadow.go Space.runGitFull exec.Cmd.Dir",
	"isolation/privategit.go privateGit exec.CommandContext",
	// The env of the agent's start; it names folders and opens none.
	"run/run.go Engine.start func value e.cfg.WallEnv",
	// The session's state folder, made in the space's temp folder, which
	// only the runner writes: the wall gives a turn its session's folder
	// below it, never the folder it is made in.
	"run/run.go Engine.start os.Lstat",
	"run/run.go Engine.start os.Mkdir",
	// Records the folder's path in the store; opens nothing.
	"run/run.go turnSink.Emit store.EnsureDirectWorkspace",
	// An Lstat of .git at the copy's top and in the runner's folders above
	// it: an Lstat follows no link at the name it looks at.
	"harness/opencode.go gitAbove os.Lstat",
	// clonefile(2) of a whole folder, CLONE_NOFOLLOW: the kernel copies what
	// it holds, a link as a link, and looks no path up below its top.
	"isolation/clone_darwin.go cloneTree unix.Clonefile",
	// The new copy's own top folder, made before any turn runs in it, and
	// the root a copy is built through, opened on that top or on a copy's
	// own top when a fork is built from it.
	"isolation/copy.go copyTree os.Mkdir",
	"isolation/copy.go copyTree os.OpenRoot",
	// What is copied, looked at by its own name only: an Lstat follows no
	// link at the name, and anything but a folder there is refused; the
	// root then opened is checked to be the folder looked at (os.SameFile).
	"isolation/copy.go copyTree os.Lstat",
	"isolation/nestedgit.go leaveOutNestedGit os.OpenRoot",
	// The disk of a copy's top and of its staging folder; the top's own
	// folder is the runner's, which no turn can swap.
	"isolation/discard.go Space.canPublishDiscard func value diskID",
	"isolation/swap.go canSwap func value diskID",
	// A copy's top moved aside whole: a rename follows no link at its name.
	"isolation/remove.go retire func value renameCopy",
	// git worktree unlock, prune and remove of a worktree the runner made
	// (the worktree backend, and leftovers of runners before records): git
	// is handed the worktree's top, in the runner's own folder.
	"isolation/git.go git exec.Command",
	// The person's folder, as git reads it: its .git, the git folder a .git
	// file names, its commondir, config, index and excludes file, which may
	// lie outside the folder by design (a worktree, a submodule). Reached
	// from a copy's path only while a new copy is built from the person's
	// folder or a snapshot of it, before any turn runs there. A copy a turn
	// wrote is read through roots instead: its repos by gitWork.rt
	// (mirrorGit, readCopy, saveGitRulesIn), a fork's top by ownGit.
	"isolation/enclosing.go enclosedTracked os.Stat",
	"isolation/enclosing.go gitWork.repoAbove os.ReadFile",
	"isolation/enclosing.go gitWork.tracked os.Stat",
	"isolation/enclosing.go isGitDir os.Stat",
	"isolation/gitwork.go gitDirOf os.Lstat",
	"isolation/gitwork.go gitDirOf os.ReadFile",
	"isolation/gitwork.go gitWork.repo os.ReadFile",
	"isolation/gitwork.go readCfgFile os.Stat",
	"isolation/gitwork.go writeGitRules filepath.Glob",
	"isolation/nested.go commonDir os.ReadFile",
	"isolation/nested.go copyIndex os.ReadFile",
	"isolation/nested.go copyIndex os.Stat",
	"isolation/nestedgit.go leaveOutNestedGit os.Stat",
	"isolation/standalone.go buildInto os.Rename",
	"isolation/standalone.go buildInto os.Stat",
	"isolation/standalone.go buildStandalone exec.Cmd.Dir",
	"isolation/standalone.go buildStandalone filepath.Glob",
	"isolation/standalone.go buildStandalone func value read",
	"isolation/standalone.go buildStandalone os.ReadFile",
	"isolation/standalone.go buildStandalone os.Rename",
	"isolation/standalone.go hasAlternates os.ReadFile",
	"isolation/standalone.go readUnder os.ReadFile",
	"isolation/standalone.go standaloneGit os.Lstat",
	"isolation/standalone.go standaloneGit os.Remove",
	"isolation/standalone.go standaloneGit os.Rename",
	"isolation/standalone.go standaloneRules os.ReadFile",
}

func TestRunnerReadsCopiesThroughRoots(t *testing.T) {
	seen := map[string]bool{}
	for _, goos := range []string{"darwin", "linux"} {
		for _, r := range copyReads(t, goos) {
			seen[r] = true
		}
	}
	allowed := map[string]bool{}
	for _, a := range copyAllowed {
		allowed[a] = true
	}
	var got []string
	for r := range seen {
		got = append(got, r)
	}
	sort.Strings(got)
	for _, r := range got {
		if !allowed[r] {
			t.Errorf("%s: a copy's path reaches a call that looks it up; read the copy through an os.Root (workspace.OpenIn), or add it to copyAllowed with why it is safe", r)
		}
	}
	for _, a := range copyAllowed {
		if !seen[a] {
			t.Errorf("copyAllowed lists %s, which no call needs any more: remove it", a)
		}
	}
}

// copyReads type-checks the runner-side packages as built for goos and
// answers each place a copy's path reaches a call that looks a path up, as
// "file function call".
func copyReads(t *testing.T, goos string) []string {
	t.Helper()
	saved := gobuild.Default
	if gobuild.Default.GOROOT == "" {
		// A test binary may not know its GOROOT; the go command does.
		out, err := exec.Command("go", "env", "GOROOT").Output()
		if err != nil {
			t.Skipf("no go command to find the standard library: %v", err)
		}
		gobuild.Default.GOROOT = strings.TrimSpace(string(out))
	}
	gobuild.Default.GOOS = goos
	gobuild.Default.CgoEnabled = false
	defer func() { gobuild.Default = saved }()
	fset := token.NewFileSet()
	a := &taint{
		top:     root(t),
		fset:    fset,
		info:    &types.Info{Types: map[ast.Expr]types.TypeAndValue{}, Defs: map[*ast.Ident]types.Object{}, Uses: map[*ast.Ident]types.Object{}, Selections: map[*ast.SelectorExpr]*types.Selection{}},
		marked:  map[types.Object]int{},
		returns: map[*types.Func]int{},
		decls:   map[*types.Func]*ast.FuncDecl{},
		why:     map[types.Object]string{},
	}
	src := importer.ForCompiler(fset, "source", nil)
	checked := map[string]*types.Package{}
	var imp importerFunc
	imp = func(p string) (*types.Package, error) {
		if pkg, ok := checked[p]; ok {
			return pkg, nil
		}
		short := strings.TrimPrefix(p, module+"/")
		if !slices.Contains(copyPackages, short) {
			return src.Import(p)
		}
		dir := filepath.Join(root(t), filepath.FromSlash(short))
		bp, err := gobuild.Default.ImportDir(dir, 0)
		if err != nil {
			return nil, err
		}
		var files []*ast.File
		for _, name := range bp.GoFiles {
			f, err := parser.ParseFile(fset, filepath.Join(dir, name), nil, 0)
			if err != nil {
				return nil, err
			}
			files = append(files, f)
		}
		// Another package of the module read from source carries its own
		// copy of a shared type: the mismatches that makes are not this
		// check's concern, and are not printed (twoBuilds). Any other error
		// is logged; go build and go vet are the check of real ones.
		nerr := 0
		conf := types.Config{Importer: imp, Error: func(err error) {
			if twoBuilds(err) {
				return
			}
			if nerr < 5 {
				t.Log(err)
			}
			nerr++
		}}
		pkg, _ := conf.Check(p, fset, files, a.info)
		checked[p] = pkg
		a.files = append(a.files, files...)
		return pkg, nil
	}
	for _, p := range copyPackages {
		if _, err := imp.Import(module + "/" + p); err != nil {
			t.Fatalf("%s for %s: %v", p, goos, err)
		}
	}
	a.analysed = map[*types.Package]bool{}
	for _, pkg := range checked {
		a.analysed[pkg] = true
	}
	return a.run()
}

// sameName finds a "cannot use x (... type T) as T value" error, whose two
// types have one name.
var sameName = regexp.MustCompile(`cannot use .* type (\S+)\) as (\S+) value`)

// twoBuilds says err is the loader's own: a value whose type has the same
// name on both sides, which happens only when a package of the module is
// read twice, once from source here and once through another package's
// import (harness.Report in runner and in queue).
func twoBuilds(err error) bool {
	m := sameName.FindStringSubmatch(err.Error())
	return m != nil && m[1] == m[2]
}

type importerFunc func(string) (*types.Package, error)

func (f importerFunc) Import(p string) (*types.Package, error) { return f(p) }

// taint is the analysis: which variables and fields hold a copy's path, and
// which functions return one.
type taint struct {
	top      string // the module's folder
	fset     *token.FileSet
	info     *types.Info
	files    []*ast.File
	analysed map[*types.Package]bool
	marked   map[types.Object]int // 1: a copy's top folder; 2: a path inside one
	returns  map[*types.Func]int
	decls    map[*types.Func]*ast.FuncDecl
	changed  bool
	at       token.Pos
	why      map[types.Object]string // where each was marked, for COPYROOT_WHY
}

func (a *taint) run() []string {
	for _, f := range a.files {
		for _, d := range f.Decls {
			if fd, ok := d.(*ast.FuncDecl); ok {
				if fn, ok := a.info.Defs[fd.Name].(*types.Func); ok {
					a.decls[fn] = fd
					if copySources[objName(fn)] {
						a.returns[fn] = top
					}
				}
			}
		}
	}
	for a.changed = true; a.changed; {
		a.changed = false
		for _, f := range a.files {
			for _, d := range f.Decls {
				a.spread(d)
			}
		}
	}
	var out []string
	for _, f := range a.files {
		for _, d := range f.Decls {
			out = append(out, a.sinks(d)...)
		}
	}
	if w := os.Getenv("COPYROOT_WHY"); w != "" {
		for o, at := range a.why {
			if strings.Contains(at, w) {
				fmt.Printf("%s %d marked at %s\n", objName(o), a.marked[o], at)
			}
		}
	}
	return out
}

// objName is a function's or a field's name as copySources holds it:
// package.Type.Name, or package.Name.
func objName(o types.Object) string {
	if o.Pkg() == nil {
		return o.Name()
	}
	pkg := path.Base(o.Pkg().Path())
	if fn, ok := o.(*types.Func); ok {
		if r := fn.Signature().Recv(); r != nil {
			return pkg + "." + typeName(r.Type()) + "." + fn.Name()
		}
	}
	return pkg + "." + o.Name()
}

func typeName(t types.Type) string {
	if p, ok := t.(*types.Pointer); ok {
		t = p.Elem()
	}
	if n, ok := t.(*types.Named); ok {
		return n.Obj().Name()
	}
	return t.String()
}

// stringish says whether a value of t can name a path: a string, or a list
// of them.
func stringish(t types.Type) bool {
	switch u := t.Underlying().(type) {
	case *types.Basic:
		return u.Info()&types.IsString != 0
	case *types.Slice:
		return stringish(u.Elem())
	case *types.Array:
		return stringish(u.Elem())
	}
	return false
}

// The two levels of a copy's path: its top folder, which no turn can swap
// (the folder above it is the runner's), and a path inside it, which a turn
// can.
const (
	top    = 1
	inside = 2
)

func (a *taint) mark(o types.Object, level int) {
	if o == nil || level == 0 || a.marked[o] >= level || !stringish(o.Type()) {
		return
	}
	a.marked[o] = level
	a.why[o] = a.fset.Position(a.at).String()
	a.changed = true
}

// field is the field a selector names, or nil.
func (a *taint) field(sel *ast.SelectorExpr) *types.Var {
	if s, ok := a.info.Selections[sel]; ok && s.Kind() == types.FieldVal {
		return s.Obj().(*types.Var)
	}
	return nil
}

// callee is the function a call calls, when it is one named statically.
func (a *taint) callee(call *ast.CallExpr) *types.Func {
	var id *ast.Ident
	switch f := ast.Unparen(call.Fun).(type) {
	case *ast.Ident:
		id = f
	case *ast.SelectorExpr:
		id = f.Sel
	case *ast.IndexExpr: // a generic function's instance
		if s, ok := f.X.(*ast.SelectorExpr); ok {
			id = s.Sel
		} else if i, ok := f.X.(*ast.Ident); ok {
			id = i
		}
	}
	if id == nil {
		return nil
	}
	fn, _ := a.info.Uses[id].(*types.Func)
	return fn
}

// tainted is what of a copy e holds: 0 none, top, or inside.
func (a *taint) tainted(e ast.Expr) int {
	if e == nil {
		return 0
	}
	if tv, ok := a.info.Types[e]; ok && tv.Type != nil && !stringish(tv.Type) {
		if _, tuple := tv.Type.(*types.Tuple); !tuple {
			return 0
		}
	}
	most := func(es ...ast.Expr) int {
		l := 0
		for _, x := range es {
			l = max(l, a.tainted(x))
		}
		return l
	}
	switch e := e.(type) {
	case *ast.Ident:
		return max(a.marked[a.info.Uses[e]], a.marked[a.info.Defs[e]])
	case *ast.SelectorExpr:
		if f := a.field(e); f != nil {
			if copySources[path.Base(f.Pkg().Path())+"."+typeNameOfField(a, e)+"."+f.Name()] {
				// Always a copy's top: what is assigned to it is the
				// copy being made, never a path inside one.
				return top
			}
			return a.marked[f]
		}
		return a.marked[a.info.Uses[e.Sel]]
	case *ast.ParenExpr:
		return a.tainted(e.X)
	case *ast.BinaryExpr:
		if e.Op == token.ADD {
			return most(e.X, e.Y)
		}
	case *ast.IndexExpr:
		return a.tainted(e.X)
	case *ast.SliceExpr:
		return a.tainted(e.X)
	case *ast.CompositeLit:
		var vs []ast.Expr
		for _, el := range e.Elts {
			if kv, ok := el.(*ast.KeyValueExpr); ok {
				el = kv.Value
			}
			vs = append(vs, el)
		}
		return most(vs...)
	case *ast.CallExpr:
		if tv, ok := a.info.Types[e.Fun]; ok && tv.IsType() {
			if len(e.Args) == 1 {
				return a.tainted(e.Args[0]) // a conversion
			}
			return 0
		}
		if id, ok := ast.Unparen(e.Fun).(*ast.Ident); ok && id.Name == "append" {
			if _, builtin := a.info.Uses[id].(*types.Builtin); builtin {
				return most(e.Args...)
			}
		}
		fn := a.callee(e)
		if fn == nil || fn.Pkg() == nil {
			return 0
		}
		first := 0
		if len(e.Args) > 0 {
			first = a.tainted(e.Args[0])
		}
		switch fn.Pkg().Path() + "." + fn.Name() {
		case "path/filepath.Join", "path.Join":
			// Below the top: a path a turn can swap on the way to.
			if first > 0 && len(e.Args) > 1 {
				return inside
			}
			return first
		case "path/filepath.Clean", "path.Clean", "path/filepath.Abs", "path/filepath.FromSlash",
			"path/filepath.ToSlash", "strings.TrimSuffix", "strings.TrimPrefix", "strings.TrimSpace",
			"path/filepath.EvalSymlinks":
			return first
		case "path/filepath.Dir", "path.Dir":
			// Above a path inside, perhaps the top; above the top, the
			// runner's own folder.
			if first == inside {
				return inside
			}
			return 0
		case "fmt.Sprintf", "fmt.Sprint", "strings.Join":
			return most(e.Args...)
		}
		return a.returns[fn]
	}
	return 0
}

func typeNameOfField(a *taint, sel *ast.SelectorExpr) string {
	if s, ok := a.info.Selections[sel]; ok {
		return typeName(s.Recv())
	}
	return ""
}

// assign marks what lhs names when it gets a copy's path of level.
func (a *taint) assign(lhs ast.Expr, level int) {
	if level == 0 {
		return
	}
	switch l := ast.Unparen(lhs).(type) {
	case *ast.Ident:
		if o := a.info.Defs[l]; o != nil {
			a.mark(o, level)
		} else {
			a.mark(a.info.Uses[l], level)
		}
	case *ast.SelectorExpr:
		if f := a.field(l); f != nil {
			a.mark(f, level)
		}
	case *ast.IndexExpr:
		a.assign(l.X, level)
	case *ast.StarExpr:
		a.assign(l.X, level)
	}
}

// spread carries a copy's path one step on, in d.
func (a *taint) spread(d ast.Decl) {
	var fn *types.Func
	if fd, ok := d.(*ast.FuncDecl); ok {
		fn, _ = a.info.Defs[fd.Name].(*types.Func)
	}
	inLit := 0
	var visit func(n ast.Node) bool
	visit = func(n ast.Node) bool {
		if n != nil {
			a.at = n.Pos()
		}
		switch n := n.(type) {
		case *ast.FuncLit:
			inLit++
			ast.Inspect(n.Body, visit)
			inLit--
			return false
		case *ast.AssignStmt:
			if len(n.Lhs) == len(n.Rhs) {
				for i := range n.Lhs {
					a.assign(n.Lhs[i], a.tainted(n.Rhs[i]))
				}
			} else if len(n.Rhs) == 1 {
				for _, l := range n.Lhs {
					a.assign(l, a.tainted(n.Rhs[0]))
				}
			}
		case *ast.ValueSpec:
			for i, v := range n.Values {
				if l := a.tainted(v); l > 0 {
					if len(n.Values) == len(n.Names) {
						a.assign(n.Names[i], l)
					} else {
						for _, nm := range n.Names {
							a.assign(nm, l)
						}
					}
				}
			}
		case *ast.RangeStmt:
			if n.Value != nil {
				a.assign(n.Value, a.tainted(n.X))
			}
		case *ast.CompositeLit:
			for _, el := range n.Elts {
				if kv, ok := el.(*ast.KeyValueExpr); ok {
					if id, ok := kv.Key.(*ast.Ident); ok {
						if f, ok := a.info.Uses[id].(*types.Var); ok && f.IsField() {
							a.mark(f, a.tainted(kv.Value))
						}
					}
				}
			}
		case *ast.CallExpr:
			for _, callee := range a.implementations(a.callee(n)) {
				a.into(callee, n)
			}
		case *ast.ReturnStmt:
			if fn != nil && inLit == 0 {
				l := 0
				for _, r := range n.Results {
					l = max(l, a.tainted(r))
				}
				if len(n.Results) == 0 {
					res := fn.Signature().Results()
					for i := range res.Len() {
						l = max(l, a.marked[res.At(i)])
					}
				}
				if l > a.returns[fn] {
					a.returns[fn] = l
					a.changed = true
				}
			}
		}
		return true
	}
	ast.Inspect(d, visit)
}

// into marks the parameters of the analysed function callee that call
// hands a copy's path.
func (a *taint) into(callee *types.Func, call *ast.CallExpr) {
	sig := callee.Signature()
	for i, arg := range call.Args {
		l := a.tainted(arg)
		switch {
		case l == 0:
		case i < sig.Params().Len()-1 || (!sig.Variadic() && i < sig.Params().Len()):
			a.mark(sig.Params().At(i), l)
		case sig.Variadic():
			a.mark(sig.Params().At(sig.Params().Len()-1), l)
		}
	}
}

// implementations are the analysed functions a call of fn may run: fn
// itself, or for an interface's method every analysed method that
// implements it. None when fn is nil or none is analysed.
func (a *taint) implementations(fn *types.Func) []*types.Func {
	if fn == nil {
		return nil
	}
	r := fn.Signature().Recv()
	iface, ok := types.Type(nil), false
	if r != nil {
		_, ok = r.Type().Underlying().(*types.Interface)
		iface = r.Type()
	}
	if !ok {
		if a.analysed[fn.Pkg()] {
			return []*types.Func{fn}
		}
		return nil
	}
	it := iface.Underlying().(*types.Interface)
	var out []*types.Func
	for m := range a.decls {
		mr := m.Signature().Recv()
		if m.Name() != fn.Name() || mr == nil {
			continue
		}
		if types.Implements(mr.Type(), it) || types.Implements(types.NewPointer(mr.Type()), it) {
			out = append(out, m)
		}
	}
	return out
}

// sinks are the places in d where a copy's path reaches a call that looks a
// path up, or one this check cannot see into.
func (a *taint) sinks(d ast.Decl) []string {
	fd, ok := d.(*ast.FuncDecl)
	if !ok {
		return nil
	}
	pos := a.fset.Position(fd.Pos())
	rel, _ := filepath.Rel(a.top, pos.Filename)
	where := filepath.ToSlash(rel) + " " + funcName(fd)
	var out []string
	ast.Inspect(fd, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.AssignStmt:
			for i, l := range n.Lhs {
				sel, ok := l.(*ast.SelectorExpr)
				if !ok || i >= len(n.Rhs) || a.tainted(n.Rhs[i]) == 0 {
					continue
				}
				if f := a.field(sel); f != nil && f.Pkg() != nil && f.Pkg().Path() == "os/exec" && f.Name() != "Env" {
					out = append(out, where+" exec.Cmd."+f.Name())
				}
			}
		case *ast.CallExpr:
			l := 0
			for _, x := range n.Args {
				l = max(l, a.tainted(x))
			}
			if l == 0 {
				return true
			}
			if s := a.sinkName(n, l); s != "" {
				out = append(out, where+" "+s)
			}
		}
		return true
	})
	return out
}

// sinkName names the call when it looks a path up, or is one this check
// cannot see into; "" when it is neither.
//
// A call on the copy's top itself (making it, its mode, a look at it) is
// none: no turn can swap the top. One that walks what the top holds, or
// starts a program in it, is one.
func (a *taint) sinkName(call *ast.CallExpr, level int) string {
	if tv, ok := a.info.Types[call.Fun]; ok && (tv.IsType() || tv.IsBuiltin()) {
		return ""
	}
	fn := a.callee(call)
	if fn == nil {
		return "func value " + exprString(call.Fun)
	}
	if fn.Pkg() == nil {
		return ""
	}
	p := fn.Pkg().Path()
	if r := fn.Signature().Recv(); r != nil {
		if _, iface := r.Type().Underlying().(*types.Interface); iface {
			if len(a.implementations(fn)) > 0 {
				return "" // each implementation is analysed itself
			}
			return path.Base(p) + "." + typeName(r.Type()) + "." + fn.Name() + " (an interface)"
		}
		if p == "os" && typeName(r.Type()) == "Root" {
			return "" // the way a copy is read
		}
	}
	if a.analysed[fn.Pkg()] {
		return ""
	}
	if slices.Contains(touchCalls[p], fn.Name()) {
		if level == inside || deepCalls[path.Base(p)+"."+fn.Name()] {
			return path.Base(p) + "." + fn.Name()
		}
		return ""
	}
	if strings.HasPrefix(p, module+"/") {
		return path.Base(p) + "." + fn.Name()
	}
	return ""
}

// deepCalls are the calls that look up what a folder holds, or start a
// program that may: given a copy's top, they read inside it. os.RemoveAll is
// not one: below its top it removes by descriptor (unlinkat, openat with
// O_NOFOLLOW) and never follows a link.
var deepCalls = map[string]bool{
	"filepath.Walk": true, "filepath.WalkDir": true, "filepath.Glob": true,
	"os.CopyFS": true, "os.DirFS": true, "os.ReadDir": true,
	"unix.Clonefile": true, "unix.Clonefileat": true,
	"exec.Command": true, "exec.CommandContext": true, "os.StartProcess": true,
	"syscall.Exec": true, "syscall.ForkExec": true, "unix.Exec": true,
}

func funcName(fd *ast.FuncDecl) string {
	fn := fd.Name.Name
	if fd.Recv != nil && len(fd.Recv.List) > 0 {
		rt := fd.Recv.List[0].Type
		if st, ok := rt.(*ast.StarExpr); ok {
			rt = st.X
		}
		if id, ok := rt.(*ast.Ident); ok {
			fn = id.Name + "." + fn
		}
	}
	return fn
}

func exprString(e ast.Expr) string {
	switch e := e.(type) {
	case *ast.Ident:
		return e.Name
	case *ast.SelectorExpr:
		return exprString(e.X) + "." + e.Sel.Name
	}
	return fmt.Sprintf("%T", e)
}
