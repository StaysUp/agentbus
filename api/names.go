package api

// What an answer names, and who is told. A field that names a thing says so where
// it is declared, by its tag names (event.Automation says how it is written), and
// shows is the one place that asks for them: an event of an on or an automation as
// the record holds it, and the API's views of ons, automations and runs. What the
// thing itself is about, the automation of a run or the session an on delivers to,
// its route or its event's guard has asked before.

import (
	"net/http"
	"reflect"
	"strings"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/ids"
)

// named reads f's tag: the kind of what it names, the field that names it when f
// itself does not, and whether f alone is left out for who may not read that. The
// kind reason is of why something failed, whose Kept is beside it.
func named(f reflect.StructField) (kind, by string, leave bool) {
	kind, opt, _ := strings.Cut(f.Tag.Get("names"), ",")
	kind, by, _ = strings.Cut(kind, ":")
	return kind, by, opt == "leave"
}

// shows says the caller may be told v, a pointer to a struct: it may read each
// thing v names. A field tagged leave that names one it may not read is taken out
// of v in place, and of a list the items that do, and a reason is told as it may be
// (reason); r.sent says which, by its path from v. A session or a turn is asked by action, which reads
// the like of v in that session.
func (r *eventReader) shows(v any, action string) bool {
	return r.all || r.walk(reflect.ValueOf(v), action, "")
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
	for i := range v.NumField() {
		f := v.Type().Field(i)
		if !f.IsExported() && !f.Anonymous { // the fields of an embedded one are sent
			continue
		}
		in := v.Field(i)
		if isBy(f) { // who did it, by its one rule
			if !in.IsNil() && !r.readsBy(in.Interface().(*event.By)) {
				in.SetZero()
				r.sent[at+jsonName(f)] = nil
			}
			continue
		}
		kind, by, leave := named(f)
		reads := func(x reflect.Value) bool { return x.Len() == 0 || r.names(kind, x.String(), action) }
		ok := true
		switch {
		case kind == "" && f.Anonymous:
			ok = r.walk(in, action, at)
		case kind == "":
			ok = r.walk(in, action, at+jsonName(f)+".")
		case kind == "reason":
			in.SetString(r.reason(in.String(), v.FieldByName("Kept").Interface().(kept)))
		case in.Kind() == reflect.Pointer: // named by a field of its own
			ok = in.IsNil() || reads(in.Elem().FieldByName(by))
		case by != "":
			ok = in.Len() == 0 || reads(v.FieldByName(by))
		case in.Kind() != reflect.Slice:
			ok = reads(in)
		case leave:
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
		default:
			for i := 0; ok && i < in.Len(); i++ {
				ok = reads(in.Index(i))
			}
		}
		if ok {
			continue
		}
		if !leave {
			return false
		}
		in.SetZero()
		r.sent[at+jsonName(f)] = nil
	}
	return true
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
// caller may not be told (readsBy); r.sent says which, by its path from v.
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
		case f.Anonymous && jsonName(f) == "":
			r.hideBy(in, at)
		default:
			r.hideBy(in, at+jsonName(f)+".")
		}
	}
}

// nameKinds are the kinds of thing a tag may name. ran is the automation a run was of,
// by the run. automation and agent are of a name alone, which may be used again: what
// goes with the name is never tagged so (TestEveryNameSaysWhatItNames).
var nameKinds = []string{"session", "turn", "run", "ran", "automation", "agent", "key"}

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
	if text == "" || r.all || k.key != "" && (k.key == ownKey(r.c) || (k.automation == "" || r.c.readsAdded(k.automation)) && r.key(k.key, "")) {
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
		return r.agentCalled(value)
	case "key": // the caller's own it knows
		return value == ownKey(r.c) || r.key(value, "")
	}
	return false
}

// writeShown answers with v, a pointer to an answer that holds a view of an on, an
// automation or a run, as c is shown it (shows). Each such answer is written here.
func (a *API) writeShown(w http.ResponseWriter, c *caller, status int, v any, action string) {
	if !a.seenBy(c).shows(v, action) {
		a.internal(w) // what it is about was asked before, and is read again here
		return
	}
	encodeJSON(w, status, v, true)
}
