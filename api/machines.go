package api

// Which machines a caller is told of. Every answer that names, counts or looks for machines
// or their folders starts here, and none from the reports themselves:
// TestEveryReadOfMachinesIsLookedAt finds a reader that does not.

import (
	"bytes"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"reflect"
	"slices"
	"sync"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/ids"
	"github.com/staysup/agentbus/policy"
	"github.com/staysup/agentbus/queue"
)

// machineView is the machines there are for a caller: those its own list holds
// (readMachine), and the one its turn runs on. Any other is answered as one that is not
// there. A caller who may list none at all may use any it can name, as it always could
// (has), and is told the name of none but the one its turn runs on. If a line of its names a
// tree, it is told the id of that one alone too (tells). Who changes a machine is answered
// with its row (writeRunner).
type machineView struct {
	c      *caller
	action string // the read that lists them: listRunners, or listFolders for their folders
	list   bool
	own    string
	read   map[string]bool
	named  map[string]bool // the names of those of all it is told of, once asked
}

// machinesFor is c's view by action.
func (a *API) machinesFor(c *caller, action string) (*machineView, error) {
	v := &machineView{c: c, action: action, list: c.keeps(action, every(policy.Machine)), read: map[string]bool{}}
	if c.Turn != "" && c.namesTree() && a.cfg.Queue != nil {
		own, _, err := a.cfg.Queue.TurnMachine(queue.DefaultTeam, c.Turn)
		if err != nil {
			return nil, err
		}
		v.own = own
	}
	return v, c.failed()
}

// has says machine is there for the caller to use.
func (v *machineView) has(machine string) bool {
	return !v.list || machine != "" && machine == v.own || v.reads(machine)
}

// tells says the caller, whose lines name a tree, may be told machine's id: its own list
// shows it, or its turn runs there. Any other caller is told each that is there for it.
func (v *machineView) tells(machine string) bool {
	if v.list || !v.c.namesTree() {
		return v.has(machine)
	}
	return machine != "" && machine == v.own
}

// names says the caller may be told machine's name and what is on it. An answer that goes
// into the record, where others read it, names none.
func (v *machineView) names(machine string) bool { return v.list && !v.c.saved && v.reads(machine) }

func (v *machineView) reads(machine string) bool {
	ok, asked := v.read[machine]
	if !asked {
		ok = v.c.keeps(v.action, v.c.readMachine(ids.MachineID(machine)))
		v.read[machine] = ok
	}
	return ok
}

// told says the caller may be told word, which a field of a row or an event holds for a
// machine: its id, or its name as a person wrote it. Only a line on a tree leaves a machine
// out of a list, so a caller with none is told each, as ever. An id from before 0.7.1, which
// names no machine, is told to no other.
func (v *machineView) told(a *API, word string) bool {
	if word == "" || a.cfg.Queue == nil || !v.c.namesTree() {
		return true
	}
	if queue.ConnectorShape.MatchString(word) {
		return v.tells(word)
	}
	if v.named == nil {
		all, err := a.cfg.Queue.MachineRows(queue.DefaultTeam)
		if err != nil {
			v.c.fail(err)
			return false
		}
		v.named = map[string]bool{}
		for _, r := range all {
			if v.tells(r.MachineID()) {
				v.named[r.Name] = true
			}
		}
	}
	return v.named[word]
}

// rows are those of all that are there for the caller.
func (v *machineView) rows(all []queue.Runner) []queue.Runner {
	return slices.DeleteFunc(slices.Clone(all), func(r queue.Runner) bool { return !v.has(r.MachineID()) })
}

// folders are those of all on a machine that is there for the caller.
func (v *machineView) folders(all []queue.RunnerFolder) []queue.RunnerFolder {
	return slices.DeleteFunc(slices.Clone(all), func(f queue.RunnerFolder) bool { return !v.has(f.Machine) })
}

// listsMachines says c may list machines, some or all: which, machinesFor says.
func listsMachines(c *caller) bool { return !c.saved && c.keeps("listRunners", every(policy.Machine)) }

// noSuchMachine is the answer to a request that names a machine which is not there, by its id.
const noSuchMachine = "no machine has that id; GET /api/v0/runners lists them"

// mayName says why c's request may not name machine, by its id, "" when it may. One that
// control never heard of is refused alike only where a line on a tree could hide one: to
// any other caller it is a machine that has not reported yet, as ever.
func (a *API) mayName(c *caller, machine string) (why string, err error) {
	if machine == "" || a.cfg.Queue == nil || !c.namesTree() {
		return "", nil
	}
	v, err := a.machinesFor(c, "listRunners")
	if err != nil || !v.list {
		return "", err
	}
	all, err := a.cfg.Queue.MachineRows(queue.DefaultTeam)
	if err == nil {
		err = c.failed()
	}
	if err != nil || slices.ContainsFunc(v.rows(all), func(r queue.Runner) bool { return r.MachineID() == machine }) {
		return "", err
	}
	return noSuchMachine, nil
}

// namesMachine is mayName for a request: false once it has answered why not.
func (a *API) namesMachine(w http.ResponseWriter, c *caller, machine string) bool {
	switch why, err := a.mayName(c, machine); {
	case err != nil:
		a.internal(w)
	case why != "":
		writeError(w, http.StatusBadRequest, why)
	default:
		return true
	}
	return false
}

// namesMachine says f names a machine, by its tag.
func namesMachine(f reflect.StructField) bool {
	kind, _, _ := named(f)
	return kind == "machine"
}

// machines is the view each machine an answer or an event names is asked of.
func (r *eventReader) machines() *machineView {
	if r.view == nil {
		view, err := r.a.machinesFor(r.c, "listRunners")
		if err != nil {
			r.c.fail(err)
			return &machineView{c: r.c, list: true, read: map[string]bool{}, named: map[string]bool{}} // none is there
		}
		r.view = view
	}
	return r.view
}

// machine says the caller may be told word, a machine's id or name.
func (r *eventReader) machine(word string) bool {
	return word == "" || r.all || !r.c.namesTree() || r.machines().told(r.a, word)
}

// machineFields are how the JSON of an event starts each field that names a machine.
var machineFields = func() (out [][]byte) {
	var look func(ty reflect.Type, seen map[reflect.Type]bool)
	look = func(ty reflect.Type, seen map[reflect.Type]bool) {
		for ty.Kind() == reflect.Pointer || ty.Kind() == reflect.Slice {
			ty = ty.Elem()
		}
		if ty.Kind() != reflect.Struct || seen[ty] {
			return
		}
		seen[ty] = true
		for i := range ty.NumField() {
			if f := ty.Field(i); namesMachine(f) {
				out = append(out, []byte(`"`+jsonName(f)+`":"`))
			} else {
				look(f.Type, seen)
			}
		}
	}
	look(reflect.TypeFor[event.Event](), map[reflect.Type]bool{})
	return out
}()

// mayNameMachine says data, an event, may name a machine that is not there for the caller.
func (r *eventReader) mayNameMachine(data []byte) bool {
	return !r.all && r.c.namesTree() && (bytes.Contains(data, []byte("was removed")) ||
		slices.ContainsFunc(machineFields, func(f []byte) bool { return bytes.Contains(data, f) }))
}

// removedTold is text, why turn did not run or go on, as the caller is told it: a sentence
// that names a removed machine names it to who may know that machine. A caller with no line
// on a tree is told it, as ever. of is who wrote it: what a turn or a service said is theirs,
// whatever it reads like.
func (r *eventReader) removedTold(text string, of *event.ErrorOf, turn string) string {
	if of.Content() || r.all || !r.c.namesTree() || !queue.NamesRemoved(text) {
		return text
	}
	if turn != "" && r.a.cfg.Queue != nil {
		on, err := r.a.cfg.Queue.FixedMachines(queue.DefaultTeam, []string{turn})
		if err != nil {
			r.c.fail(err)
		} else if m := on[turn]; m != "" && r.machines().names(m) {
			return text
		}
	}
	return queue.UnnamedRemoved(text)
}

// hideRemoved is removedTold of e's error.
func (r *eventReader) hideRemoved(e *event.Event) {
	if text := r.removedTold(e.Error, e.ErrorOf, e.Turn); text != e.Error {
		r.sent["error"] = text
	}
}

// whyRefused is queue.Refused as c is told it: the refusal for a removed machine names the
// machine to who may know it.
func (a *API) whyRefused(c *caller, err error) (why string, status int) {
	why, status = queue.Refused(err)
	var removed *queue.RunnerRemovedError
	if errors.As(err, &removed) && c.namesTree() && !a.seenBy(c).machines().names(removed.ID) {
		why = queue.UnnamedRemoved(why)
	}
	return why, status
}

// telling is the writer of each answer to a caller, whichever route it is of and however it
// writes: so no route asks for itself, and none can forget. writeJSON leaves each machine
// that is not there for the caller out of what it sends (tell). And once a read of who made
// something has failed (caller.failed), whatever was decided by it is not sent: the answer
// is 500, or the server error the route gave itself.
//
// A route writes its headers to own, which starts as what stood before it ran. They reach the
// connection's header only as an answer that is sent begins. As its route ends, what trailers
// are read from is the route's once more, or nothing when sight failed by then. So nothing
// follows a read that failed, whenever it is set and however it is held.
type telling struct {
	http.ResponseWriter
	r         *eventReader
	own       http.Header
	sent, cut bool
}

func (t *telling) Header() http.Header { return t.own }

// giveHeaders makes the connection's header h.
func (t *telling) giveHeaders(h http.Header) {
	clear(t.ResponseWriter.Header())
	maps.Copy(t.ResponseWriter.Header(), h)
}

func (t *telling) WriteHeader(status int) {
	if t.sent {
		return
	}
	if status < http.StatusOK && status != http.StatusSwitchingProtocols { // ahead of the answer
		if t.r.c.failed() == nil {
			before := t.ResponseWriter.Header().Clone()
			t.giveHeaders(t.own)
			t.ResponseWriter.WriteHeader(status)
			t.giveHeaders(before)
		}
		return
	}
	t.sent = true
	if t.cut = status < http.StatusInternalServerError && t.r.c.failed() != nil; !t.cut {
		t.giveHeaders(t.own)
		t.ResponseWriter.WriteHeader(status)
		return
	}
	t.ResponseWriter.Header().Set("Content-Type", "application/json")
	t.ResponseWriter.WriteHeader(http.StatusInternalServerError)
	_ = json.NewEncoder(t.ResponseWriter).Encode(Error{Error: "internal"})
}

func (t *telling) Write(b []byte) (int, error) {
	t.WriteHeader(http.StatusOK)
	if t.cut {
		return len(b), nil
	}
	return t.ResponseWriter.Write(b)
}

// FlushError begins the answer as Write does, so none is sent by a flush alone.
func (t *telling) FlushError() error {
	t.WriteHeader(http.StatusOK)
	return http.NewResponseController(t.ResponseWriter).Flush()
}

// end is called as the route ends. An answer it wrote nothing of is sent as 200. Its trailers
// go with it, unless sight failed.
func (t *telling) end() {
	t.WriteHeader(http.StatusOK)
	if t.r.c.failed() != nil {
		t.own = nil
	}
	t.giveHeaders(t.own)
}

// Unwrap lets http.NewResponseController reach the connection.
func (t *telling) Unwrap() http.ResponseWriter { return t.ResponseWriter }

// beneath is the writer a request came with.
func beneath(w http.ResponseWriter) http.ResponseWriter {
	if t, ok := w.(*telling); ok {
		return t.ResponseWriter
	}
	return w
}

// tellingTo is w for an answer to r's caller.
func (a *API) tellingTo(w http.ResponseWriter, r *http.Request) *telling {
	return a.tellingFor(w, callerOf(r))
}

func (a *API) tellingFor(w http.ResponseWriter, c *caller) *telling {
	return &telling{ResponseWriter: w, r: a.seenBy(c), own: w.Header().Clone()}
}

// tell is v, an answer, less each machine it names that is not there for the caller, which
// only a line on a tree can leave out. v itself is left as it is: what was read may be kept.
func (r *eventReader) tell(v any) any {
	if v == nil || !r.c.namesTree() || r.all || !holdsMachine(reflect.TypeOf(v)) {
		return v
	}
	out := reflect.New(reflect.TypeOf(v)).Elem()
	out.Set(reflect.ValueOf(v))
	r.hideMachines(out)
	return out.Interface()
}

// hideMachines is tell in v, which can be set. What v points to is copied first.
func (r *eventReader) hideMachines(v reflect.Value) {
	if !holdsMachine(v.Type()) {
		return
	}
	switch v.Kind() {
	case reflect.Pointer:
		if !v.IsNil() {
			to := reflect.New(v.Type().Elem())
			to.Elem().Set(v.Elem())
			r.hideMachines(to.Elem())
			v.Set(to)
		}
	case reflect.Interface:
		if !v.IsNil() {
			to := reflect.New(v.Elem().Type()).Elem()
			to.Set(v.Elem())
			r.hideMachines(to)
			v.Set(to)
		}
	case reflect.Slice:
		if !v.IsNil() {
			to := reflect.MakeSlice(v.Type(), v.Len(), v.Len())
			reflect.Copy(to, v)
			for i := range to.Len() {
				r.hideMachines(to.Index(i))
			}
			v.Set(to)
		}
	case reflect.Array:
		for i := range v.Len() {
			r.hideMachines(v.Index(i))
		}
	case reflect.Map:
		if !v.IsNil() {
			to := reflect.MakeMapWithSize(v.Type(), v.Len())
			for it := v.MapRange(); it.Next(); {
				x := reflect.New(v.Type().Elem()).Elem()
				x.Set(it.Value())
				r.hideMachines(x)
				to.SetMapIndex(it.Key(), x)
			}
			v.Set(to)
		}
	case reflect.Struct:
		for i := range v.NumField() {
			f, in := v.Type().Field(i), v.Field(i)
			switch {
			case !f.IsExported() && !f.Anonymous:
			case namesMachine(f):
				if !r.machine(in.String()) {
					in.SetZero()
				}
			case in.CanSet() || f.Anonymous && f.Type.Kind() == reflect.Struct:
				r.hideMachines(in)
			}
		}
	}
}

// machineTypes says, by type, whether a value of it can hold a field that names a machine,
// or an any that might.
var machineTypes sync.Map

func holdsMachine(ty reflect.Type) bool {
	has, ok := machineTypes.Load(ty)
	if !ok {
		has = typeHas(ty, func(ty reflect.Type) bool {
			if ty.Kind() != reflect.Struct {
				return ty.Kind() == reflect.Interface
			}
			for i := range ty.NumField() {
				if namesMachine(ty.Field(i)) {
					return true
				}
			}
			return false
		}, map[reflect.Type]bool{})
		machineTypes.Store(ty, has)
	}
	return has.(bool)
}
