package queue

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/staysup/agentbus/ids"
	"github.com/staysup/agentbus/policy"
)

// Before 0.7.9 one function decided what each kind of job did in a boxed scratch
// (scratchRefusal, which nothing calls now): a turn runs in the box, a removal starts no process, and
// every other kind is refused, naming scratch own. A kind added later is
// refused until it is decided here.
func TestEveryKindInABoxedScratch(t *testing.T) {
	kinds := []string{KindTurn, KindFolder, KindHome, KindProcesses, KindExec, KindRemove}
	runs := map[string]bool{KindTurn: true, KindRemove: true}
	for _, kind := range kinds {
		sp := Spec{Scratch: "s1", Workspace: "s1", ScratchBoxed: true, Harness: "claude"}
		why := scratchRefusal(kind, sp)
		if runs[kind] != (why == "") {
			t.Errorf("%s in a boxed scratch: refused %q", kind, why)
		}
		if why != "" && !strings.Contains(why, "scratch: own") {
			t.Errorf("%s: the refusal does not name scratch: own: %q", kind, why)
		}
		if kind == KindTurn && WallOf(kind, sp) != WallCopy {
			t.Errorf("a turn in a boxed scratch runs in wall %q", WallOf(kind, sp))
		}
		sp.ScratchBoxed = false
		if why := scratchRefusal(kind, sp); why != "" {
			t.Errorf("%s in an unmarked scratch: refused %q", kind, why)
		}
	}
	// A turn: an agent of box: none is refused, a command is put in the box.
	agent := Spec{Scratch: "s1", ScratchBoxed: true, Harness: "claude", AgentBox: policy.BoxNone}
	if scratchRefusal(KindTurn, agent) == "" || NoBox(KindTurn, agent) {
		t.Errorf("an agent of box: none in a boxed scratch is not refused")
	}
	command := Spec{Scratch: "s1", ScratchBoxed: true, Harness: "shell", AgentBox: policy.BoxNone}
	if scratchRefusal(KindTurn, command) != "" || NoBox(KindTurn, command) || WallOf(KindTurn, command) != WallCopy {
		t.Errorf("a command in a boxed scratch does not run in the box")
	}
}

// The mark is control's: a caller's spec that says scratch_boxed or
// scratch_own is not part of what it asked.
func TestTheMarkIsNoPartOfTheAsk(t *testing.T) {
	sp := Spec{Harness: "claude", Session: ids.SessionID("s1"), Prompt: "p"}
	marked := sp
	marked.ScratchOwn, marked.ScratchBoxed = true, true
	a, _ := json.Marshal(sp.asked())
	b, _ := json.Marshal(marked.asked())
	if string(a) != string(b) {
		t.Errorf("the ask's hash changes with the mark:\n%s\n%s", a, b)
	}
}
