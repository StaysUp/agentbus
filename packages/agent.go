package packages

// The agent kind: a spec is agents.Fields, as POST /api/v0/agents takes
// them, each value a string or $inputs.<name>.

import (
	"encoding/json"
	"regexp"
	"sort"
	"strings"

	"github.com/staysup/agentbus/agents"
	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/harness"
	"github.com/staysup/agentbus/homefiles"
	"github.com/staysup/agentbus/settings"
)

// agentFields are what an agent package's spec may set. key_env is left to
// the caller: it names where a key is, which is the person's to say.
// files is the one that is no string: the agent's files, path to text, as they
// are (filesOf).
var agentFields = []string{"name", "description", "harness", "access", "model", "mode", "files"}

// filesOf is an agent spec's files: a map of path to text, with no expression.
// It answers the texts, and what an agent keeps of them, checked by the rule of
// every agent's files but the paths its tool takes (agents.CheckField). Absent:
// nil.
func filesOf(p Package) (texts map[string]string, files map[string]homefiles.File, r *Refusal) {
	v, ok := p.Spec["files"]
	if !ok {
		return nil, nil, nil
	}
	m, ok := v.(map[string]any)
	if !ok {
		return nil, nil, refuse("spec.files", "must be a map of each file's path to its text")
	}
	texts, files = make(map[string]string, len(m)), make(map[string]homefiles.File, len(m))
	for k, t := range m {
		text, ok := t.(string)
		if !ok {
			return nil, nil, refuse("spec.files."+k, "must be text")
		}
		if strings.Contains(text, "$inputs") {
			return nil, nil, refuse("spec.files."+k, "takes no $inputs: a file's text is the package's")
		}
		texts[k], files[k] = text, homefiles.FileOf([]byte(text))
	}
	if why := homefiles.CheckFiles(files); why != "" {
		return nil, nil, refuse("spec.files", "%s", why)
	}
	return texts, files, nil
}

// agentRequired are the spec fields an agent package must set, as a string
// or an input: an agent cannot be made without them.
var agentRequired = []string{"name", "harness", "access"}

// exprShape is the one expression a spec value may be: the whole value.
var exprShape = regexp.MustCompile(`^\$inputs\.([a-z][a-z0-9_]{0,63})$`)

// inputOf is the input a spec value names, or "" for a literal. A value
// that holds $inputs but is not the whole expression is refused.
func inputOf(value, field string, in *Inputs) (string, *Refusal) {
	if !strings.Contains(value, "$inputs") && !strings.Contains(value, "${") {
		return "", nil
	}
	m := exprShape.FindStringSubmatch(value)
	if m == nil {
		return "", refuse(field, "$inputs.<name> must be the whole value, and it is the only expression read")
	}
	if in == nil {
		return "", refuse(field, "names input %s, but the package has no inputs", m[1])
	}
	if _, ok := in.Properties[m[1]]; !ok {
		return "", refuse(field, "names input %s, which is not one of inputs.properties", m[1])
	}
	return m[1], nil
}

// checkAgent checks an agent package's spec: its fields, their
// expressions, and agents' own check with a sample value in place of each
// input.
func checkAgent(p Package) *Refusal {
	used := map[string]bool{}
	bound := map[string]string{} // field → input
	for _, k := range sortedKeys(p.Spec) {
		field := "spec." + k
		if k == "key_env" {
			return refuse(field, "a package names no key variable; the caller sends key_env on the create")
		}
		if k == "memory" {
			return refuse(field, "is called files now: each file's path to its text")
		}
		if !contains(agentFields, k) {
			return refuse(field, "is not a field of an agent (%s)", strings.Join(agentFields, ", "))
		}
		if k == "files" {
			if _, _, r := filesOf(p); r != nil {
				return r
			}
			continue
		}
		s, ok := p.Spec[k].(string)
		if !ok {
			return refuse(field, "must be a string, or $inputs.<name>")
		}
		name, r := inputOf(s, field, p.Inputs)
		if r != nil {
			return r
		}
		if name != "" {
			used[name], bound[k] = true, name
		}
	}
	for _, k := range agentRequired {
		if _, ok := p.Spec[k]; !ok {
			return refuse("spec."+k, "is required: a string, or $inputs.<name>")
		}
	}
	if p.Inputs != nil {
		for _, name := range sortedKeysOf(p.Inputs.Properties) {
			if !used[name] {
				return refuse("inputs.properties."+name, "no field of spec uses it")
			}
		}
	}
	f := sample(p, bound)
	_, f.Files, _ = filesOf(p)
	if field, why := agents.CheckField(&f); why != "" {
		if in, ok := bound[field]; ok {
			return refuse("spec."+field, "from $inputs.%s: %s", in, why)
		}
		return refuse("spec."+field, "%s", why)
	}
	return nil
}

// sample is p's agent with a sample in place of each input: its default,
// else its first enum value, else a value that fits the field, so agents'
// check reads the literal fields as they would be on a create.
func sample(p Package, bound map[string]string) agents.Fields {
	vals := map[string]string{}
	open := map[string]bool{} // input fields with no default and no enum
	for k, v := range p.Spec {
		s, _ := v.(string)
		in, isInput := bound[k]
		if !isInput {
			vals[k] = s
			continue
		}
		i := p.Inputs.Properties[in]
		switch {
		case i.Default != nil:
			vals[k] = i.Default.(string)
		case len(i.Enum) > 0:
			vals[k] = i.Enum[0]
		default:
			open[k] = true // filled below
		}
	}
	fill := func(k, v string) {
		if open[k] {
			vals[k] = v
		}
	}
	fill("name", "Example")
	fill("description", "Example.")
	// Direct, a mode a create saves: a package's mode input with no default
	// is filled by the caller, or the create is refused with the words
	// (agents.PackageNoMode).
	fill("mode", settings.ModeDirect)
	fill("model", "example-model")
	// A harness that offers the access, and an access the harness offers.
	// None offers a literal access that names no access: the first harness
	// then stands in, so agents' check refuses the access, not the harness.
	if open["harness"] {
		for _, h := range harness.All() {
			info := h.Info()
			if info.NoModel {
				continue
			}
			if open["harness"] {
				vals["harness"], open["harness"] = info.Name, false
			}
			if vals["access"] != "" && harness.Offers(info, vals["access"]) {
				vals["harness"] = info.Name
				break
			}
		}
	}
	if open["access"] {
		if h, ok := harness.Get(vals["harness"]); ok {
			for _, a := range h.Info().Access {
				if !a.Disabled {
					vals["access"] = a.Kind
					break
				}
			}
		}
	}
	return fieldsOf(vals)
}

// fieldsOf is the agent fields in vals, by their JSON names.
func fieldsOf(vals map[string]string) agents.Fields {
	f := agents.Fields{Name: vals["name"], Harness: vals["harness"], Access: vals["access"], Model: vals["model"], Mode: vals["mode"]}
	if d, ok := vals["description"]; ok {
		f.Description = &d
	}
	return f
}

// Filled is an agent package filled with a caller's inputs.
type Filled struct {
	Fields agents.Fields
	// Inputs names, for each field an input gave, that input.
	Inputs map[string]string
	// Texts are the package's files by path, the bytes of Fields.Files: who
	// makes the agent keeps them first.
	Texts map[string]string
}

// FillAgent is the agent p makes with with, the caller's inputs: each
// $inputs.<name> takes its input's value, else its default; an optional
// input with neither leaves its field out. An input p does not have, one
// that is not a string, one not in its enum, and a required one missing
// are refused with with.<name> named.
func FillAgent(p Package, with map[string]json.RawMessage) (Filled, *Refusal) {
	vals := map[string]string{}
	// By name, so the same create is refused for the same input every time.
	names := make([]string, 0, len(with))
	for name := range with {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		raw := with[name]
		field := "with." + name
		if p.Inputs == nil {
			return Filled{}, refuse(field, "package %s takes no inputs", p.Package)
		}
		i, ok := p.Inputs.Properties[name]
		if !ok {
			return Filled{}, refuse(field, "is not an input of package %s (%s)", p.Package, inputNames(p.Inputs))
		}
		var sp *string
		if json.Unmarshal(raw, &sp) != nil || sp == nil {
			return Filled{}, refuse(field, "must be a string")
		}
		s := *sp
		if i.Enum != nil && !contains(i.Enum, s) {
			return Filled{}, refuse(field, "must be one of %s", strings.Join(i.Enum, ", "))
		}
		vals[name] = s
	}
	if p.Inputs != nil {
		for _, name := range p.Inputs.Required {
			if _, given := vals[name]; !given && p.Inputs.Properties[name].Default == nil {
				return Filled{}, refuse("with."+name, "is required by package %s", p.Package)
			}
		}
		for name, i := range p.Inputs.Properties {
			if _, given := vals[name]; !given && i.Default != nil {
				vals[name] = i.Default.(string)
			}
		}
	}
	out := Filled{Inputs: map[string]string{}}
	spec := map[string]string{}
	for k, v := range p.Spec {
		if k == "files" {
			continue
		}
		s, _ := v.(string)
		m := exprShape.FindStringSubmatch(s)
		if m == nil {
			spec[k] = s
			continue
		}
		if val, ok := vals[m[1]]; ok {
			spec[k] = val
			out.Inputs[k] = m[1]
		}
	}
	out.Fields = fieldsOf(spec)
	out.Texts, out.Fields.Files, _ = filesOf(p)
	return out, nil
}

// InputOf is the input that gives p's spec field, sent or not, "" for none.
func (p Package) InputOf(field string) string {
	s, _ := p.Spec[field].(string)
	if m := exprShape.FindStringSubmatch(s); m != nil {
		return m[1]
	}
	return ""
}

func inputNames(in *Inputs) string {
	names := sortedKeysOf(in.Properties)
	if len(names) == 0 {
		return "it has none"
	}
	return "it has " + strings.Join(names, ", ")
}

func sortedKeysOf(m map[string]PackageInput) []string {
	tmp := make(map[string]any, len(m))
	for k := range m {
		tmp[k] = nil
	}
	return sortedKeys(tmp)
}

// Ref is what a thing made from p keeps as its from. An agent keeps what p
// needs of a machine too, since a later version may need another thing and
// only the current one is in the set. It says so when p came as a file: a name
// alone would read as the package of that name in the set (Set.MadeFrom).
func (p Package) Ref() *event.PackageRef {
	ref := &event.PackageRef{Package: p.Package, Version: p.Version}
	if p.Needs != nil {
		ref.Needs = p.Needs.Runner
	}
	if p.Source == SourceFile {
		ref.Source = p.Source
	}
	return ref
}
