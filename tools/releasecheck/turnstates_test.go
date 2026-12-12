package releasecheck

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/staysup/agentbus/store"
)

// The check scripts wait for a turn to end by its state, as the API says it.
// When the states took A2A's names (finished became completed, stopped became
// canceled), the scripts kept the old ones, so launch-check.sh waited out every
// turn that had completed and failed the release it checks. This test ties the
// scripts' words to the record's.
var endedStates = []string{store.TurnCompleted, store.TurnFailed, store.TurnCanceled}

func readTool(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func sameStates(got []string) bool {
	a, b := slices.Clone(got), slices.Clone(endedStates)
	slices.Sort(a)
	slices.Sort(b)
	return slices.Equal(a, b)
}

func TestCheckScriptsWaitForTheRecordsEndedStates(t *testing.T) {
	caseRe := regexp.MustCompile(`case "\$state" in\s+([a-z-]+(?: \| [a-z-]+)+)\)`)
	okRe := regexp.MustCompile(`\[ "\$state" = ([a-z-]+) \]`)
	for _, name := range []string{"launch-check.sh", "subagents-check.sh", "tools-check.sh"} {
		s := readTool(t, name)
		lists := caseRe.FindAllStringSubmatch(s, -1)
		if len(lists) == 0 {
			t.Errorf("%s: no list of ended states found", name)
		}
		for _, m := range lists {
			if got := strings.Split(m[1], " | "); !sameStates(got) {
				t.Errorf("%s: waits for %v, the record's ended states are %v", name, got, endedStates)
			}
		}
		for _, m := range okRe.FindAllStringSubmatch(s, -1) {
			if m[1] != store.TurnCompleted {
				t.Errorf("%s: takes %q as a turn that ended well, the record says %q", name, m[1], store.TurnCompleted)
			}
		}
	}

	s := readTool(t, filepath.Join("agenttest", "agenttest.py"))
	m := regexp.MustCompile(`(?m)^ENDED = \(([^)]*)\)`).FindStringSubmatch(s)
	if m == nil {
		t.Fatal("agenttest.py: no ENDED found")
	}
	var got []string
	for _, w := range strings.Split(m[1], ",") {
		got = append(got, strings.Trim(strings.TrimSpace(w), `"`))
	}
	if !sameStates(got) {
		t.Errorf("agenttest.py: ENDED is %v, the record's ended states are %v", got, endedStates)
	}
}
