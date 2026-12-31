package queue

import (
	"encoding/json"
	"testing"

	"github.com/staysup/agentbus/ids"
)

// What a release before 0.8 stored of the box is no part of what a request asked:
// one sent again finds the job it made then.
func TestTheBoxIsNoPartOfTheAsk(t *testing.T) {
	sp := Spec{Harness: "claude", Session: ids.SessionID("s1"), Prompt: "p"}
	a, _ := json.Marshal(sp.asked())
	stored := readSpec(`{"agent":"claude","session":"s1","prompt":"p","agent_box":"none","wall":"copy","scratch_own":true,"scratch_boxed":true}`)
	b, _ := json.Marshal(stored.asked())
	if stored.NotUsable != "" || string(a) != string(b) {
		t.Errorf("the ask's hash changes with the box (%s):\n%s\n%s", stored.NotUsable, a, b)
	}
}
