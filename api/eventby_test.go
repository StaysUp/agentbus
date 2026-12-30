package api

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/policy"
	"github.com/staysup/agentbus/run"
)

// byPaths are the JSON paths of every by (an *event.By of that name: who did
// it) an event can carry, found in event.Event's type, so a new one is held as
// soon as it is declared. A by in a list or a map could not be left out by its
// path (resent): that fails here. A note's from (context.added) is no by: it
// is who sent the message, which the text the agent got names too.
func byPaths(t *testing.T) []string {
	t.Helper()
	byType := reflect.TypeFor[*event.By]()
	var out []string
	var find func(typ reflect.Type, at string, inList bool)
	find = func(typ reflect.Type, at string, inList bool) {
		switch typ.Kind() {
		case reflect.Pointer:
			if typ == byType {
				if !strings.HasSuffix("."+at, ".by.") {
					return
				}
				if inList {
					t.Fatalf("a by in a list or a map, at %s: who did it could not be left out", at)
				}
				out = append(out, strings.TrimSuffix(at, "."))
				return
			}
			find(typ.Elem(), at, inList)
		case reflect.Slice, reflect.Array, reflect.Map:
			find(typ.Elem(), at, true)
		case reflect.Struct:
			for i := range typ.NumField() {
				f := typ.Field(i)
				name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
				if !f.IsExported() || name == "-" {
					continue
				}
				if f.Anonymous && name == "" {
					find(f.Type, at, inList)
					continue
				}
				if name == "" {
					name = f.Name
				}
				find(f.Type, at+name+".", inList)
			}
		}
	}
	find(reflect.TypeFor[event.Event](), "", false)
	return out
}

// withBy is e with by at the JSON path, made on the way.
func withBy(e event.Event, path string, by *event.By) event.Event {
	v := reflect.ValueOf(&e).Elem()
	names := strings.Split(path, ".")
	for i, name := range names {
		f := fieldOf(v, name)
		if i == len(names)-1 {
			f.Set(reflect.ValueOf(by))
			break
		}
		if f.Kind() == reflect.Pointer {
			if f.IsNil() {
				f.Set(reflect.New(f.Type().Elem()))
			}
			f = f.Elem()
		}
		v = f
	}
	return e
}

func fieldOf(v reflect.Value, name string) reflect.Value {
	for i := range v.NumField() {
		if n, _, _ := strings.Cut(v.Type().Field(i).Tag.Get("json"), ","); n == name {
			return v.Field(i)
		}
	}
	panic("no field " + name)
}

// told is what the JSON object data holds at path, or nil.
func toldAt(t *testing.T, data []byte, path string) any {
	t.Helper()
	var v any
	if err := json.Unmarshal(data, &v); err != nil {
		t.Fatal(err)
	}
	for name := range strings.SplitSeq(path, ".") {
		m, _ := v.(map[string]any)
		if v = m[name]; v == nil {
			return nil
		}
	}
	return v
}

// Who did something (by) is told only to a reader who may read each thing it
// names (the key, the session and turn, the agent), on every event that carries
// one, of any kind, at any depth: one rule. The event itself is served all the
// same. secret.set and secret.removed told it to whoever might list secrets,
// as runner.label_set did not (byLabel). The kinds and the places of a by are
// found here, not listed, so a new one is held as soon as it is made.
func TestWhoDidItIsToldAsTheyAreRead(t *testing.T) {
	t.Parallel()
	x := newSessionRuleEnv(t)
	hidden := keyWith(t, x.env, token, "hidden key", "")
	shown := keyWith(t, x.env, token, "shown key", "")
	unread := []*event.By{
		{Kind: event.ByPerson, KeyID: hidden.ID, KeyName: hidden.Name},
		{Kind: event.ByAgent, Session: x.s2, Turn: x.t2},
		{Kind: event.ByAgent, Session: x.s1, Turn: x.t1, Agent: "a_00000000000000dd"},
	}
	read := &event.By{Kind: event.ByPerson, KeyID: shown.ID, KeyName: shown.Name}
	root := policy.Root()
	reader := &caller{Grant: run.KeyGrant("own_x", "key_00000000000000aa", "k", []policy.Link{{Key: "root", Spec: &root}, {Key: "k", Spec: &policy.Spec{Forbid: []policy.Rule{
		{Action: "getKey", On: "Key::" + hidden.Name}, {Action: "read", On: "Session::" + x.s2}, {Action: "read", On: "Agent::**"}}}}}), limits: noLimits{}}
	paths := byPaths(t)
	if len(paths) < 2 {
		t.Fatalf("found the by of %v only", paths)
	}
	// An event of each kind as its guard needs it to be read: what it names is
	// what the reader may read.
	filled := func(kind event.Kind, session string) event.Event {
		return event.Event{ID: "evt_by", Kind: kind, Session: session, JobSession: x.s1, Turn: x.t1, Workspace: x.ws1,
			KeyID: shown.ID, KeyName: shown.Name, Sessions: []string{x.s1}, Runner: "con_00000000000000cc", Label: "gpu",
			On: &event.On{ID: "on_1"}, Automation: &event.Automation{ID: "au_1", Name: "nightly"},
			Origin: &event.Origin{Kind: event.OriginAsked, Session: x.s1}}
	}
	for _, k := range event.Kinds {
		for _, session := range []string{"", x.s1} {
			for _, path := range paths {
				serve := func(by *event.By) ([]byte, bool) {
					data, err := json.Marshal(withBy(filled(k.Kind, session), path, by))
					if err != nil {
						t.Fatal(err)
					}
					return x.api.eventsFor(reader, "streamEvents").serves(data)
				}
				out, ok := serve(read)
				if !ok {
					if session != "" || eventGuards[k.Kind] == nil || reflect.ValueOf(eventGuards[k.Kind]).Pointer() == reflect.ValueOf(ofASession).Pointer() {
						continue // of a session only, asked with one
					}
					t.Errorf("%s with no session: not served with a by its reader may read; fill what its guard asks for", k.Kind)
					continue
				}
				if toldAt(t, out, path) == nil {
					t.Errorf("%s, session %q: %s left out, which its reader may read", k.Kind, session, path)
				}
				for _, by := range unread {
					if out, ok := serve(by); ok && toldAt(t, out, path) != nil {
						t.Errorf("%s, session %q: %s told %+v to a reader who may not read it", k.Kind, session, path, *by)
					}
				}
			}
		}
	}
}
