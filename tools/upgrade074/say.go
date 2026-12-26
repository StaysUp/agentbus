package main

import (
	"strings"

	"github.com/staysup/agentbus/agentrow"
	"github.com/staysup/agentbus/harness"
	"github.com/staysup/agentbus/policy"
)

// sayMore tells the person what their agents may do from now on that 0.7.3 did
// not let them, and the line that stops it. Each only for the agents they have.
func (u *upgrade) sayMore(set stored) string {
	var direct, copies, bare []string
	for _, a := range u.agents {
		if u.chain(a.key) == nil {
			continue
		}
		h, known := harness.Get(a.id)
		switch {
		case a.state == agentrow.BuiltIn && known && !h.Info().NoModel:
			bare = append(bare, a.id+" ("+a.key+")")
		case a.state != agentrow.Saved:
		case a.mode == policy.Direct:
			direct = append(direct, a.name)
		default:
			copies = append(copies, a.name)
		}
	}
	var b strings.Builder
	line := func(who []string, text string) {
		if len(who) > 0 {
			b.WriteString("- " + strings.ReplaceAll(text, "WHO", strings.Join(who, ", ")) + "\n")
		}
	}
	line(copies, `Copy agents (WHO) may read, stop and rename every session, and remove its triggers. Before, only their own. A line such as {"forbid":[{"action":"stopTurn"}]} on the agent's key stops it.`)
	if on, _ := set.changed("agent_api.apply", "false"); on != "true" {
		line(direct, `Direct agents (WHO) may apply any copy. Before, only those their own session made. {"forbid":[{"action":"applyWorkspace"}]} on the agent's key stops it.`)
	}
	line(direct, `Direct agents (WHO) keep all their key allows when they are asked to work in a copy. Before, the copy took permissions and applying away. To keep a Copy agent from asking one, forbid startTurn on it.`)
	line(bare, `A turn in a copy that names a tool and no saved agent may change permissions and apply, also when a Copy agent asks for it. Before, the copy took both away. These two lines on the tool's key stop it, in your folder itself too: {"forbid":[{"action":"permissions","except":["box"]},{"action":"applyWorkspace"}]}. The tools and their keys: WHO.`)
	if b.Len() == 0 {
		return ""
	}
	return "\nThese may do more than before:\n" + b.String()
}
