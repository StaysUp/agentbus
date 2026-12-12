package releasecheck

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/staysup/agentbus/queue"
)

// Where the check scripts compare a turn's state with a name: a shell case
// on $state (one line or the next), a shell test, and agenttest.py's tuples
// and comparisons.
var stateNames = []*regexp.Regexp{
	regexp.MustCompile(`case "\$state" in\s+([^)]+)\)`),
	regexp.MustCompile(`\[ "\$state" = ([^ \]]+) \]`),
	regexp.MustCompile(`(?m)^(?:ENDED|LIVE) = \(([^)]*)\)`),
	regexp.MustCompile(`get\("state"\) [!=]= ("[^"]+")`),
}

// The check scripts wait for a turn by the state GET /api/v0/turns/{id}
// gives. 0.6.15 took A2A's names for them, the scripts kept the old ones,
// and launch-check.sh then waited out every completed turn and failed the
// release it checked (#374). Every name they compare is one the API gives.
func TestCheckScriptsNameTheAPIsTurnStates(t *testing.T) {
	known := map[string]bool{
		queue.TurnSubmitted: true, queue.TurnWorking: true, queue.TurnWaitingForApproval: true,
		queue.TurnCompleted: true, queue.TurnFailed: true, queue.TurnCanceled: true,
	}
	for _, name := range []string{"launch-check.sh", "subagents-check.sh", "tools-check.sh", "agenttest/agenttest.py"} {
		b, err := os.ReadFile(filepath.Join("..", name))
		if err != nil {
			t.Fatal(err)
		}
		n := 0
		for _, re := range stateNames {
			for _, m := range re.FindAllStringSubmatch(string(b), -1) {
				for _, s := range strings.FieldsFunc(m[1], func(r rune) bool { return strings.ContainsRune(`|,"' `+"\t\n", r) }) {
					n++
					if !known[s] {
						t.Errorf("%s: %q in %q is no turn state the API gives", name, s, strings.TrimSpace(m[0]))
					}
				}
			}
		}
		if n == 0 {
			t.Errorf("%s: no turn state compared; the patterns no longer match it", name)
		}
	}
}
