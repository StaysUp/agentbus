package packages

// The policy kind: a spec is a policy's rules, policy.Spec: allow, forbid
// and budget (DESIGN_policy_on_keys.md, section 3). An input fills a rule's
// on, the whole value, such as "on": "$inputs.tools"; never an entry of
// except, so a caller never chooses what a forbid skips. Nothing decides by
// a policy package yet.

import (
	"embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"regexp"
	"strings"

	"github.com/staysup/agentbus/agents"
	"github.com/staysup/agentbus/policy"
	"github.com/staysup/agentbus/run"
	"github.com/staysup/agentbus/toolreg"
)

// The policy presets the framework carries, in the registry's layout:
// presets/policies/<name>.yaml.
//
//go:embed presets
var presetFiles embed.FS

// presetNames are the policy presets every build carries, in the order the
// design names them.
var presetNames = []string{"default", "read_only", "builder", "poster", "organiser"}

// Presets are the names of the policy presets every build carries, a copy.
// default is the one the core names: what a key or an agent gets when
// nothing is chosen (a later slice). A packed policy of the same name
// replaces one (Load).
func Presets() []string { return append([]string(nil), presetNames...) }

// presets is the presets folder, laid out as the registry is.
func presets() fs.FS {
	sub, err := fs.Sub(presetFiles, "presets")
	if err != nil {
		panic("packages: the presets are not embedded")
	}
	return sub
}

// inputAt is where a policy's spec may hold $inputs.<name>: a rule's on.
var inputAt = regexp.MustCompile(`^(allow|forbid)\[\d+\]\.on$`)

// sampleResource stands in for a required input with no default or enum
// when the spec is checked: a resource of a known type.
const sampleResource = "Tool::sample_tool"

// idShape is the shape of the ids a policy names as Session::, Turn::,
// Workspace:: and Key:: resources: the API's path id (api.sessionID, which a
// test there holds equal).
var idShape = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// IDShape is idShape's text, for that test.
func IDShape() string { return idShape.String() }

// ResourceName is each resource type's own check of a whole name
// (policy.NameCheck): a saved agent's name for Agent (agents.NameWhy, so
// "Agy Reviewer" passes), a tool's for Tool (toolreg.NameOK, an
// integration's tools too), a model's for Model (run.ModelShape, so / and :
// pass), and the API's id for Session, Turn, Workspace and Key.
func ResourceName(typ, name string) string {
	switch typ {
	case "Agent":
		return agents.NameWhy(name)
	case "Tool":
		if !toolreg.NameOK(name) {
			return "a tool's name is lower case words joined by _, such as github_create_pull_request"
		}
	case "Model":
		if !run.ModelShape.MatchString(name) {
			return "a model's name must match " + run.ModelShape.String()
		}
	case "Session", "Turn", "Workspace", "Key":
		if !idShape.MatchString(name) {
			return "an id is 1 to 64 letters, digits, _ and -"
		}
	}
	return ""
}

// checkPolicy checks a policy package's spec: where its expressions are,
// that each input it uses always has a value, and policy's own check with
// each value an input can take in its place: its default, each value of its
// enum, or a sample when any resource may be given.
func checkPolicy(p Package) *Refusal {
	used := map[string]bool{}
	if r := walkInputs(p.Spec, "spec", p.Inputs, used); r != nil {
		return r
	}
	if r := inputsOnlyAt(p.Spec, "spec"); r != nil {
		return r
	}
	vals := map[string]string{}
	var props []string
	if p.Inputs != nil {
		props = sortedKeysOf(p.Inputs.Properties)
	}
	for _, name := range props {
		i := p.Inputs.Properties[name]
		field := "inputs.properties." + name
		if !used[name] {
			return refuse(field, "no field of spec uses it")
		}
		// An input left out leaves its on out of the rule, which then
		// matches any resource: an allow would widen. So each has a value.
		switch {
		case i.Default != nil:
			vals[name] = *i.Default
		case !contains(p.Inputs.Required, name):
			return refuse(field, "a policy's input must be required or have a default: left out, its rule would match any resource")
		case len(i.Enum) > 0:
			vals[name] = i.Enum[0]
		default:
			vals[name] = sampleResource
		}
	}
	try := func(vals map[string]string, input, field string) *Refusal {
		filled := map[string]string{}
		_, r := policySpec(fillTree(p.Spec, vals, filled).(map[string]any), filled)
		if r != nil && input != "" && r.Field == "with."+input {
			return refuse(field, "%s", r.Why)
		}
		return r
	}
	for _, name := range props {
		i := p.Inputs.Properties[name]
		if i.Default != nil {
			if r := try(vals, name, "inputs.properties."+name+".default"); r != nil {
				return r
			}
		}
		for _, e := range i.Enum {
			v := map[string]string{}
			for k, x := range vals {
				v[k] = x
			}
			v[name] = e
			if r := try(v, name, "inputs.properties."+name+".enum"); r != nil {
				return r
			}
		}
	}
	return try(vals, "", "")
}

// inputsOnlyAt refuses $inputs anywhere in a policy's spec but a rule's on.
func inputsOnlyAt(v any, field string) *Refusal {
	switch v := v.(type) {
	case map[string]any:
		for _, k := range sortedKeys(v) {
			if r := inputsOnlyAt(v[k], field+"."+k); r != nil {
				return r
			}
		}
	case []any:
		for i, e := range v {
			if r := inputsOnlyAt(e, fmt.Sprintf("%s[%d]", field, i)); r != nil {
				return r
			}
		}
	case string:
		if exprShape.MatchString(v) && !inputAt.MatchString(strings.TrimPrefix(field, "spec.")) {
			return refuse(field, "an input fills a rule's on only: what a rule skips (except) is the package's, never the caller's")
		}
	}
	return nil
}

// policySpec is policy's check of a filled spec, its refusal named as a
// field of the package: spec.<field>, or with.<name> where an input (filled,
// field → input) gave the value.
func policySpec(tree map[string]any, filled map[string]string) (policy.Spec, *Refusal) {
	s, r := policy.SpecOf(tree, ResourceName)
	if r != nil {
		if name, ok := filled[r.Field]; ok {
			return policy.Spec{}, refuse("with."+name, "%s", r.Why)
		}
		return policy.Spec{}, refuse(join("spec", r.Field), "%s", r.Why)
	}
	return s, nil
}

// FillPolicy is policy package p with the caller's inputs in place: the
// rules a key or an agent would get from it, checked by policy's own check.
// An input p does not have, one that is not a string, one not in its enum,
// a required one missing, and a value that is no resource (an empty one
// too) are refused with with.<name> named. Nothing calls it to decide yet.
func FillPolicy(p Package, with map[string]json.RawMessage) (policy.Spec, *Refusal) {
	if p.Kind != KindPolicy {
		return policy.Spec{}, refuse("from", "package %s is a %s package, not a policy", p.Package, p.Kind)
	}
	vals, r := inputValues(p, with)
	if r != nil {
		return policy.Spec{}, r
	}
	filled := map[string]string{}
	tree := fillTree(p.Spec, vals, filled).(map[string]any)
	return policySpec(tree, filled)
}

// budgetLimit is the one field a decimal may be: a policy's budget's limit.
const budgetLimit = "spec.budget.limit_usd"

// noDecimals refuses a decimal anywhere in v but a policy's budget limit.
func noDecimals(v any, field, kind string) *Refusal {
	switch v := v.(type) {
	case map[string]any:
		for _, k := range sortedKeys(v) {
			if r := noDecimals(v[k], join(field, k), kind); r != nil {
				return r
			}
		}
	case []any:
		for i, e := range v {
			if r := noDecimals(e, fmt.Sprintf("%s[%d]", field, i), kind); r != nil {
				return r
			}
		}
	case float64:
		if kind != KindPolicy || field != budgetLimit {
			return refuse(field, "must be a whole number, a string or a list: only a policy's budget.limit_usd takes a decimal")
		}
	}
	return nil
}
