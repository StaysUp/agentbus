package api

// The rule check: an entry of allow, ask or forbid that no agent can apply is
// refused when it is saved, with a reason that names the entry, the agents
// and why, and one stored before is kept and listed as not applying
// (PolicyAnswer.NotApplying). Rules are best effort, a guard against
// mistakes: the aim is that a rule a person saves does something, not that
// every rule is possible (his framing, 2026-12-14).
//
// What "can apply" means has one owner per kind of entry, never a second copy:
// a tool: entry applies when it names an AgentBus tool the tool gate decides
// (the served tool registry), or a tool rule a harness lists
// (harness.Info.ToolRules), matched by the gate's own matcher
// (gateway.MatchingRules); a command entry applies when the guard's own parser
// reads it as the words it compares (gateway.RuleUnread). A harness that
// cannot apply a rule other agents apply refuses its own turn when it starts,
// saying why (harness.Harness.Refuse), as before.

import (
	"bytes"
	"encoding/json"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/staysup/agentbus/gateway"
	"github.com/staysup/agentbus/harness"
	"github.com/staysup/agentbus/policy"
	"github.com/staysup/agentbus/settings"
	"github.com/staysup/agentbus/toolreg"
)

// RuleNote is one stored entry of the policy that no agent applies.
type RuleNote struct {
	List string `json:"list" doc:"The list that holds it: allow, ask or forbid."`
	Rule string `json:"rule" doc:"The entry, as stored."`
	Why  string `json:"why" doc:"Why no agent applies it, naming the agents: such as a tool rule no agent follows, an ask on edits no agent can hold for a person, or a command the guard reads as other words."`
}

// PolicyAnswer is the policy as GET, PUT and PATCH
// /api/v0/settings/permissions answer it: the policy, every value filled, and
// the entries of it that apply to no agent.
type PolicyAnswer struct {
	settings.Policy
	NotApplying []RuleNote `json:"not_applying" doc:"Read only, and ignored when a PUT or PATCH sends it back. The entries of allow, ask and forbid that no agent applies, each with its list and why: saved before AgentBus refused such entries, or a tool rule whose AgentBus tool has since gone. They are kept as they are, never removed by AgentBus, and change nothing until fixed. Empty when every entry applies."`
}

// policyAnswer is p with its entries that apply to no agent.
func (a *API) policyAnswer(p settings.Policy) PolicyAnswer {
	return PolicyAnswer{Policy: p, NotApplying: a.ruleNotes(p, nil)}
}

// ruleNotes are p's entries that no agent applies, in list order: allow, ask,
// forbid. When only is set, only the entries it says yes to are checked.
func (a *API) ruleNotes(p settings.Policy, only func(list, rule string) bool) []RuleNote {
	out := []RuleNote{}
	for _, l := range []struct {
		name  string
		rules []string
	}{{"allow", p.Allow}, {"ask", p.Ask}, {"forbid", p.Forbid}} {
		for _, r := range l.rules {
			if only != nil && !only(l.name, r) {
				continue
			}
			if why := a.ruleWhy(l.name, r); why != "" {
				out = append(out, RuleNote{List: l.name, Rule: r, Why: why})
			}
		}
	}
	return out
}

// ruleWhy says why no agent applies the entry rule of list, or "" when one
// does.
func (a *API) ruleWhy(list, rule string) string {
	name, isTool := strings.CutPrefix(rule, "tool:")
	if !isTool {
		return gateway.RuleUnreadIn(list, rule)
	}
	if name == "*" {
		return "" // every tool: each agent applies it to what it can
	}
	names := func(r string) bool { return len(gateway.MatchingRules([]string{rule}, r)) > 0 }
	// An AgentBus tool: control's tool gate decides its calls for every
	// agent that takes the tool server, by allow, ask and forbid alike.
	var tools []string
	if snap := a.toolSnap.Load(); snap != nil {
		for _, st := range snap.list {
			if st.def.Run.Kind == toolreg.RunIntegration {
				continue // no rule decides one: below
			}
			tools = append(tools, st.def.Name)
			if names(st.def.Name) {
				return ""
			}
			if st.def.Run.Kind == toolreg.RunCall {
				// An entry may name the method after the tool, as
				// call_api:POST (decideCall).
				for _, m := range callMethods {
					if names(st.def.Name + ":" + m) {
						return ""
					}
				}
			}
		}
	}
	// A call through an integration is its caller's key's to decide, never a
	// rule's (integrations.go, useOf).
	for _, rec := range a.cfg.Integrations.List() {
		if slices.ContainsFunc(rec.Names(), names) {
			return "a rule here decides no call of the integration " + rec.Name + "; a line on the agent's key does: use, read, write, send or delete on " + policy.Named(policy.Integration, rec.Name)
		}
	}
	// A tool rule of a harness's own.
	var agents, follow, hold, ruleNames []string
	hint := ""
	for _, h := range harness.All() {
		info := h.Info()
		if info.NoModel {
			continue // runs no agent, so it has no tools
		}
		agents = append(agents, info.Name)
		for _, tr := range info.ToolRules {
			if !slices.Contains(ruleNames, tr.Name) {
				ruleNames = append(ruleNames, tr.Name)
			}
			if names(tr.Name) {
				follow = append(follow, info.Name)
				if tr.Hold {
					hold = append(hold, info.Name)
				}
				continue
			}
			if hint != "" {
				continue
			}
			for _, own := range tr.Own {
				if strings.EqualFold(name, own) || strings.EqualFold(name, tr.Name) {
					hint = "; did you mean tool:" + tr.Name + "? It turns " + info.Label + "'s " + joinAnd(tr.Own) + " on or off"
					break
				}
			}
		}
	}
	switch {
	case len(follow) > 0 && list == "ask" && len(hold) == 0:
		return joinAnd(follow) + " cannot hold " + rule + " for a person: their turns would turn it off, as forbid does; use forbid " + rule + " to turn it off, or allow it"
	case len(follow) > 0:
		return ""
	}
	known := []string{"tool:*"}
	for _, n := range append(ruleNames, tools...) {
		known = append(known, "tool:"+n)
	}
	return "no agent (" + joinAnd(agents) + ") follows a tool rule named " + strconv.Quote(name) +
		", and no AgentBus tool has that name; the tool rules are " + strings.Join(known, ", ") + hint
}

// joinAnd is list as words: "a", "a and b", "a, b and c".
func joinAnd(list []string) string {
	switch len(list) {
	case 0:
		return ""
	case 1:
		return list[0]
	}
	return strings.Join(list[:len(list)-1], ", ") + " and " + list[len(list)-1]
}

// refuseUnapplied refuses, with one 400 that names each, the entries of p
// that a save would add and that no agent applies. An entry already in the
// same list of the stored policy is kept, never refused: a save that carries
// one saved before is not blocked by it, and GET lists it as not applying.
// It reports whether it answered.
func (a *API) refuseUnapplied(w http.ResponseWriter, p settings.Policy) bool {
	stored, _, err := a.cfg.Settings.Policy()
	if err != nil {
		stored = settings.Policy{} // what is stored cannot be read: every entry sent is new
	}
	had := map[string][]string{"allow": stored.Allow, "ask": stored.Ask, "forbid": stored.Forbid}
	notes := a.ruleNotes(p, func(list, rule string) bool { return !slices.Contains(had[list], rule) })
	if len(notes) == 0 {
		return false
	}
	var why []string
	for _, n := range notes {
		why = append(why, n.List+" entry "+strconv.Quote(n.Rule)+" cannot apply: "+n.Why)
	}
	writeError(w, http.StatusBadRequest, strings.Join(why, "; "))
	return true
}

// withoutAnswerOnly is the body b with the keys only an answer holds
// (not_applying) left out, so a client may send back what it read; b itself
// when it holds none or is not an object (the decoder then says what is
// wrong).
func withoutAnswerOnly(b []byte) []byte {
	var top map[string]json.RawMessage
	if json.Unmarshal(b, &top) != nil {
		return b
	}
	if _, ok := top["not_applying"]; !ok {
		return b
	}
	delete(top, "not_applying")
	out, err := json.Marshal(top)
	if err != nil {
		return b
	}
	return bytes.TrimSpace(out)
}
