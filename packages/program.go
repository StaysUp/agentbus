package packages

// The program kind: a spec is triggers, each a saved turn request and the one
// thing that starts it (DESIGN_programs.md, section 2). It holds no steps, no
// conditions and no code. A value is a literal or one of two references:
// $inputs.<name>, filled once, as the program is added, and $call.<name>,
// filled at each call of a call trigger. One reader (reader) reads the file by
// itself, for the check, and with an adder's values, for the plan.
//
// A program is written by an agent, so it is held to limits: a file is at most
// MaxSize, with at most MaxTriggers triggers and MaxProgramAgents agents, and a
// prompt with its inputs filled in is at most run.MaxPrompt, and all of them
// together at most MaxPrompts.

import (
	"encoding/json"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/staysup/agentbus/agents"
	"github.com/staysup/agentbus/run"
	"github.com/staysup/agentbus/schedule"
	"github.com/staysup/agentbus/toolreg"
)

const (
	// MaxTriggers bounds a program's triggers.
	MaxTriggers = 32
	// MaxProgramAgents bounds the agents a program names in needs.agents.
	MaxProgramAgents = 32
	// MaxPrompts bounds a program's prompts together, with their inputs filled
	// in, in bytes: a short file can name one long input in each.
	MaxPrompts = 2 << 20
	// MaxTurnMinutes is the longest timeout_minutes of POST /api/v0/turns.
	MaxTurnMinutes = 240
	// maxFolder bounds a folder's name, as POST /api/v0/turns does.
	maxFolder = 255
)

// EventTurnCompleted is the one event a trigger may name.
const EventTurnCompleted = "turn.completed"

// Program is a program package with its inputs filled in. A $call reference
// stays as written: a call fills it.
type Program struct {
	Triggers []Trigger // by name
}

// Trigger is one trigger: exactly one of Every, Cron, Event and Call is set.
type Trigger struct {
	Name       string
	Every      string
	Cron       string
	Timezone   string
	Event      string
	Filter     *Filter
	Call       *Call
	Turn       map[string]any // the fields of POST /api/v0/turns
	OneSession bool
	ReplyTo    string
}

// Filter is which events an event trigger fires on: each field given matches
// exactly.
type Filter struct {
	Agent   string        `json:"agent,omitempty" doc:"The agent whose turn ended."`
	Session string        `json:"session,omitempty" doc:"The session whose turn ended."`
	Origin  *OriginFilter `json:"origin,omitempty" doc:"What started the turn that ended."`
}

// OriginFilter is a filter on what started a turn.
type OriginFilter struct {
	Kind    string `json:"kind,omitempty" doc:"key, asked, result, retry or on."`
	Program string `json:"program,omitempty" doc:"The program whose trigger started it. Absent, with trigger: this program."`
	Trigger string `json:"trigger,omitempty" doc:"The trigger that started it."`
}

// Call is what a call trigger's tool shows its caller.
type Call struct {
	Description string
	Inputs      map[string]any
}

// Agent is the agent t's turn starts, or $call.<name>.
func (t Trigger) Agent() string { s, _ := t.Turn["agent"].(string); return s }

var (
	triggerKinds  = []string{"every", "cron", "event", "call"}
	triggerFields = append(slices.Clone(triggerKinds), "timezone", "filter", "turn", "one_session", "reply_to")
	turnFields    = []string{"agent", "prompt", "model", "timeout_minutes", "session", "report", "folder"}
	originKinds   = []string{"key", "asked", "result", "retry", "on"}
	reports       = []string{"done", "every", "none"}

	// refShape is a reference as a whole value; refInText one inside a
	// prompt; refStart anything that starts as one.
	refShape  = regexp.MustCompile(`^\$(inputs|call)\.([a-z][a-z0-9_]{0,63})$`)
	refInText = regexp.MustCompile(`\{\$(inputs|call)\.([a-z][a-z0-9_]{0,63})\}`)
	refStart  = regexp.MustCompile(`\$(inputs|call)\.`)

	// sessionShape is a session's id, as the API takes it.
	sessionShape = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)
)

// checkProgram checks a program package's file by itself: each input at its
// default, and one with none as not known yet.
func checkProgram(p Package) *Refusal {
	for i, u := range p.Uses {
		if !strings.HasPrefix(u, KindIntegration+"/") {
			return refuse("uses["+strconv.Itoa(i)+"]", "a program uses integrations only, each as integration/<name>; its agents go under needs.agents")
		}
	}
	vals := map[string]string{}
	if p.Inputs != nil {
		for _, name := range sortedKeysOf(p.Inputs.Properties) {
			if d := p.Inputs.Properties[name].Default; d != nil {
				if refStart.MatchString(*d) {
					return refuse("inputs.properties."+name+".default", "is a value, so it holds no reference")
				}
				vals[name] = *d
			}
		}
	}
	r := &reader{p: p, vals: vals, used: map[string]bool{}}
	if _, bad := r.program(); bad != nil {
		return bad
	}
	if p.Inputs != nil {
		for _, name := range sortedKeysOf(p.Inputs.Properties) {
			if !r.used[name] {
				return refuse("inputs.properties."+name, "no field of spec uses it")
			}
		}
	}
	return nil
}

// FillProgram is program package p with with, the adder's inputs, in place. An
// optional input with no value leaves its field out, and is empty text inside a
// prompt. A refusal names with.<name> where an input gave the value.
func FillProgram(p Package, with map[string]json.RawMessage) (Program, *Refusal) {
	if p.Kind != KindProgram {
		return Program{}, refuse("kind", "is %s; a program's file has kind program", p.Kind)
	}
	vals, bad := inputValues(p, with)
	if bad != nil {
		return Program{}, bad
	}
	for _, name := range sortedNames(vals) {
		// Filled in, it would be read as a reference at a call.
		if refStart.MatchString(vals[name]) {
			return Program{}, refuse("with."+name, "is a value, so it holds no reference ($inputs. or $call.)")
		}
	}
	return (&reader{p: p, vals: vals, adding: true, used: map[string]bool{}}).program()
}

// reader reads a program's spec.
type reader struct {
	p    Package
	vals map[string]string // the inputs' values
	// adding says vals are the adder's, so an input not in it has no value.
	// Else the file is read by itself, and such an input is not known yet.
	adding bool
	used   map[string]bool
	names  map[string]any // the triggers, by name
	// prompts counts the bytes of the prompts filled so far.
	prompts int
}

// value is a field's value as r reads it.
type value struct {
	s     string // the literal, the input's value, or the $call reference
	given bool   // the field is there, with a value or one not known yet
	known bool   // s is the value itself
	sure  bool   // it has a value every time: no adder or caller can leave it out
	input string // the input it comes from
}

// open says v is an input the file, checked by itself, does not know yet.
func (v value) open() bool { return v.input != "" && v.given && !v.known }

func (r *reader) program() (Program, *Refusal) {
	for _, k := range sortedKeys(r.p.Spec) {
		if k != "triggers" {
			return Program{}, refuse("spec."+k, "is not a field of a program: spec holds triggers and nothing else")
		}
	}
	m, _ := r.p.Spec["triggers"].(map[string]any)
	switch {
	case len(m) == 0:
		return Program{}, refuse("spec.triggers", "is required: one or more triggers by name, each with one of %s, and turn", strings.Join(triggerKinds, ", "))
	case len(m) > MaxTriggers:
		return Program{}, refuse("spec.triggers", "holds %d triggers; a program has at most %d", len(m), MaxTriggers)
	}
	r.names = m
	var out Program
	for _, name := range sortedKeys(m) {
		field := "spec.triggers." + name
		if !NameShape.MatchString(name) {
			return Program{}, refuse(field, "a trigger's name is a lowercase letter, then up to 63 lowercase letters, digits and underscores")
		}
		tm, ok := m[name].(map[string]any)
		if !ok {
			return Program{}, refuse(field, "must be an object with one of %s, and turn", strings.Join(triggerKinds, ", "))
		}
		t, bad := r.trigger(name, field, tm)
		if bad != nil {
			return Program{}, bad
		}
		out.Triggers = append(out.Triggers, t)
	}
	return out, nil
}

func (r *reader) trigger(name, field string, m map[string]any) (Trigger, *Refusal) {
	t := Trigger{Name: name}
	var kinds []string
	for _, k := range triggerKinds {
		if _, ok := m[k]; ok {
			kinds = append(kinds, k)
		}
	}
	for _, k := range sortedKeys(m) {
		if !contains(triggerFields, k) {
			return t, refuse(field+"."+k, "is not a field of a trigger (%s)", strings.Join(triggerFields, ", "))
		}
	}
	switch len(kinds) {
	case 0:
		return t, refuse(field, "says nothing that starts it: give one of %s", strings.Join(triggerKinds, ", "))
	case 1:
	default:
		return t, refuse(field, "has %s: keep one, and make another trigger for the other", strings.Join(kinds, " and "))
	}
	kind := kinds[0]
	for _, x := range [][2]string{{"filter", "event"}, {"timezone", "cron"}} {
		if _, ok := m[x[0]]; ok && kind != x[1] {
			return t, refuse(field+"."+x[0], "goes with %s only, and this trigger has %s", x[1], kind)
		}
	}
	var bad *Refusal
	switch kind {
	case "every":
		if t.Every, bad = r.must(m, "every", field, schedule.EveryWhy); bad != nil {
			return t, bad
		}
	case "cron":
		if t.Cron, bad = r.must(m, "cron", field, schedule.CronWhy); bad != nil {
			return t, bad
		}
		if _, ok := m["timezone"]; !ok {
			return t, refuse(field+".timezone", "%s", schedule.ZoneWhy(""))
		}
		if t.Timezone, bad = r.must(m, "timezone", field, schedule.ZoneWhy); bad != nil {
			return t, bad
		}
	case "event":
		if t.Event, bad = r.must(m, "event", field, oneOf(EventTurnCompleted)); bad != nil {
			return t, bad
		}
		if t.Filter, bad = r.filter(name, field+".filter", m["filter"]); bad != nil {
			return t, bad
		}
	case "call":
		if t.Call, bad = callOf(name, field, m["call"]); bad != nil {
			return t, bad
		}
		for _, k := range []string{"one_session", "reply_to"} {
			if _, ok := m[k]; ok {
				return t, refuse(field+"."+k, "goes with every, cron and event only: a call's caller names the session and gets the reply")
			}
		}
	}
	if v, ok := m["one_session"]; ok {
		if t.OneSession, ok = v.(bool); !ok {
			return t, refuse(field+".one_session", "must be true or false")
		}
	}
	reply, bad := r.may(m, "reply_to", field, nil, sessionWhy)
	if bad != nil {
		return t, bad
	}
	t.ReplyTo = reply.s
	got := map[string]value{"one_session": {sure: t.OneSession}}
	if t.Turn, bad = r.turn(field+".turn", m["turn"], t.Call, got); bad == nil {
		bad = r.together(field, got)
	}
	return t, bad
}

// apart are the fields of a trigger that cannot stand together, two and two,
// each with why. A refusal names the first.
var apart = [][3]string{
	{"one_session", "turn.session", "one_session keeps a session of its own, and turn.session names another: leave one of them out"},
	{"turn.folder", "turn.session", "turn.folder opens a new session, and turn.session names one that exists: leave one of them out"},
	{"turn.report", "turn.session", "turn.report is set as a session opens, and turn.session names one that exists: leave one of them out"},
}

// together refuses a trigger where two fields that cannot stand together both
// have a value every time (value.sure). got are its fields' values. A field an
// optional input or argument may leave out is no conflict in the file: it is one
// once both have a value, and then the refusal names that input.
func (r *reader) together(field string, got map[string]value) *Refusal {
	for _, x := range apart {
		a, b := got[x[0]], got[x[1]]
		if !a.sure || !b.sure {
			continue
		}
		for _, v := range []value{a, b} {
			if r.adding && v.input != "" && !r.hasAlways(v.input) {
				return r.wrong(v, field+"."+x[0], x[2])
			}
		}
		return refuse(field+"."+x[0], "%s", x[2])
	}
	return nil
}

// hasAlways says every adder gives input name a value: it is required or has a
// default.
func (r *reader) hasAlways(name string) bool {
	return r.p.Inputs.Properties[name].Default != nil || contains(r.p.Inputs.Required, name)
}

// turn reads a trigger's turn, and notes in got the value of each field that may
// be left out, as turn.<name>.
func (r *reader) turn(field string, v any, call *Call, got map[string]value) (map[string]any, *Refusal) {
	m, ok := v.(map[string]any)
	if !ok {
		return nil, refuse(field, "is required: the turn to start, an object with agent and prompt")
	}
	for _, k := range sortedKeys(m) {
		if !contains(turnFields, k) {
			return nil, refuse(field+"."+k, "is not a field of a trigger's turn (%s)", strings.Join(turnFields, ", "))
		}
	}
	out := map[string]any{}
	agent, bad := r.always(m, "agent", field, call, "an agent's name, listed in needs.agents")
	if bad != nil {
		return nil, bad
	}
	if agent.known && (r.p.Needs == nil || !contains(r.p.Needs.Agents, agent.s)) {
		return nil, r.wrong(agent, field+".agent", quoted(agent.s)+" is not in needs.agents: list it there, by its exact name")
	}
	out["agent"] = agent.s
	if out["prompt"], bad = r.prompt(m, field, call); bad != nil {
		return nil, bad
	}
	for _, f := range []struct {
		name string
		why  func(string) string
	}{
		{"model", func(s string) string {
			if !run.ModelShape.MatchString(s) {
				return "must match " + run.ModelShape.String()
			}
			return ""
		}},
		{"session", sessionWhy},
		{"report", oneOf(reports...)},
		{"folder", func(s string) string {
			if len(s) > maxFolder || strings.ContainsAny(s, "/\x00") {
				return "must be a folder's name as GET /api/v0/folders lists it, 1 to 255 bytes with no / in it"
			}
			return ""
		}},
	} {
		v, bad := r.may(m, f.name, field, call, f.why)
		if bad != nil {
			return nil, bad
		}
		if v.given {
			out[f.name] = v.s
		}
		got["turn."+f.name] = v
	}
	minutes, given, bad := r.minutes(m, field, call)
	if given {
		out["timeout_minutes"] = minutes
	}
	return out, bad
}

// minutes is a turn's timeout_minutes: a whole number, or a reference.
func (r *reader) minutes(m map[string]any, field string, call *Call) (any, bool, *Refusal) {
	const why = "must be a whole number from 1 to 240"
	raw, ok := m["timeout_minutes"]
	if !ok {
		return nil, false, nil
	}
	v := value{given: true, known: true}
	n, isInt := raw.(int)
	if !isInt {
		s, _ := raw.(string)
		if !refShape.MatchString(s) {
			return nil, false, refuse(field+".timeout_minutes", why)
		}
		var bad *Refusal
		if v, bad = r.read(s, field+".timeout_minutes", call, "integer"); bad != nil || !v.given || !v.known {
			return v.s, v.given, bad
		}
		n, _ = strconv.Atoi(v.s) // an input is text; 0 is refused below
	}
	if n < 1 || n > MaxTurnMinutes {
		return nil, false, r.wrong(v, field+".timeout_minutes", why)
	}
	return n, true, nil
}

// prompt is a turn's prompt, with each {$inputs.<name>} in it filled.
func (r *reader) prompt(m map[string]any, field string, call *Call) (string, *Refusal) {
	text, _ := m["prompt"].(string)
	field += ".prompt"
	if refShape.MatchString(text) || strings.TrimSpace(text) == "" {
		v, bad := r.always(m, "prompt", strings.TrimSuffix(field, ".prompt"), call, "what the agent is asked to do")
		if bad == nil && v.known && !run.PromptOK(v.s) {
			bad = r.wrong(v, field, "must be at most 256 KiB, with no NUL byte")
		}
		if bad == nil && !v.open() {
			bad = r.room(field, len(v.s))
			r.prompts += len(v.s)
		}
		return v.s, bad
	}
	if refStart.MatchString(refInText.ReplaceAllString(text, "")) {
		return "", refuse(field, "holds $inputs. or $call. outside braces: inside a prompt a reference is {$inputs.<name>} or {$call.<name>}")
	}
	var b strings.Builder
	// Each piece is counted before it is added: a short file can name one long
	// value many times. An input not known yet stands in b as written, and
	// counts for nothing: its value may be shorter, or none.
	open := 0
	add := func(s string) *Refusal {
		n := b.Len() - open + len(s)
		if n > run.MaxPrompt {
			return refuse(field, promptWhy)
		}
		if bad := r.room(field, n); bad != nil {
			return bad
		}
		b.WriteString(s)
		return nil
	}
	at := 0
	for _, loc := range refInText.FindAllStringSubmatchIndex(text, -1) {
		if bad := add(text[at:loc[0]]); bad != nil {
			return "", bad
		}
		at = loc[1]
		v, bad := r.read(text[loc[0]+1:loc[1]-1], field, call, "")
		if bad != nil {
			return "", bad
		}
		piece := ""
		if v.open() {
			b.WriteString(text[loc[0]:loc[1]])
			open += loc[1] - loc[0]
		} else if v.known {
			piece = v.s
		} else if v.given {
			piece = text[loc[0]:loc[1]]
		}
		if bad := add(piece); bad != nil {
			return "", bad
		}
	}
	if bad := add(text[at:]); bad != nil {
		return "", bad
	}
	if b.Len() == 0 || strings.Contains(b.String(), "\x00") {
		return "", refuse(field, promptWhy)
	}
	r.prompts += b.Len() - open
	return b.String(), nil
}

const promptWhy = "with its inputs filled in, must be from 1 byte to 256 KiB, with no NUL byte"

// room refuses the prompt at field once n bytes of it and the prompts before it
// are over MaxPrompts.
func (r *reader) room(field string, n int) *Refusal {
	if r.prompts+n > MaxPrompts {
		return refuse(field, "makes the program's prompts, with their inputs filled in, more than 2 MiB together: shorten them or an input they name")
	}
	return nil
}

func (r *reader) filter(self, field string, v any) (*Filter, *Refusal) {
	const how = "give one or more of agent, session and origin, such as {origin: {trigger: monday}}"
	m, ok := v.(map[string]any)
	if !ok || len(m) == 0 {
		return nil, refuse(field, "is required and not empty, or every turn would start this one: "+how)
	}
	for _, k := range sortedKeys(m) {
		if k != "agent" && k != "session" && k != "origin" {
			return nil, refuse(field+"."+k, "is not a field of a filter: "+how)
		}
	}
	var f Filter
	var bad *Refusal
	if _, ok := m["agent"]; ok {
		if f.Agent, bad = r.must(m, "agent", field, agentWhy); bad != nil {
			return nil, bad
		}
	}
	if _, ok := m["session"]; ok {
		if f.Session, bad = r.must(m, "session", field, sessionWhy); bad != nil {
			return nil, bad
		}
	}
	ov, ok := m["origin"]
	if !ok {
		return &f, nil
	}
	field += ".origin"
	om, ok := ov.(map[string]any)
	if !ok || len(om) == 0 {
		return nil, refuse(field, "must be an object with one or more of kind, program and trigger")
	}
	f.Origin = &OriginFilter{}
	for _, k := range sortedKeys(om) {
		switch k {
		case "kind":
			f.Origin.Kind, bad = r.must(om, k, field, oneOf(originKinds...))
		case "program":
			f.Origin.Program, bad = r.must(om, k, field, nameWhy)
		case "trigger":
			_, other := om["program"]
			f.Origin.Trigger, bad = r.must(om, k, field, func(s string) string {
				_, here := r.names[s]
				switch {
				case other:
					return nameWhy(s)
				case !here:
					return quoted(s) + " is not a trigger of this program (" + strings.Join(sortedKeys(r.names), ", ") + "); for another program's, give program too"
				case s == self:
					return "is this trigger itself, which never fires on its own work: name another"
				}
				return ""
			})
		default:
			bad = refuse(field+"."+k, "is not a field of origin (kind, program, trigger)")
		}
		if bad != nil {
			return nil, bad
		}
	}
	if k := f.Origin.Kind; k != "" && k != "on" && refShape.FindString(k) == "" && (f.Origin.Program != "" || f.Origin.Trigger != "") {
		return nil, refuse(field+".kind", "is %s, and a turn a trigger started is of kind on: leave kind out", k)
	}
	return &f, nil
}

// callOf reads a call trigger's call, by the tool registry's own check: the
// trigger is a tool of its name.
func callOf(name, field string, v any) (*Call, *Refusal) {
	if !toolreg.NameOK(name) {
		return nil, refuse(field, "a call trigger's name is its tool's: <verb>_<noun>, in lower case letters, such as ask_agent")
	}
	field += ".call"
	m, ok := v.(map[string]any)
	if !ok {
		return nil, refuse(field, "must be an object with description and inputs")
	}
	for _, k := range sortedKeys(m) {
		if k != "description" && k != "inputs" {
			return nil, refuse(field+"."+k, "is not a field of call (description, inputs)")
		}
	}
	c := &Call{}
	c.Description, _ = m["description"].(string)
	switch {
	case strings.TrimSpace(c.Description) == "":
		return nil, refuse(field+".description", "is required: what the tool does, written for a model")
	case refStart.MatchString(c.Description):
		return nil, refuse(field+".description", "is read as it is, so it holds no reference")
	}
	c.Inputs, _ = m["inputs"].(map[string]any)
	t := toolreg.Tool{Name: name, Description: c.Description, Inputs: c.Inputs, Run: toolreg.Run{Kind: toolreg.RunAPI, Method: "POST", Path: "/api/v0/turns", Body: true}}
	if why := toolreg.Check(&t); why != "" {
		return nil, refuse(field+".inputs", "%s", why)
	}
	return c, nil
}

// must is m's text k, a field that is there and never left out, checked by why.
func (r *reader) must(m map[string]any, k, field string, why func(string) string) (string, *Refusal) {
	v, bad := r.always(m, k, field, nil, "it cannot be left out")
	if bad == nil && v.known {
		if w := why(v.s); w != "" {
			bad = r.wrong(v, field+"."+k, w)
		}
	}
	return v.s, bad
}

// always is m's text k, refused when it is not there or an input or a call may
// leave it out. what says what the field is.
func (r *reader) always(m map[string]any, k, field string, call *Call, what string) (value, *Refusal) {
	field += "." + k
	s, ok := m[k].(string)
	if !ok || strings.TrimSpace(s) == "" {
		return value{}, refuse(field, "is required, as text: "+what)
	}
	v, bad := r.read(s, field, call, "string")
	if bad != nil {
		return v, bad
	}
	if ref := refShape.FindStringSubmatch(s); ref != nil && ref[1] == "call" {
		if !v.sure {
			return v, refuse(field, "cannot be left out, so %s must be in the call's inputs.required", ref[2])
		}
	}
	if v.input != "" && !r.hasAlways(v.input) {
		return v, refuse("inputs.properties."+v.input, "must be required or have a default: %s takes its value and cannot be left out", field)
	}
	return v, nil
}

// may is m's text k, which may be left out, checked by why.
func (r *reader) may(m map[string]any, k, field string, call *Call, why func(string) string) (value, *Refusal) {
	raw, ok := m[k]
	if !ok {
		return value{}, nil
	}
	s, ok := raw.(string)
	if !ok || s == "" {
		return value{}, refuse(field+"."+k, "must be text, not empty; leave it out for none")
	}
	v, bad := r.read(s, field+"."+k, call, "string")
	if bad == nil && v.known {
		if w := why(v.s); w != "" {
			bad = r.wrong(v, field+"."+k, w)
		}
	}
	return v, bad
}

// read is the text s of field: a literal, or a reference as the whole of it.
// typ is the type a call's input must have there, "" for any that reads as
// text.
func (r *reader) read(s, field string, call *Call, typ string) (value, *Refusal) {
	ref := refShape.FindStringSubmatch(s)
	if ref == nil {
		if refStart.MatchString(s) {
			return value{}, refuse(field, "a reference is the whole value, $inputs.<name> or $call.<name>; only a prompt holds one among other text")
		}
		return value{s: s, given: true, known: true, sure: true}, nil
	}
	name := ref[2]
	if ref[1] == "call" {
		if call == nil {
			return value{}, refuse(field, "$call.%s is an argument of a call, so only the turn of a call trigger may use it; use $inputs.<name>", name)
		}
		props, _ := call.Inputs["properties"].(map[string]any)
		in, ok := props[name].(map[string]any)
		if !ok {
			return value{}, refuse(field, "names $call.%s, which is not one of the call's inputs.properties", name)
		}
		got, _ := in["type"].(string)
		if typ != "" && got != typ || typ == "" && !contains([]string{"string", "integer", "number", "boolean"}, got) {
			want := typ
			if want == "" {
				want = "string, integer, number or boolean"
			}
			return value{}, refuse(field, "takes $call.%s, whose type in the call's inputs must be %s", name, want)
		}
		required, _ := call.Inputs["required"].([]any)
		return value{s: s, given: true, sure: slices.Contains(required, any(name))}, nil
	}
	if r.p.Inputs == nil {
		return value{}, refuse(field, "names input %s, but the package has no inputs", name)
	}
	if _, ok := r.p.Inputs.Properties[name]; !ok {
		return value{}, refuse(field, "names input %s, which is not one of inputs.properties", name)
	}
	r.used[name] = true
	val, has := r.vals[name]
	v := value{s: val, given: has || !r.adding, known: has, sure: has || !r.adding && r.hasAlways(name), input: name}
	if !has && !r.adding {
		v.s = s
	}
	if has && val == "" && typ != "" {
		return v, r.wrong(v, field, "must not be empty")
	}
	return v, nil
}

// wrong refuses v, the value of field, by the input that gave it, if one did.
func (r *reader) wrong(v value, field, why string) *Refusal {
	switch {
	case v.input == "":
		return refuse(field, "%s", why)
	case r.adding:
		return refuse("with."+v.input, "%s (for %s)", why, field)
	}
	return refuse("inputs.properties."+v.input+".default", "%s (for %s)", why, field)
}

// agentNeeds reads needs.agents.
func agentNeeds(v any) ([]string, *Refusal) {
	list, ok := v.([]any)
	if !ok || len(list) == 0 || len(list) > MaxProgramAgents {
		return nil, refuse("needs.agents", "must be a list of 1 to %d agents' names", MaxProgramAgents)
	}
	var out []string
	for i, e := range list {
		field := "needs.agents[" + strconv.Itoa(i) + "]"
		s, ok := e.(string)
		if !ok {
			return nil, refuse(field, "must be an agent's name")
		}
		if why := agentWhy(s); why != "" {
			return nil, refuse(field, "%s", why)
		}
		if refStart.MatchString(s) {
			return nil, refuse(field, "takes no reference: a program's agents are named in its file")
		}
		if contains(out, s) {
			return nil, refuse(field, "%s is listed twice", quoted(s))
		}
		out = append(out, s)
	}
	return out, nil
}

// agentWhy says what is wrong with s as an agent's name in a program, or "". The
// program's key gets a line on each agent it starts, so a name a line would read
// as another one, or as a pattern, is refused.
func agentWhy(s string) string {
	switch {
	case agents.NameWhy(s) != "" || strings.TrimSpace(s) != s || strings.ContainsFunc(s, func(r rune) bool { return !unicode.IsPrint(r) }):
		return "must be an agent's name: 1 to 100 bytes on one line, with no space at either end and no invisible character"
	case strings.Contains(s, "*") || len(s) > 1 && s[0] == '"' && s[len(s)-1] == '"':
		return "holds * or stands in quotes, which a key's line reads as something else: a program cannot name this agent"
	}
	return ""
}

func sessionWhy(s string) string {
	if !sessionShape.MatchString(s) {
		return "must be a session's id, " + sessionShape.String()
	}
	return ""
}

func nameWhy(s string) string {
	if !NameShape.MatchString(s) {
		return "must be a lowercase letter, then up to 63 lowercase letters, digits and underscores"
	}
	return ""
}

func oneOf(words ...string) func(string) string {
	return func(s string) string {
		if !contains(words, s) {
			return "must be " + strings.Join(words, ", ")
		}
		return ""
	}
}

// When says in words what starts t, for a person who reads the plan.
func (t Trigger) When() string {
	switch {
	case t.Every != "":
		return schedule.EveryWords(t.Every)
	case t.Cron != "":
		return schedule.CronWords(t.Cron) + ", " + t.Timezone
	case t.Event != "":
		out := "when a turn ends"
		if t.Filter.Agent != "" {
			out = "when a turn of " + t.Filter.Agent + " ends"
		}
		if t.Filter.Session != "" {
			out += ", in session " + t.Filter.Session
		}
		if o := t.Filter.Origin; o != nil {
			switch {
			case o.Trigger != "" && o.Program != "":
				out += ", started by the trigger " + o.Trigger + " of the program " + o.Program
			case o.Trigger != "":
				out += ", started by the trigger " + o.Trigger
			case o.Program != "":
				out += ", started by the program " + o.Program
			case o.Kind != "":
				out += ", started by origin " + o.Kind
			}
		}
		return out
	}
	return "when it is called"
}

// quoted is s in quotes, or a word for one too long to repeat.
func quoted(s string) string {
	if len(s) > agents.MaxName {
		return "the name given"
	}
	return strconv.Quote(s)
}

func sortedNames(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}
