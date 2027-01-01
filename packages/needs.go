package packages

// What a package needs, as its file declares it: the secret its service takes
// (an integration's), what a runner's machine must have, and the policy lines
// its role needs (an agent's), which go on the key of an agent made from it.
// Each need but policy says how a person meets it, in the package's own words:
// no code here or in control knows a package by its name. AgentBus installs
// none of them, and an unmet one stops no add. Whether one is met is control's
// to say (api/needs.go).

import (
	"github.com/staysup/agentbus/needs"
	"github.com/staysup/agentbus/policy"
)

// The bounds of a need's texts (needs.MaxHow).
const (
	MaxHow   = needs.MaxHow
	MaxShort = needs.MaxShort
	MaxURL   = needs.MaxURL
)

// Needs is what a package needs to do its job.
type Needs struct {
	Secret *SecretNeed  `json:"secret,omitempty" doc:"For an integration whose service takes a secret, always: how to get it. The secret is integration/<package>. Absent: the service takes none."`
	Runner []RunnerNeed `json:"runner,omitempty" doc:"What a runner's machine must have. AgentBus never installs it."`
	Policy *policy.Spec `json:"policy,omitempty" doc:"For an agent: the lines the role needs, in the shape a key's policy has: allow and forbid. An agent made from the package gets them on its own key, unless the create sends policy. They only take away: the key that makes the agent must hold each allow line. Absent: the agent keeps every line of the key that makes it."`
	// Agents and Integrations are an automation's.
	Agents       []string `json:"agents,omitempty" doc:"For an automation: the saved agents its steps ask, by name. They must exist when it runs; it makes, changes and removes none."`
	Integrations []string `json:"integrations,omitempty" doc:"For an automation: the integrations its steps and its agents use, by name; one whose tool a step uses must be here. A fact for the person: nothing is added or granted by it."`
}

// SecretNeed is the secret an integration's service takes.
type SecretNeed struct {
	How   string `json:"how" doc:"How a person gets the secret, such as which token to make, with which rights, and where. Plain text, at most 1024 bytes."`
	Short string `json:"short,omitempty" doc:"What the person does, in a few words, such as Create a fine-grained token: a screen shows it in place of how. Plain text, at most 80 characters. Absent: the package has none."`
	URL   string `json:"url,omitempty" doc:"The page where the person does it, https, in plain ASCII, at most 512 bytes, with no name or password in it. Absent: the package names none."`
}

// RunnerNeed is one thing a runner's machine must have (package needs).
type RunnerNeed = needs.RunnerNeed

// Lines are the lines the key of an agent made from p gets, a copy. A package
// that lists none narrows nothing.
func (p Package) Lines() policy.Spec {
	if p.Needs == nil || p.Needs.Policy == nil {
		return policy.Spec{}
	}
	return p.Needs.Policy.Clone()
}

// HowOnRunner is how a person installs name on a runner's machine, in p's own
// words, or "" when p does not list it.
func (p Package) HowOnRunner(name string) string {
	if p.Needs != nil {
		for _, n := range p.Needs.Runner {
			if n.Name == name {
				return n.How
			}
		}
	}
	return ""
}

// needsOf reads m's needs, of a package of kind. An empty one is refused: it
// reads as "needs nothing", and would leave an agent every line of its maker.
func needsOf(m map[string]any, kind string) (*Needs, *Refusal) {
	v, present := m["needs"]
	if !present {
		return nil, nil
	}
	if kind != KindAgent && kind != KindIntegration && kind != KindAutomation {
		return nil, refuse("needs", "only an agent, an integration or an automation package has needs")
	}
	fields, ok := v.(map[string]any)
	if !ok {
		return nil, refuse("needs", "must be an object with secret, runner or policy, or for an automation agents and integrations")
	}
	var n Needs
	var r *Refusal
	for _, k := range sortedKeys(fields) {
		switch {
		case kind == KindAutomation && k == "agents":
			n.Agents, r = namesNeed(fields[k], "needs.agents", "agent")
		case kind == KindAutomation && k == "integrations":
			n.Integrations, r = namesNeed(fields[k], "needs.integrations", "integration")
		case kind == KindAutomation:
			r = refuse("needs."+k, "is not supported; an automation needs agents and integrations")
		case k == "policy" && kind == KindAgent:
			n.Policy, r = policyNeed(fields[k])
		case k == "policy":
			r = refuse("needs.policy", "only an agent package has policy lines")
		case k == "secret" && kind == KindIntegration:
			n.Secret, r = secretNeed(fields[k])
		case k == "secret":
			r = refuse("needs.secret", "only an integration package needs a secret")
		case k == "runner":
			n.Runner, r = runnerNeeds(fields[k])
		default:
			r = refuse("needs."+k, "is not supported; needs has secret, runner and policy")
		}
		if r != nil {
			return nil, r
		}
	}
	if len(fields) == 0 {
		return nil, refuse("needs", "holds nothing; leave it out")
	}
	return &n, nil
}

// policyNeed reads needs.policy by the check a sent policy gets
// (policy.SpecOf).
func policyNeed(v any) (*policy.Spec, *Refusal) {
	tree, ok := v.(map[string]any)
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
		return nil, refuse("needs.policy", "takes nothing away; leave it out, and the agent keeps every line of the key that makes it")
	}
	return &s, nil
}

func secretNeed(v any) (*SecretNeed, *Refusal) {
	m, ok := v.(map[string]any)
	if !ok {
		return nil, refuse("needs.secret", "must be an object with how, and optionally short and url")
	}
	for _, k := range sortedKeys(m) {
		if k != "how" && k != "short" && k != "url" {
			return nil, refuse("needs.secret."+k, "is not supported; a secret need has how, and optionally short and url, and the secret is integration/<package>")
		}
	}
	how, short, link, r := textsOf(m, "needs.secret", true)
	if r != nil {
		return nil, r
	}
	return &SecretNeed{How: how, Short: short, URL: link}, nil
}

// runnerNeeds reads needs.runner by the one check of a need (needs.Parse),
// which an agent's own needs get too.
func runnerNeeds(v any) ([]RunnerNeed, *Refusal) {
	list, r := needs.Parse(v, "needs.runner")
	return list, refusalOf(r)
}

// textsOf is needs.Texts, as a package's refusal.
func textsOf(m map[string]any, field string, required bool) (how, short, link string, r *Refusal) {
	how, short, link, nr := needs.Texts(m, field, required)
	return how, short, link, refusalOf(nr)
}

// noInputs is needs.NoInputs, as a package's refusal.
func noInputs(v any, field string) *Refusal { return refusalOf(needs.NoInputs(v, field)) }

func refusalOf(r *needs.Refusal) *Refusal {
	if r == nil {
		return nil
	}
	return &Refusal{Field: r.Field, Why: r.Why}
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
