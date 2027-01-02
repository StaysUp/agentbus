package main

import (
	"go/ast"
	"go/constant"
	"go/parser"
	"go/token"
	"go/types"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/harness"
	engine "github.com/staysup/agentbus/run"
)

// Every sentence of AgentBus's own that can become a turn's error fits
// event.ErrorLineMax, with the longest names the code allows, so a screen never
// cuts one. The test finds them itself: it types the module, starts at each place
// a turn's error is written (errorFields, errorEvents, errorParams), and follows
// the text back through variables, fields, calls and returns to where it is put
// together. A new sentence needs no entry here. A text it cannot follow, or one
// that holds a name with no known longest (longest), fails, so none goes by
// unmeasured.
//
// A sentence whose name can make it too long is made with event.Named, which says
// it in plain words in place of the name. No sentence is cut.
func TestOurTurnErrorsFit(t *testing.T) {
	t.Parallel()
	for _, goos := range []string{"darwin", "linux"} {
		t.Run(goos, func(t *testing.T) {
			t.Parallel()
			tx := loadTexts(t, goos)
			got := tx.sentences()
			all := map[string]bool{}
			for _, s := range got {
				all[s.s] = true
				switch {
				case s.open != "":
					t.Errorf("%s: cannot tell how long this can be: %s", s.at, s.open)
				case len(s.s) > event.ErrorLineMax:
					t.Errorf("%s: %d bytes, over %d; make it shorter, or say it with event.Named: %q", s.at, len(s.s), event.ErrorLineMax, s.s)
				}
			}
			// The check itself must see the sentences of each side: control's, the
			// runner's, the engine's and the queue's.
			for _, want := range []string{
				"the turn was stopped before it started",
				"the store could not be read or written",
				"the runner ended the turn without sending how its agent ended",
				"a key this needs has ended",
			} {
				if !all[want] {
					t.Errorf("the check found %d sentences, without %q", len(got), want)
				}
			}
			for name := range longest {
				if !tx.used[name] {
					t.Errorf("longest lists %s, which no sentence holds any more: remove it", name)
				}
			}
		})
	}
}

// errorFields are the fields a turn's error is read from, each text put in one
// measured where it is put in.
var errorFields = map[string]bool{
	"run.Refusal.Msg":      true,
	"queue.Result.Refused": true,
	"queue.Result.Error":   true,
	"store.Turn.Error":     true,
	"harness.Failure.Say":  true,
}

// errorEvents are the kinds of event whose error a turn shows (store.Turns,
// api.view).
var errorEvents = []string{"RunEnded", "ModelResponded"}

// errorParams are the arguments that become a turn's error by a longer way: a
// refusal control's relay answers a model call with, which the agent ends on.
var errorParams = []string{"jobs.refusal.why"}

// picks answer one of their arguments as it is.
var picks = []string{"cmp.Or", "api.firstNonEmpty", "queue.firstOf"}

// longest is the longest text of each name a sentence may hold. A name a person
// gives, such as a machine's or an agent's, is not here: it can be 100 bytes and
// more, so a sentence holds one through event.Named.
var longest = map[string]string{
	// The ids of turns, as queue.NewID makes them.
	"queue.supersedeContinues.by": "t_0123456789abcdef",
	"queue.stopContinue.turn":     "t_0123456789abcdef",
	// A session's id, at its longest: one a tool made, begun in a terminal.
	"queue.AgentRemovedWhy.session": "01234567-89ab-cdef-0123-456789abcdef",
	// A folder check's id, the same.
	"queue.FolderRefused.check": "job_0123456789abcdef",
	// The shapes a refusal quotes.
	"regexp.Regexp.String": engine.ModelShape.String(),
	// The operation Go's net names in an error: read, write and the like.
	"net.Op": "raw-control",
	// folders.Open's list, by its last part (cmd/agentbus).
	"folders.Registry.path": "folders.json",
	// A model's key: the ones cmd/agentbus gives the relay (modelKey).
	"credentials.Name.String": "model/" + longestOf([]string{"openrouter", "anthropic", "openai", "gemini", "xai"}),
	// The names of harnesses and of what they reach their model by.
	"queue.Spec.Harness":  longestOf(harnessNames()),
	"run.Request.Harness": longestOf(harnessNames()),
	"harness.NameList":    harness.NameList(),
	"queue.Spec.Access":   longestOf(accessKinds()),
	"run.Request.Access":  longestOf(accessKinds()),
}

func harnessNames() (out []string) {
	for _, h := range harness.All() {
		out = append(out, h.Info().Name)
	}
	return out
}

func accessKinds() (out []string) {
	for _, h := range harness.All() {
		for _, a := range h.Info().Access {
			out = append(out, a.Kind)
		}
	}
	return out
}

func longestOf(of []string) string {
	return slices.MaxFunc(of, func(a, b string) int { return len(a) - len(b) })
}

// notOurs are the texts of an agent, a vendor or a tool: they are no sentence of
// ours, and are cut where they are read. Or a field measured where it is written.
var notOurs = map[string]string{
	"event.Event.Error":              "each kind a turn shows is measured where it is written (errorEvents)",
	"event.ErrorLine":                "the agent's own line, cut to event.ErrorLineMax",
	"adapter.Adapter.ResponseEvents": "a 200 reply that could not be read, which is no turn's error (store.Turns)",
	"runner.removalDone.failed":      "a removal's, which is no turn",
}

// texts follows a text back to what it is put together from.
type texts struct {
	top   string // the module's folder
	tr    *tree
	info  *types.Info
	files []*ast.File
	// given is every expression put in a variable, a field or a parameter, and
	// added what += puts after it.
	given, added map[types.Object][]given
	funcs        map[types.Object]*ast.FuncType // of each function declared
	bodies       map[*ast.FuncType]*ast.BlockStmt
	methods      map[string][]*types.Func // the module's methods, by name
	value        map[any]text             // the longest text found so far
	names        map[types.Object]string
	behind       map[types.Object][]*ast.FuncType // an interface's method: the module's
	calls        []*ast.CallExpr
	loops, fns   []ast.Node
	due          []any                // to measure, and again
	now          any                  // what is measured now
	readers      map[any]map[any]bool // what reads each value
	used         map[string]bool
}

// given is an expression, or result i of the call it is.
type given struct {
	e  ast.Expr
	i  int
	by *put
}

// put is where a variable is assigned.
type put struct {
	at    token.Pos
	block ast.Node // the block, the case or the statement it runs in
	fn    ast.Node
}

// used is a local variable as one place reads it: what may be in it there.
type used struct {
	o  types.Object
	at token.Pos
}

// result is result i of the function with this type.
type result struct {
	f *ast.FuncType
	i int
}

// text is the longest text of a value, and why it may be longer than that.
type text struct{ s, open string }

func longer(a, b text) text {
	if len(b.s) > len(a.s) {
		a.s = b.s
	}
	if a.open == "" {
		a.open = b.open
	}
	return a
}

func (a text) and(b text) text {
	a.s += b.s
	if a.open == "" {
		a.open = b.open
	}
	return a
}

type sentence struct {
	at string
	text
}

func loadTexts(t *testing.T, goos string) *texts {
	t.Helper()
	pkgs := packagesUnder(t, "")
	tr := typeTree(t, root(t), goos, append(pkgs, "unsafe")...)
	x := &texts{top: root(t), tr: tr, info: &types.Info{Types: map[ast.Expr]types.TypeAndValue{}, Defs: map[*ast.Ident]types.Object{}, Uses: map[*ast.Ident]types.Object{}, Selections: map[*ast.SelectorExpr]*types.Selection{}},
		given: map[types.Object][]given{}, added: map[types.Object][]given{}, funcs: map[types.Object]*ast.FuncType{}, bodies: map[*ast.FuncType]*ast.BlockStmt{},
		methods: map[string][]*types.Func{}, value: map[any]text{}, used: map[string]bool{}, readers: map[any]map[any]bool{},
		names: map[types.Object]string{}, behind: map[types.Object][]*ast.FuncType{}}
	var load importerFunc
	load = func(p string) (*types.Package, error) {
		if pkg, ok := tr.done[p]; ok {
			return pkg, nil
		}
		if p != module && !strings.HasPrefix(p, module+"/") {
			return tr.Import(p)
		}
		lp := tr.pkgs[p]
		var files []*ast.File
		for _, name := range lp.GoFiles {
			f, err := parser.ParseFile(tr.fset, filepath.Join(lp.Dir, name), nil, parser.SkipObjectResolution)
			if err != nil {
				return nil, err
			}
			files = append(files, f)
		}
		pkg, err := (&types.Config{Importer: load}).Check(p, tr.fset, files, x.info)
		if err != nil {
			return nil, err
		}
		tr.done[p] = pkg
		x.files = append(x.files, files...)
		return pkg, nil
	}
	for _, p := range pkgs {
		if tr.pkgs[p] == nil || len(tr.pkgs[p].GoFiles) == 0 {
			continue
		}
		if _, err := load(p); err != nil {
			t.Fatal(err)
		}
	}
	for _, f := range x.files {
		x.nameIn(strings.TrimPrefix(filepath.ToSlash(filepath.Dir(x.at(f.Name))), "./"), f)
		x.collect(f)
	}
	x.bind()
	return x
}

// object is the variable, field or function e names, or nil.
func (x *texts) object(e ast.Expr) types.Object {
	switch e := ast.Unparen(e).(type) {
	case *ast.Ident:
		if o := x.info.Defs[e]; o != nil {
			return o
		}
		return x.info.Uses[e]
	case *ast.SelectorExpr:
		return x.info.Uses[e.Sel]
	case *ast.StarExpr:
		return x.object(e.X)
	case *ast.IndexExpr: // a list's or a map's element is what the list holds
		return x.object(e.X)
	}
	return nil
}

// reaching are those of o's assignments that at may read: the last one before it
// that always runs, and every one that may run after that one. A field, and a
// variable of a package, may hold any of its.
func (x *texts) reaching(o types.Object, at token.Pos) []given {
	all := x.given[o]
	var fn ast.Node
	for _, f := range x.fns { // the innermost
		if f.Pos() <= at && at < f.End() && (fn == nil || f.Pos() > fn.Pos()) {
			fn = f
		}
	}
	var last token.Pos
	for _, g := range all {
		if g.by == nil || g.by.fn != fn {
			continue // a parameter's, or another function's: it may be any time
		}
		if g.by.at < at && g.by.block.Pos() <= at && at < g.by.block.End() && g.by.at > last {
			last = g.by.at
		}
	}
	looped := func(p token.Pos) bool { // p runs again before at, without last
		return slices.ContainsFunc(x.loops, func(l ast.Node) bool {
			return l.Pos() > last && l.Pos() <= at && at < l.End() && l.Pos() <= p && p < l.End()
		})
	}
	var out []given
	for _, g := range all {
		if g.by == nil && last == 0 || g.by != nil && (g.by.fn != fn || g.by.at >= last && g.by.at < at || looped(g.by.at)) {
			out = append(out, g)
		}
	}
	return out
}

func (x *texts) put(to ast.Expr, v given) {
	if o := x.object(to); o != nil {
		x.given[o] = append(x.given[o], v)
	}
}

// putAll puts each of vals, or each result of the one call it is, in to.
func putAll[T any](to []T, vals []ast.Expr, put func(T, given)) {
	for i, t := range to {
		if len(vals) == len(to) {
			put(t, given{e: vals[i]})
		} else if len(vals) == 1 {
			put(t, given{e: vals[0], i: i})
		}
	}
}

// collect reads every declaration and assignment of f.
func (x *texts) collect(f *ast.File) {
	var in []ast.Node
	isLoop := func(n ast.Node) bool {
		switch n.(type) {
		case *ast.ForStmt, *ast.RangeStmt:
			return true
		}
		return false
	}
	here := func(at token.Pos) *put {
		p := &put{at: at}
		for i, n := range in {
			switch n.(type) {
			case *ast.BlockStmt, *ast.CaseClause, *ast.CommClause:
				p.block = n
			case *ast.ForStmt, *ast.RangeStmt: // it may run no time
				if n != in[len(in)-1] {
					p.block = n
				}
			case *ast.FuncDecl, *ast.FuncLit:
				p.fn = in[i]
			}
		}
		return p
	}
	ast.Inspect(f, func(n ast.Node) bool {
		if n == nil {
			in = in[:len(in)-1]
			return true
		}
		in = append(in, n)
		if isLoop(n) {
			x.loops = append(x.loops, n)
		}
		switch n := n.(type) {
		case *ast.FuncDecl:
			fn, _ := x.info.Defs[n.Name].(*types.Func)
			x.funcs[fn], x.bodies[n.Type] = n.Type, n.Body
			x.fns = append(x.fns, n)
			if n.Recv != nil {
				x.methods[fn.Name()] = append(x.methods[fn.Name()], fn)
			}
		case *ast.FuncLit:
			x.bodies[n.Type] = n.Body
			x.fns = append(x.fns, n)
		case *ast.CallExpr:
			x.calls = append(x.calls, n)
		case *ast.ValueSpec:
			putAll(n.Names, n.Values, func(id *ast.Ident, v given) { v.by = here(n.Pos()); x.put(id, v) })
		case *ast.AssignStmt:
			if n.Tok == token.ADD_ASSIGN {
				o := x.object(n.Lhs[0])
				v := given{e: n.Rhs[0]}
				if x.added[o] = append(x.added[o], v); slices.ContainsFunc(in, isLoop) {
					x.added[o] = append(x.added[o], given{e: nil}) // any number of times
				}
				break
			}
			putAll(n.Lhs, n.Rhs, func(to ast.Expr, v given) { v.by = here(n.End()); x.put(to, v) })
		case *ast.RangeStmt:
			if n.Value != nil {
				x.put(n.Value, given{e: n.X, by: here(n.Pos())})
			}
		case *ast.CompositeLit:
			st, ok := x.info.Types[n].Type.Underlying().(*types.Struct)
			if p, isP := x.info.Types[n].Type.Underlying().(*types.Pointer); isP {
				st, ok = p.Elem().Underlying().(*types.Struct)
			}
			if !ok {
				break
			}
			for i, el := range n.Elts {
				if kv, ok := el.(*ast.KeyValueExpr); ok {
					x.put(kv.Key, given{e: kv.Value})
				} else {
					x.given[st.Field(i)] = append(x.given[st.Field(i)], given{e: el})
				}
			}
		}
		return true
	})
}

// bind puts each call's arguments in its function's parameters, a function held
// in a variable or a field, or behind an interface, too: again until no call
// finds another function.
func (x *texts) bind() {
	type bound struct {
		c *ast.CallExpr
		f *ast.FuncType
	}
	done := map[bound]bool{}
	for more := true; more; {
		more = false
		for _, c := range x.calls {
			if x.name(c.Fun) == "event.Named.say" {
				continue // bound below, by each call of event.Named
			}
			for _, ft := range x.called(c.Fun, map[types.Object]bool{}) {
				if done[bound{c, ft}] {
					continue
				}
				done[bound{c, ft}], more = true, true
				var params []*ast.Ident
				variadic := false
				for _, p := range ft.Params.List {
					params = append(params, p.Names...)
					_, variadic = p.Type.(*ast.Ellipsis)
				}
				if x.name(c.Fun) == "event.Named" {
					// say is called with the name or with plain. With the name it is
					// used only when it fits, so plain is what must.
					if say, ok := ast.Unparen(c.Args[2]).(*ast.FuncLit); ok {
						x.put(say.Type.Params.List[0].Names[0], given{e: c.Args[1]})
					}
				}
				if variadic && len(params) > 0 {
					last := params[len(params)-1]
					for i := len(params) - 1; i < len(c.Args); i++ {
						x.put(last, given{e: c.Args[i]})
					}
					params = params[:len(params)-1]
					if len(c.Args) >= len(params) {
						putAll(params, c.Args[:len(params)], func(id *ast.Ident, v given) { x.put(id, v) })
					}
					continue
				}
				putAll(params, c.Args, func(id *ast.Ident, v given) { x.put(id, v) })
			}
		}
	}
}

// called are the functions of the module that calling e runs.
func (x *texts) called(e ast.Expr, seen map[types.Object]bool) []*ast.FuncType {
	e = ast.Unparen(e)
	if l, ok := e.(*ast.FuncLit); ok {
		return []*ast.FuncType{l.Type}
	}
	if i, ok := e.(*ast.IndexExpr); ok { // a generic function's instance
		e = i.X
	}
	o := x.object(e)
	if o == nil || seen[o] {
		return nil
	}
	seen[o] = true
	if fn, ok := o.(*types.Func); ok {
		fn = fn.Origin()
		if ft := x.funcs[fn]; ft != nil {
			return []*ast.FuncType{ft}
		}
		if out, ok := x.behind[fn]; ok {
			return out
		}
		var out []*ast.FuncType
		if r := fn.Signature().Recv(); r != nil && types.IsInterface(r.Type()) && fn.Pkg() != nil {
			it := r.Type().Underlying().(*types.Interface)
			for _, m := range x.methods[fn.Name()] {
				if types.Implements(m.Signature().Recv().Type(), it) {
					out = append(out, x.funcs[m])
				}
			}
		}
		x.behind[fn] = out
		return out
	}
	if _, ok := o.Type().Underlying().(*types.Signature); !ok {
		return nil
	}
	var out []*ast.FuncType
	for _, g := range x.given[o] {
		c, isCall := ast.Unparen(g.e).(*ast.CallExpr)
		if !isCall {
			out = append(out, x.called(g.e, seen)...)
			continue
		}
		for _, f := range x.called(c.Fun, seen) { // a function that makes it
			for _, r := range x.returned(result{f, g.i}) {
				out = append(out, x.called(r.e, seen)...)
			}
		}
	}
	return out
}

// name is what the tables call the variable, field or function e names:
// package.Type.Field, package.function.parameter, package.Function.
func (x *texts) name(e ast.Expr) string {
	return x.nameOf(x.object(e), e)
}

func (x *texts) nameOf(o types.Object, e ast.Expr) string {
	if o == nil || o.Pkg() == nil {
		return ""
	}
	if n, ok := x.names[o]; ok {
		return n
	}
	pkg := strings.TrimPrefix(o.Pkg().Path(), module+"/")
	n := pkg + "." + o.Name()
	if fn, ok := o.(*types.Func); ok && fn.Signature().Recv() != nil {
		n = pkg + "." + typeName(fn.Signature().Recv().Type()) + "." + fn.Name()
	}
	x.names[o] = n
	return n
}

// nameIn names what f declares: a type's fields, and a function's parameters and
// variables.
func (x *texts) nameIn(pkg string, f *ast.File) {
	for _, d := range f.Decls {
		in := ""
		ast.Inspect(d, func(n ast.Node) bool {
			switch n := n.(type) {
			case *ast.FuncDecl:
				in = n.Name.Name
			case *ast.TypeSpec:
				in = n.Name.Name
			case *ast.Ident:
				if o := x.info.Defs[n]; o != nil && in != "" && o.Parent() != o.Pkg().Scope() {
					if _, ok := o.(*types.Var); ok {
						x.names[o] = pkg + "." + in + "." + o.Name()
					}
				}
			}
			return true
		})
	}
}

func (x *texts) at(e ast.Expr) string {
	p := x.tr.fset.Position(e.Pos())
	return strings.TrimPrefix(p.Filename, x.top+"/") + ":" + strconv.Itoa(p.Line)
}

// read is what the search has found so far for k, asked for from now on, and
// again when k turns out longer.
func (x *texts) read(k any) text {
	v, ok := x.value[k]
	if !ok {
		x.value[k] = text{}
		x.due = append(x.due, k)
	}
	if x.readers[k] == nil {
		x.readers[k] = map[any]bool{}
	}
	x.readers[k][x.now] = true
	return v
}

// ofVar is the longest text put in o.
func (x *texts) ofVar(o types.Object, e ast.Expr) text {
	name := x.nameOf(o, e)
	if l, ok := longest[name]; ok {
		x.used[name] = true
		return text{s: l}
	}
	if _, ok := notOurs[name]; ok {
		x.used[name] = true
		return text{}
	}
	if len(x.given[o]) == 0 && len(x.added[o]) == 0 && !errorFields[name] {
		return text{open: "nothing says what " + name + " holds (" + x.at(e) + ")"}
	}
	return x.read(x.key(o, e))
}

// key is what e reads of o: a local variable as it is there, or all of a field's.
func (x *texts) key(o types.Object, e ast.Expr) any {
	if v, ok := o.(*types.Var); ok && !v.IsField() && len(x.added[o]) == 0 && slices.ContainsFunc(x.given[o], func(g given) bool { return g.by != nil && g.by.fn != nil }) {
		return used{o, e.Pos()}
	}
	return o
}

// of is the longest text of g, by what is known so far.
func (x *texts) of(g given) text {
	e := ast.Unparen(g.e)
	tv := x.info.Types[e]
	if tv.Value != nil && tv.Value.Kind() == constant.String {
		return text{s: constant.StringVal(tv.Value)}
	}
	if tv.IsNil() {
		return text{}
	}
	if b, ok := underlying(tv.Type).(*types.Basic); ok && b.Info()&types.IsInteger != 0 {
		return text{s: "-9223372036854775808"}
	}
	// An error is its message.
	if f := x.message(tv.Type); f != nil {
		return x.read(result{f, 0})
	}
	switch e := e.(type) {
	case *ast.BinaryExpr:
		return x.of(given{e: e.X}).and(x.of(given{e: e.Y}))
	case *ast.Ident, *ast.SelectorExpr, *ast.StarExpr, *ast.IndexExpr:
		if o, ok := x.object(e).(*types.Var); ok {
			return x.ofVar(o.Origin(), e)
		}
	case *ast.SliceExpr:
		return x.of(given{e: e.X})
	case *ast.CompositeLit: // a list, a map: its longest element
		var out text
		for _, el := range e.Elts {
			if kv, ok := el.(*ast.KeyValueExpr); ok {
				el = kv.Value
			}
			out = longer(out, x.of(given{e: el}))
		}
		return out
	case *ast.CallExpr:
		return x.ofCall(e, g.i)
	}
	return text{open: "cannot follow " + types.ExprString(e) + " (" + x.at(e) + ")"}
}

// message is the Error method of t, an error the module declares, or nil.
func (x *texts) message(t types.Type) *ast.FuncType {
	if t == nil || types.IsInterface(t) {
		return nil
	}
	m, _, _ := types.LookupFieldOrMethod(t, true, nil, "Error")
	if fn, ok := m.(*types.Func); ok {
		return x.funcs[fn]
	}
	return nil
}

func underlying(t types.Type) types.Type {
	if t == nil {
		return nil
	}
	return t.Underlying()
}

func (x *texts) ofCall(c *ast.CallExpr, i int) text {
	arg := func(i int) text { return x.of(given{e: c.Args[i]}) }
	if x.info.Types[c.Fun].IsType() { // a conversion
		return arg(0)
	}
	name := x.name(c.Fun)
	if l, ok := longest[name]; ok {
		x.used[name] = true
		return text{s: l}
	}
	if _, ok := notOurs[name]; ok {
		x.used[name] = true
		return text{}
	}
	switch name {
	case "event.Named":
		// What it answers is as long as may be, whichever way it said it.
		if say, ok := ast.Unparen(c.Args[2]).(*ast.FuncLit); ok {
			out := x.read(result{say.Type, 0})
			out.s += strings.Repeat(".", max(0, event.ErrorLineMax-len(out.s)))
			return out
		}
	case "strconv.Quote":
		v := arg(0)
		v.s = strconv.Quote(v.s)
		return v
	case "strconv.Itoa", "strconv.FormatInt":
		return text{s: "-9223372036854775808"}
	case "path/filepath.Base", "errors.New", "strings.TrimSpace", "strings.TrimSuffix", "strings.TrimPrefix", "strings.ToLower", "strings.Clone":
		return arg(0)
	case "fmt.Errorf", "fmt.Sprintf":
		f := arg(0)
		parts := strings.Split(f.s, "%")
		out := text{s: parts[0], open: f.open}
		for n, p := range parts[1:] {
			if p == "" || n+1 >= len(c.Args) {
				return text{open: "cannot read the format at " + x.at(c)}
			}
			v := arg(n + 1)
			if p[0] == 'q' {
				v.s = strconv.Quote(v.s)
			}
			out = out.and(v).and(text{s: p[1:]})
		}
		return out
	}
	if id, ok := c.Fun.(*ast.Ident); ok && id.Name == "append" || slices.Contains(picks, name) {
		var out text
		for i := range c.Args {
			out = longer(out, arg(i))
		}
		return out
	}
	if sel, ok := c.Fun.(*ast.SelectorExpr); ok && sel.Sel.Name == "Error" && len(c.Args) == 0 {
		return x.of(given{e: sel.X}) // an error is its message
	}
	fs := x.called(c.Fun, map[types.Object]bool{})
	if len(fs) == 0 {
		return text{open: "cannot see what " + types.ExprString(c.Fun) + " answers (" + x.at(c) + ")"}
	}
	var out text
	for _, f := range fs {
		out = longer(out, x.read(result{f, i}))
	}
	return out
}

// returned are the expressions f returns as result i.
func (x *texts) returned(r result) []given {
	var out []given
	var named []*ast.Ident
	for _, p := range r.f.Results.List {
		named = append(named, p.Names...)
	}
	ast.Inspect(x.bodies[r.f], func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.FuncLit:
			return false
		case *ast.ReturnStmt:
			switch {
			case len(n.Results) == 0 && r.i < len(named):
				out = append(out, given{e: named[r.i]})
			case len(n.Results) == 1 && r.f.Results.NumFields() > 1:
				out = append(out, given{e: n.Results[0], i: r.i})
			case r.i < len(n.Results):
				out = append(out, given{e: n.Results[r.i]})
			}
		}
		return true
	})
	return out
}

// sources are what is put in k, a variable or a function's result.
func (x *texts) sources(k any) (is, after []given) {
	if r, ok := k.(result); ok {
		return x.returned(r), nil
	}
	if u, ok := k.(used); ok {
		return x.reaching(u.o, u.at), nil
	}
	return x.given[k.(types.Object)], x.added[k.(types.Object)]
}

// settle measures every value asked for, and again each that reads one found
// longer, until none is.
func (x *texts) settle() {
	for len(x.due) > 0 {
		k := x.due[0]
		x.due, x.now = x.due[1:], k
		if k == nil {
			continue
		}
		var v text
		is, after := x.sources(k)
		for _, g := range is {
			v = longer(v, x.of(g))
		}
		for _, g := range after {
			if g.e == nil {
				v.open = "it is added to in a loop"
				continue
			}
			v = v.and(x.of(g))
		}
		was := x.value[k]
		if len(v.s) > 1<<11 {
			v = text{s: was.s, open: "it goes into itself, or is over 2 KiB"}
		}
		if v = longer(was, v); v != was {
			x.value[k] = v
			for r := range x.readers[k] {
				if !slices.Contains(x.due, r) {
					x.due = append(x.due, r)
				}
			}
		}
	}
	x.now = nil
}

// sentences are the texts that become a turn's error, each where it is put
// together: what the sinks are given, followed through the variables and the
// functions that only hand it on.
func (x *texts) sentences() []sentence {
	var ends []given
	seen := map[any]bool{}
	var follow func(g given)
	through := func(k any) {
		if seen[k] {
			return
		}
		seen[k] = true
		is, after := x.sources(k)
		if len(after) > 0 {
			return
		}
		for _, g := range is {
			follow(g)
		}
	}
	follow = func(g given) {
		e := ast.Unparen(g.e)
		o := x.object(e)
		name := x.nameOf(o, e)
		if errorFields[name] {
			return // measured where it is written
		}
		if f := x.message(x.info.Types[e].Type); f != nil {
			through(result{f, 0})
			return
		}
		if c, ok := e.(*ast.CallExpr); ok && x.info.Types[e].Value == nil {
			callee := x.name(c.Fun)
			if slices.Contains(picks, callee) {
				for _, a := range c.Args {
					follow(given{e: a})
				}
				return
			}
			_, known := longest[callee]
			_, not := notOurs[callee]
			if sel, ok := c.Fun.(*ast.SelectorExpr); ok && sel.Sel.Name == "Error" && len(c.Args) == 0 && types.IsInterface(x.info.Types[sel.X].Type) {
				follow(given{e: sel.X})
				return
			}
			if fs := x.called(c.Fun, map[types.Object]bool{}); len(fs) > 0 && callee != "event.Named" && !known && !not {
				for _, f := range fs {
					through(result{f, g.i})
				}
				return
			}
		}
		if v, ok := o.(*types.Var); ok {
			_, known := longest[name]
			_, not := notOurs[name]
			if v = v.Origin(); !known && !not && len(x.given[v]) > 0 && len(x.added[v]) == 0 {
				through(x.key(v, e))
				return
			}
		}
		ends = append(ends, g)
	}
	for o := range x.given {
		if n := x.nameOf(o, nil); errorFields[n] || slices.Contains(errorParams, n) {
			through(o)
		}
	}
	for _, f := range x.files {
		if f.Name.Name == "anthropic" || f.Name.Name == "openai" || f.Name.Name == "gemini" || f.Name.Name == "chatcompletions" {
			continue // the vendor's own words, cut where they are read
		}
		ast.Inspect(f, func(n ast.Node) bool {
			l, ok := n.(*ast.CompositeLit)
			if !ok {
				return true
			}
			var kind string
			var errs ast.Expr
			for _, el := range l.Elts {
				if kv, ok := el.(*ast.KeyValueExpr); ok {
					switch types.ExprString(kv.Key) {
					case "Kind":
						kind = types.ExprString(kv.Value)
					case "Error":
						errs = kv.Value
					}
				}
			}
			if errs != nil && slices.Contains(errorEvents, strings.TrimPrefix(kind, "event.")) {
				follow(given{e: errs})
			}
			return true
		})
	}
	for _, g := range ends {
		x.of(g)
	}
	x.settle()
	byAt := map[string]sentence{}
	for _, g := range ends {
		s := sentence{x.at(g.e), x.of(g)}
		byAt[s.at+s.s] = s
	}
	var out []sentence
	for _, s := range byAt {
		out = append(out, s)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].at < out[j].at })
	return out
}
