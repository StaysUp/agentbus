package packages

// What an agent package needs: today the policy lines its role needs, which
// go on the key of an agent made from it. The dependencies a role has (a
// harness, a local server, another package) will be fields beside policy;
// until control matches runners to them (0.7.6), a field here that is not
// policy is refused, so none is taken and then ignored.

import (
	"strconv"
	"strings"

	"github.com/staysup/agentbus/policy"
)

// Needs is what a package needs to do its job.
type Needs struct {
	Policy *policy.Spec `json:"policy,omitempty" doc:"The lines the role needs, in the shape a key's policy has: allow and forbid. An agent made from the package gets them on its own key, unless the create sends policy. They only take away: the key that makes the agent must hold each allow line. Absent: the agent keeps every line of the key that makes it."`
}

// Lines are the lines the key of an agent made from p gets, a copy. A package
// that lists none narrows nothing.
func (p Package) Lines() policy.Spec {
	if p.Needs == nil || p.Needs.Policy == nil {
		return policy.Spec{}
	}
	return p.Needs.Policy.Clone()
}

// needsOf reads m's needs, of a package of kind: its lines are checked by the
// check a sent policy gets (policy.SpecOf). An empty one is refused: it reads
// as "needs nothing", and would leave an agent every line of its maker.
func needsOf(m map[string]any, kind string) (*Needs, *Refusal) {
	v, present := m["needs"]
	if !present {
		return nil, nil
	}
	if kind != KindAgent {
		return nil, refuse("needs", "only an agent package has needs in this release")
	}
	fields, ok := v.(map[string]any)
	if !ok {
		return nil, refuse("needs", "must be an object with policy")
	}
	for _, k := range sortedKeys(fields) {
		if k != "policy" {
			return nil, refuse("needs."+k, "is not supported; needs has policy only in this release")
		}
	}
	pv, present := fields["policy"]
	if !present {
		return nil, refuse("needs", "holds nothing; leave it out, and the agent keeps every line of the key that makes it")
	}
	tree, ok := pv.(map[string]any)
	if !ok {
		return nil, refuse("needs.policy", "must be an object with allow and forbid")
	}
	if r := noInputs(tree, "needs.policy"); r != nil {
		return nil, r
	}
	s, bad := policy.SpecOf(tree)
	if bad != nil {
		return nil, refuse(join("needs.policy", bad.Field), "%s", bad.Why)
	}
	if s.Allow == nil && len(s.Forbid) == 0 {
		return nil, refuse("needs.policy", "takes nothing away; leave needs out, and the agent keeps every line of the key that makes it")
	}
	return &Needs{Policy: &s}, nil
}

// noInputs refuses an expression anywhere in v: a role's lines are the
// package's, never filled by the caller, who sends policy to choose others.
func noInputs(v any, field string) *Refusal {
	switch v := v.(type) {
	case map[string]any:
		for _, k := range sortedKeys(v) {
			if r := noInputs(v[k], field+"."+k); r != nil {
				return r
			}
		}
	case []any:
		for i, e := range v {
			if r := noInputs(e, field+"["+strconv.Itoa(i)+"]"); r != nil {
				return r
			}
		}
	case string:
		if strings.Contains(v, "$inputs") || strings.Contains(v, "${") {
			return refuse(field, "takes no input: the lines are the package's own")
		}
	}
	return nil
}

// Warnings says what of p's lines matches nothing now, a policy's
// (PolicyWarnings) or an agent's under needs. It looks up no object.
func Warnings(p Package) []string {
	out := PolicyWarnings(p)
	for _, w := range p.Lines().Warnings(nil) {
		out = append(out, "needs.policy."+w)
	}
	return out
}
