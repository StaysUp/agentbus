package main

import (
	"fmt"
	"strings"
	"testing"

	"github.com/staysup/agentbus/agents"
)

// up names the agents that still have the box, or their asker's, and says when it
// goes and what to do instead. It says nothing when no agent has it.
func TestBoxSay(t *testing.T) {
	t.Parallel()
	of := func(boxes ...string) (list []agents.Agent) {
		for i, b := range boxes {
			list = append(list, agents.Agent{Name: fmt.Sprintf("A%d", i), Box: b})
		}
		return list
	}
	const say = "These agents still run in the box: "
	const rest = ". The box goes in 0.7.9, and from then on they run without it. " +
		"What limits an agent is the machine it runs on, and what its key may do on control. " +
		"Work you do not trust belongs on a machine that holds none of your keys"
	for _, c := range []struct {
		name string
		list []agents.Agent
		want string
	}{
		{"no agents", nil, ""},
		{"none has it", of("none", "none"), ""},
		{"one has it", of("none", ""), say + "A1" + rest},
		{"and one its asker's", of("", "asker", "none"), say + "A0, A1" + rest},
		{"many", of("", "", "", "", "", "", ""), say + "A0, A1, A2, A3, A4 and 2 more" + rest},
	} {
		if got := boxSay(c.list); got != c.want || strings.Contains(got, "\n") {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}
