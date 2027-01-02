package api

// What an answer names, and who is told. A field that names a thing says so where
// it is declared, by its tag names (event.Automation says how it is written), and
// shows is the one place that asks for them: an event of an on or an automation as
// the record holds it, and the API's views (viewed). Whether the caller's lines let it
// do what it asks with the thing itself, its route or its event's guard has asked before.

import (
	"net/http"
	"reflect"
	"strings"
	"sync"

	"github.com/staysup/agentbus/agents"
	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/ids"
	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/store"
)

// named reads f's tag: the kind of what it names, the field that names it when f
// itself does not, and whether f alone is left out for who may not read that. The
// kind reason is of why something failed, whose Kept is beside it.
func named(f reflect.StructField) (kind, by string, leave bool) {
	kind, opt, _ := strings.Cut(f.Tag.Get("names"), ",")
	kind, by, _ = strings.Cut(kind, ":")
	return kind, by, opt == "leave"
}

// viewed is on each view of a thing a key made, and of a machine, as the field Viewed. What
// makes the view says of what it is (viewOf). shows alone sets asked, once it has asked
// whether the caller sees that thing, and may read all the view names. No answer goes out
// with a view that was not asked for (writeJSON), nor with a thing itself where its view
// should be (rawThings). So a route that forgets to ask answers nothing, instead of too
// much. The route asks its caller's lines, for the act it is: here only sight is asked of
// the thing itself.
//
// It holds for the types that have a Viewed and those in rawThings, and no others. A turn,
// a session and a cost are asked by their own routes, which
// TestNoRouteTellsOfAnothersThings drives, each one of the table.
type viewed struct {
	of    any
	asked bool
}

// viewOf is of a view of the thing of: an agent, a workspace, an on, an automation, or,
// with its Run, a run, each as sightOf knows it, or everyones.
func viewOf(of any) viewed { return viewed{of: of} }

// everyones is what no key's sight hides: a machine (openShared).
type everyones struct{}

// sightOf says the caller sees the thing a view is of. One that says nothing it knows is
// seen by nobody, the root too.
func (r *eventReader) sightOf(of any) bool {
	switch of := of.(type) {
	case everyones:
		return true
	case ids.AgentID:
		return r.c.sees(r.c.agent(of))
	case *event.Automation:
		if of.Run != "" {
			return r.c.sees(r.c.run(of))
		}
		return r.c.sees(r.c.automation(of))
	case queue.On:
		return r.seesOn(of)
	case ids.WorkspaceID:
		in, known := r.inside[string(of)]
		if !known {
			var err error
			if in, err = r.a.cfg.Store.SessionsIn(of); err != nil {
				r.c.fail(err)
				return false
			}
		}
		return r.c.seesWorkspace(in)
	}
	return false
}

var viewedType = reflect.TypeFor[viewed]()

// rawThings are the things themselves, as the queue, the record and the agents hold them,
// each of which has a view: none is an answer. One is let through inside its own view
// alone, embedded in it.
var rawThings = map[reflect.Type]bool{
	reflect.TypeFor[store.Workspace](): true,
	reflect.TypeFor[queue.On]():        true,
	reflect.TypeFor[queue.Runner]():    true,
	reflect.TypeFor[agents.Agent]():    true,
	reflect.TypeFor[automation]():      true,
}

// isView says a value of ty is asked for before it is sent.
func isView(ty reflect.Type) bool { return ty == viewedType || rawThings[ty] }

// views says, by type, whether a value of it can hold a view, or an any that might.
var views sync.Map

func holdsView(ty reflect.Type) bool {
	has, ok := views.Load(ty)
	if !ok {
		has = typeHas(ty, func(ty reflect.Type) bool { return isView(ty) || ty.Kind() == reflect.Interface }, map[reflect.Type]bool{})
		views.Store(ty, has)
	}
	return has.(bool)
}

// typeHas says ty, or a type a value of it holds, is one.
func typeHas(ty reflect.Type, is func(reflect.Type) bool, seen map[reflect.Type]bool) bool {
	if is(ty) {
		return true
	}
	if seen[ty] {
		return false
	}
	seen[ty] = true
	switch ty.Kind() {
	case reflect.Pointer, reflect.Slice, reflect.Array, reflect.Map:
		return typeHas(ty.Elem(), is, seen)
	case reflect.Struct:
		for i := range ty.NumField() {
			if typeHas(ty.Field(i).Type, is, seen) {
				return true
			}
		}
	}
	return false
}

// unasked is the type of the first view in v, in an any too, whose caller was not asked,
// "" for none.
func unasked(v reflect.Value) string {
	if !v.IsValid() || !holdsView(v.Type()) {
		return ""
	}
	switch v.Kind() {
	case reflect.Pointer, reflect.Interface:
		return unasked(v.Elem())
	case reflect.Slice, reflect.Array:
		for i := range v.Len() {
			if name := unasked(v.Index(i)); name != "" {
				return name
			}
		}
	case reflect.Map:
		for it := v.MapRange(); it.Next(); {
			if name := unasked(it.Value()); name != "" {
				return name
			}
		}
	case reflect.Struct:
		if rawThings[v.Type()] {
			return v.Type().String()
		}
		stamp := stampOf(v)
		if stamp.IsValid() && !stamp.FieldByName("asked").Bool() {
			return v.Type().Name()
		}
		for i := range v.NumField() {
			f := v.Type().Field(i)
			if f.Type == viewedType || stamp.IsValid() && f.Anonymous && rawThings[f.Type] {
				continue
			}
			if name := unasked(v.Field(i)); name != "" {
				return name
			}
		}
	}
	return ""
}

// stampOf is the Viewed of v, a struct, the zero Value when it has none of its own.
func stampOf(v reflect.Value) reflect.Value {
	for i := range v.NumField() {
		if v.Type().Field(i).Type == viewedType {
			return v.Field(i)
		}
	}
	return reflect.Value{}
}

// shows says the caller may be told v, a pointer to a struct: it sees what each view in v
// is of (viewed), and may read each thing v names. A field tagged leave that names one it may not read is taken out
// of v in place, and of a list the items that do, and a reason is told as it may be
// (reason); r.sent says which, by its path from v. A session or a turn is asked by action, which reads
// the like of v in that session.
func (r *eventReader) shows(v any, action string) bool {
	return r.walk(reflect.ValueOf(v), action, "")
}

func (r *eventReader) walk(v reflect.Value, action, at string) bool {
	switch v.Kind() {
	case reflect.Pointer:
		return v.IsNil() || r.walk(v.Elem(), action, at)
	case reflect.Slice:
		if v.Type().Elem().Kind() == reflect.Uint8 {
			return true
		}
		for i := range v.Len() {
			if !r.walk(v.Index(i), action, at) {
				return false
			}
		}
		return true
	case reflect.Struct:
	default:
		return true
	}
	stamp := stampOf(v)
	if stamp.IsValid() && !r.sightOf(stamp.Interface().(viewed).of) {
		return false
	}
	for i := range v.NumField() {
		f := v.Type().Field(i)
		if f.Type == viewedType {
			continue
		}
		if !f.IsExported() && !f.Anonymous { // the fields of an embedded one are sent
			continue
		}
		in := v.Field(i)
		if isBy(f) { // who did it, by its one rule
			if !in.IsNil() && !r.all && !r.readsBy(in.Interface().(*event.By)) {
				in.SetZero()
				r.sent[at+jsonName(f)] = nil
			}
			continue
		}
		kind, by, leave := named(f)
		if kind == "machine" || kind == "event" { // told as the answer is written (tell), or the event (hideBy, tellIDs)
			continue
		}
		reads := func(x reflect.Value) bool { return r.all || r.reads(f, x, action) }
		ok := true
		switch {
		case kind == "" && f.Anonymous:
			ok = r.walk(in, action, at)
		case kind == "":
			ok = r.walk(in, action, at+jsonName(f)+".")
		case kind == "reason":
			in.SetString(r.reason(in.String(), v.FieldByName("Kept").Interface().(kept)))
		case in.Kind() == reflect.Slice && leave:
			kept := reflect.MakeSlice(in.Type(), 0, in.Len())
			for i := range in.Len() {
				if reads(in.Index(i)) {
					kept = reflect.Append(kept, in.Index(i))
				}
			}
			if kept.Len() > 0 && kept.Len() < in.Len() {
				r.sent[at+jsonName(f)] = kept.Interface()
			} else if kept.Len() == 0 && in.Len() > 0 {
				r.sent[at+jsonName(f)] = nil
			}
			in.Set(kept)
		case in.Kind() == reflect.Pointer: // named by a field of its own
			ok = in.IsNil() || reads(in)
		case by != "":
			ok = in.Len() == 0 || reads(v.FieldByName(by))
		case in.Kind() != reflect.Slice:
			ok = reads(in)
		default:
			for i := 0; ok && i < in.Len(); i++ {
				ok = reads(in.Index(i))
			}
		}
		if ok {
			r.hideOrigin(f, in, at)
			continue
		}
		if !leave {
			return false
		}
		in.SetZero()
		r.sent[at+jsonName(f)] = nil
	}
	if stamp.IsValid() {
		stamp.Set(reflect.ValueOf(viewed{of: stamp.Interface().(viewed).of, asked: true}))
	}
	return true
}

// reads says the caller reads what x, the value of field f or one of its list, names: by
// a name, by an id, whose type says so, or, of a struct, by its field that f's tag says.
func (r *eventReader) reads(f reflect.StructField, x reflect.Value, action string) bool {
	kind, by, _ := named(f)
	if x.Kind() == reflect.Pointer {
		x = x.Elem()
	}
	if x.Kind() == reflect.Struct {
		if folder, ok := x.Interface().(queue.RunnerFolder); ok {
			return r.folder(folder.Machine, folder.Ref)
		}
		x = x.FieldByName(by)
	}
	if x.Len() == 0 {
		return true
	}
	if id, ok := x.Interface().(ids.AgentID); ok {
		return r.agent(id)
	}
	if kind == "workspace" {
		return r.sightOf(ids.WorkspaceID(x.String()))
	}
	return r.names(kind, x.String(), action)
}

// folder says the caller may be told of folder ref on machine: how far it reaches.
func (r *eventReader) folder(machine, ref string) bool {
	if r.reach == nil {
		reach, err := r.c.limits.machines(r.a)
		if err != nil {
			r.c.fail(err) // not a folder out of reach: the answer is that it cannot be read
			return false
		}
		r.reach = &reach
	}
	return r.reach.folder(machine, ref)
}

// isBy says f is a by: who did what its event records (event.By).
func isBy(f reflect.StructField) bool {
	return f.Type == reflect.TypeFor[*event.By]() && jsonName(f) == "by"
}

// readsBy says the caller may be told who did something: it reads each thing
// by names, its key, its session and turn (as getTurn reads them) and its
// agent. It is the one rule for every by: of each event, at any depth
// (hideBy), and of each view shows tells.
func (r *eventReader) readsBy(by *event.By) bool {
	return r.walk(reflect.ValueOf(by).Elem(), "getTurn", "")
}

// hideBy takes out of v, a struct or a pointer to one, each by at any depth the
// caller may not be told (readsBy), and of each origin and from what it may not
// (origin.go), and each machine that is not there for it (machines.go); r.sent says which, by its path from v.
func (r *eventReader) hideBy(v reflect.Value, at string) {
	if v.Kind() == reflect.Pointer {
		if v.IsNil() {
			return
		}
		v = v.Elem()
	}
	if v.Kind() != reflect.Struct {
		return
	}
	for i := range v.NumField() {
		f, in := v.Type().Field(i), v.Field(i)
		switch {
		case !f.IsExported() && !f.Anonymous:
		case isBy(f):
			if !in.IsNil() && !r.readsBy(in.Interface().(*event.By)) {
				in.SetZero()
				r.sent[at+jsonName(f)] = nil
			}
		case namesMachine(f):
			if !r.machine(in.String()) {
				in.SetZero()
				r.sent[at+jsonName(f)] = nil
			}
		case r.hideOrigin(f, in, at):
		case f.Anonymous && jsonName(f) == "":
			r.hideBy(in, at)
		default:
			r.hideBy(in, at+jsonName(f)+".")
		}
	}
}

// nameKinds are the kinds of thing a tag may name. ran is the automation a run was of,
// by the run. automation and agent are of a name alone, which may be used again: what
// goes with the name is never tagged so (TestEveryNameSaysWhatItNames). An agent told by
// its id is of a field typed ids.AgentID, and is asked by that.
var nameKinds = []string{"session", "turn", "run", "ran", "automation", "agent", "key", "folder", "workspace", "machine", "event"}

// kept is what decides who is told a reason that was kept: who wrote it (nil: before
// 0.7.6, AgentBus), and the key the run or the start acted with and its automation,
// by its id, "" for a timer's.
type kept struct {
	of         *event.ErrorOf
	key        string
	automation ids.AutomationID
}

// told are what stands for a reason of AgentBus's own for who may not read it.
var told = map[string]string{
	event.WhyNotAllowed: "a call was not allowed",
	event.WhyNotFound:   "something it needs was not found",
	event.WhyFull:       "AgentBus was full",
	event.WhyRefused:    "it was refused",
	event.WhyStopped:    "it was stopped",
	event.WhyFailed:     "it could not go on",
}

// reason is text, why something failed, as the caller is told it: whole or not at
// all, for a view and an event alike. What a turn or a service said is content.
// AgentBus's own is for who may read the automation and the key, and for that key.
func (r *eventReader) reason(text string, k kept) string {
	if k.of.Content() {
		return text
	}
	why := event.WhyFailed
	if k.of != nil && k.of.Author == event.ErrorAgentBus && told[k.of.Kind] != "" {
		why = k.of.Kind
	}
	if r.c.namesTree() && !r.all && queue.NamesRemoved(text) {
		text = queue.UnnamedRemoved(text) // which machine it was is not kept with a reason
	}
	if text == "" || r.all || k.key != "" && (k.key == ownKey(r.c) || (k.automation == "" || r.c.readsAdded(k.automation)) && r.key(k.key)) {
		return text
	}
	return told[why] + "; your key may not read the details"
}

// names says the caller reads the thing of kind that value names.
func (r *eventReader) names(kind, value, action string) bool {
	switch kind {
	case "session":
		return r.c.keepsIn(action, value)
	case "turn":
		return r.turn(action, value)
	case "run":
		return r.run(value)
	case "ran":
		return r.ran(value)
	case "automation":
		return r.automation(value)
	case "agent":
		return r.c.readsAgentName(value, false)
	case "machine":
		return r.machine(value)
	case "key": // the caller's own it knows
		return value == ownKey(r.c) || r.key(value)
	}
	return false
}

// writeShown answers with v, a pointer to an answer that holds a view (viewed), as c is
// shown it (shows).
func (a *API) writeShown(w http.ResponseWriter, c *caller, status int, v any, action string) {
	if !a.seenBy(c).shows(v, action) || c.failed() != nil {
		a.internal(w) // what it is about was asked before, and is read again here
		return
	}
	writeJSON(w, status, v)
}
