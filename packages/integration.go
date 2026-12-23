package packages

// The integration kind: a spec is integration.Input, the body of
// POST /api/v0/integrations, at any depth a string may be $inputs.<name>,
// the whole value. The package names no secret and no credential: the
// secret is integration/<name>, set by the person in control's store.

import (
	"bytes"
	"encoding/json"
	"errors"
	"maps"
	"sort"
	"strconv"
	"strings"

	"github.com/staysup/agentbus/integration"
)

// checkIntegration checks an integration package's spec: its expressions,
// integration's own check with a sample value in place of each input, and
// then with each value of each enum.
func checkIntegration(p Package) *Refusal {
	used := map[string]bool{}
	if r := walkInputs(p.Spec, "spec", p.Inputs, used); r != nil {
		return r
	}
	if p.Inputs != nil {
		for name := range p.Inputs.Properties {
			if !used[name] {
				return refuse("inputs.properties."+name, "no field of spec uses it")
			}
		}
	}
	vals := map[string]string{}
	if p.Inputs != nil {
		for name, i := range p.Inputs.Properties {
			switch {
			case i.Default != nil:
				vals[name] = *i.Default
			case len(i.Enum) > 0:
				vals[name] = i.Enum[0]
			default:
				vals[name] = "sample" // a required input: some text, as a caller sends
			}
		}
	}
	if _, r := integrationInput(fillTree(p.Spec, vals, nil).(map[string]any), "spec"); r != nil {
		return r
	}
	return checkIntegrationEnums(p, vals)
}

// checkIntegrationEnums refuses an enum value an add can never take: a
// person may pick any of them. Each is tried with the other inputs at vals,
// their samples, but where a sample does not go with it (goWith).
func checkIntegrationEnums(p Package, vals map[string]string) *Refusal {
	if p.Inputs == nil {
		return nil
	}
	by := map[string]string{} // a field -> the input that fills it
	fillTree(p.Spec, vals, by)
	for _, name := range sortedKeysOf(p.Inputs.Properties) {
		for n, value := range p.Inputs.Properties[name].Enum {
			try := maps.Clone(vals)
			try[name] = value
			goWith(p.Inputs, by, try, name)
			if _, r := integrationInput(fillTree(p.Spec, try, nil).(map[string]any), "spec"); r != nil {
				return refuse("inputs.properties."+name+".enum["+strconv.Itoa(n)+"]", "as %s: %s", r.Field, r.Why)
			}
		}
	}
	return nil
}

// goWith gives the inputs beside name values that go with its value in try,
// where they may hold one. Two pairs of fields depend on each other: only
// basic takes a user, and an integration's name and a path's fit one tool
// name together.
func goWith(in *Inputs, by, try map[string]string, name string) {
	value := try[name]
	hold := func(field string, fits func(string) bool) {
		other := by[field]
		if other == "" || other == name || fits(try[other]) {
			return
		}
		i := in.Properties[other]
		offers := i.Enum
		if offers == nil { // any text: one of these fits
			offers = []string{"a", "", integration.AuthBasic, integration.AuthBearer}
		}
		for _, v := range offers {
			if fits(v) {
				try[other] = v
				return
			}
		}
		if i.Default == nil && !contains(in.Required, other) && fits("") {
			delete(try, other) // left out
		}
	}
	short := func(v string) bool { return len(integration.ToolName(value, v)) <= integration.MaxToolName }
	for field, input := range by {
		switch {
		case field == "http.auth" && input == name:
			hold("http.user", func(v string) bool { return (v != "") == (value == integration.AuthBasic) })
		case field == "http.user" && input == name:
			hold("http.auth", func(v string) bool { return (v == integration.AuthBasic) == (value != "") })
		case strings.HasPrefix(field, "http.paths[") && strings.HasSuffix(field, "].name"):
			if input == name {
				hold("name", short)
			} else if by["name"] == name {
				hold(field, short)
			}
		}
	}
}

// walkInputs refuses a string of v that holds $inputs but is not one whole
// expression naming an input, and marks each input used.
func walkInputs(v any, field string, in *Inputs, used map[string]bool) *Refusal {
	switch v := v.(type) {
	case map[string]any:
		for _, k := range sortedKeys(v) {
			if r := walkInputs(v[k], field+"."+k, in, used); r != nil {
				return r
			}
		}
	case []any:
		for i, e := range v {
			if r := walkInputs(e, field+"["+strconv.Itoa(i)+"]", in, used); r != nil {
				return r
			}
		}
	case string:
		name, r := inputOf(v, field, in)
		if r != nil {
			return r
		}
		if name != "" {
			used[name] = true
		}
	}
	return nil
}

// fillTree is v with each whole $inputs.<name> string replaced by its value
// in vals; one with no value is left out of its object (an optional input
// with no default). filled, when set, notes each field an input gave.
func fillTree(v any, vals map[string]string, filled map[string]string) any {
	return fill(v, "spec", vals, filled)
}

func fill(v any, field string, vals map[string]string, filled map[string]string) any {
	switch v := v.(type) {
	case map[string]any:
		out := map[string]any{}
		for k, e := range v {
			if s, ok := e.(string); ok {
				if m := exprShape.FindStringSubmatch(s); m != nil {
					val, has := vals[m[1]]
					if !has {
						continue
					}
					out[k] = val
					if filled != nil {
						filled[strings.TrimPrefix(field+"."+k, "spec.")] = m[1]
					}
					continue
				}
			}
			out[k] = fill(e, field+"."+k, vals, filled)
		}
		return out
	case []any:
		out := make([]any, 0, len(v))
		for i, e := range v {
			out = append(out, fill(e, field+"["+strconv.Itoa(i)+"]", vals, filled))
		}
		return out
	case string:
		if m := exprShape.FindStringSubmatch(v); m != nil {
			if filled != nil {
				filled[strings.TrimPrefix(field, "spec.")] = m[1]
			}
			return vals[m[1]]
		}
	}
	return v
}

// integrationInput reads spec as an integration's create body and checks it.
func integrationInput(spec map[string]any, field string) (integration.Input, *Refusal) {
	b, err := json.Marshal(spec)
	if err != nil {
		return integration.Input{}, refuse(field, "cannot be read as an integration")
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	var in integration.Input
	if err := dec.Decode(&in); err != nil {
		return integration.Input{}, refuse(field, "is not an integration's fields (name, title, mcp, http, git): each with its own fields, mcp.tools a map of tool to kind")
	}
	if _, err := integration.Check(in); err != nil {
		var bad *integration.Invalid
		if errors.As(err, &bad) {
			f := field
			if bad.Field != "" {
				f += "." + bad.Field
			}
			return integration.Input{}, refuse(f, "%s", bad.Why)
		}
		return integration.Input{}, refuse(field, "is not an integration")
	}
	return in, nil
}

// FillIntegration is the integration p makes with with, the caller's inputs,
// checked: each $inputs.<name> takes its input's value, else its default. An
// input p does not have, one that is not a string, one not in its enum, and
// a required one missing are refused with with.<name> named.
func FillIntegration(p Package, with map[string]json.RawMessage) (integration.Input, *Refusal) {
	vals, r := inputValues(p, with)
	if r != nil {
		return integration.Input{}, r
	}
	tree := fillTree(p.Spec, vals, nil).(map[string]any)
	return integrationInput(tree, "spec")
}

// inputValues are the caller's inputs, checked against p's, with the
// defaults of those it left out.
func inputValues(p Package, with map[string]json.RawMessage) (map[string]string, *Refusal) {
	vals := map[string]string{}
	names := make([]string, 0, len(with))
	for name := range with {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		raw := with[name]
		field := "with." + name
		if p.Inputs == nil {
			return nil, refuse(field, "package %s takes no inputs", p.Package)
		}
		i, ok := p.Inputs.Properties[name]
		if !ok {
			return nil, refuse(field, "is not an input of package %s (%s)", p.Package, inputNames(p.Inputs))
		}
		var sp *string
		if json.Unmarshal(raw, &sp) != nil || sp == nil {
			return nil, refuse(field, "must be a string")
		}
		if i.Enum != nil && !contains(i.Enum, *sp) {
			return nil, refuse(field, "must be one of %s", strings.Join(i.Enum, ", "))
		}
		vals[name] = *sp
	}
	if p.Inputs != nil {
		for _, name := range p.Inputs.Required {
			if _, given := vals[name]; !given && p.Inputs.Properties[name].Default == nil {
				return nil, refuse("with."+name, "is required by package %s", p.Package)
			}
		}
		for name, i := range p.Inputs.Properties {
			if _, given := vals[name]; !given && i.Default != nil {
				vals[name] = *i.Default
			}
		}
	}
	return vals, nil
}
