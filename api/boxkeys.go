package api

import (
	"slices"
	"strconv"
	"strings"

	"github.com/staysup/agentbus/agents"
	"github.com/staysup/agentbus/policy"
	"github.com/staysup/agentbus/queue"
)

// A key whose lines do not let its agent run without the box (policy.BoxAsk) stops
// no turn since 0.7.9: there is no box to run in, and the agent runs without it.
// This file is where that is said: in the reply that makes or changes such a key, or
// makes an agent under one, and by agentbus up as it starts. To end those turns
// instead, queue's Start would ask decideBox and refuseBox again (queue/box.go).

// unallowed is an agent whose key does not let it run without the box: d says which
// key's line, or which allow list that has none for it.
type unallowed struct {
	agent agents.Agent
	d     policy.Decision
}

// unallowedOf are the agents of list whose key's chain does not let them run without
// the box. One whose key ended takes no turn and is left out.
func unallowedOf(list []agents.Agent, chain func(team, ref string) ([]policy.Link, error)) []unallowed {
	var out []unallowed
	for _, ag := range list {
		links, err := chain(queue.DefaultTeam, ag.KeyID)
		if err != nil {
			continue
		}
		if d := policy.Decide(links, policy.BoxAsk()); !d.Allow {
			out = append(out, unallowed{ag, d})
		}
	}
	return out
}

// BoxKeysSay is what agentbus up says as it starts of the agents in list whose keys
// do not let them run without the box, "" when there is none.
func BoxKeysSay(list []agents.Agent, chain func(team, ref string) ([]policy.Link, error)) string {
	var names []string
	for _, u := range unallowedOf(list, chain) {
		names = append(names, u.agent.Name)
	}
	if len(names) == 0 {
		return ""
	}
	return "The keys of these agents do not allow running without the box: " + someOf(names, 0) + ". There is no box since 0.7.9, so they run without it. " +
		`Remove an agent that should not. For the others, take the line off the key, or allow {"action": "box", "on": "Box::none"} on it`
}

// boxOfKey warns, in the reply that made or changed key id with the policy spec,
// that a line of it does not hold: it names the agents that run all the same, those c
// may read, and counts the rest. With no such agent it says so of a line that forbids
// box by name, and nothing of a wider one.
func (a *API) boxOfKey(c *caller, id string, spec policy.Spec) []string {
	var names []string
	unread, line := 0, ""
	if a.cfg.Agents != nil {
		for _, u := range unallowedOf(a.cfg.Agents.List(), a.cfg.Keys.Chain) {
			switch {
			case u.d.Key != id:
				continue
			case c.keeps("listAgents", agentNamed(u.agent)):
				names = append(names, u.agent.Name)
			default:
				unread++
			}
			line = u.d.Line()
		}
	}
	if line != "" {
		return []string{boxLineSays(line, "It stops none of its agents: "+someOf(names, unread)+" can run without the box")}
	}
	if slices.ContainsFunc(spec.Forbid, func(r policy.Rule) bool { return r.Action == "box" }) {
		return []string{boxLineSays("forbid box", "It will stop no agent")}
	}
	return nil
}

// boxOfAgent warns, in the reply that made ag, that its key does not let it run
// without the box, and that it runs all the same.
func (a *API) boxOfAgent(ag agents.Agent) []string {
	if u := unallowedOf([]agents.Agent{ag}, a.cfg.Keys.Chain); len(u) > 0 {
		return []string{boxLineSays(u[0].d.Line(), "It does not stop the agent")}
	}
	return nil
}

// boxLineSays is one warning of line, which does not let an agent run without the
// box: what holds, and how to end the warning.
func boxLineSays(line, holds string) string {
	return "box: the key does not allow running without the box (" + line + "), and there is no box since 0.7.9. " + holds + ". " +
		policy.BoxCure(line) + " to end this warning"
}

// someOf is the first 5 of names, and how many more there are with unread others.
func someOf(names []string, unread int) string {
	shown := names[:min(len(names), 5)]
	more := len(names) - len(shown) + unread
	switch {
	case more == 0:
		return strings.Join(shown, ", ")
	case len(shown) > 0:
		return strings.Join(shown, ", ") + " and " + strconv.Itoa(more) + " more"
	case more == 1:
		return "1 agent"
	}
	return strconv.Itoa(more) + " agents"
}
