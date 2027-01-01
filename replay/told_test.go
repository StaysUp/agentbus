package replay

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/staysup/agentbus/notice"
	"github.com/staysup/agentbus/store"
)

// A turn told its rules at the head of its message (turn.started's context) is found
// by the two together, in codex's and OpenCode's requests: the first and those of its
// tool loop carry the history, and so does the next turn's.
func TestToldTurnsAreReplayed(t *testing.T) {
	told := func(p string) string {
		return notice.Told("Rules from the key key_a, which is above yours:\n\nBe brief.") + p
	}
	t.Run("opencode", func(t *testing.T) {
		src := newSource()
		src.addTurn("t1", told(chatP1), "")
		src.addChatCall(t, "t1", "x1", chatReq("glm", chatSysMsg(chatSys), chatUser(told(chatP1))), chatStop, chatAsst)
		src.setEnd("t1", store.TurnEnd{Closed: true, ExitCode: intp(0)})
		src.addTurn("t2", told(chatP2), "t1")
		want := []string{chatSysMsg(chatSys), chatUser(told(chatP1)), chatAsst, chatUser(told(chatP2)), chatCall, chatOut}
		rw := NewChatCompletions(src).Rewrite("s", "t2", []byte(chatReq("glm", chatSysMsg(chatSys), chatUser(told(chatP2)), chatCall, chatOut)), allBetas)
		eqItems(t, "turn 2", messagesOf(t, rw.Body), want)
		src.addChatCall(t, "t2", "x2", string(rw.Body), chatStop, chatAns2)
		src.setEnd("t2", store.TurnEnd{Closed: true, ExitCode: intp(0)})
		src.addTurn("t3", told(chatP3), "t2")
		rw = NewChatCompletions(src).Rewrite("s", "t3", []byte(chatReq("glm", chatSysMsg(chatSys), chatUser(told(chatP3)))), allBetas)
		eqItems(t, "turn 3", messagesOf(t, rw.Body), append(want, chatAns2, chatUser(told(chatP3))))
	})
	t.Run("codex", func(t *testing.T) {
		src := newSource()
		src.addTurn("t1", told(p1), "")
		first := append(context("a", "read-only"), prompt("a", told(p1)))
		src.addCodexCall(t, "t1", "x1", codexReq(thread1, first...), completedCall, items(reasoning1, answer1))
		src.setEnd("t1", store.TurnEnd{Closed: true, ExitCode: intp(0)})
		src.addTurn("t2", told(p2), "t1")
		want := append(first, reasoning1, answer1, prompt("b", told(p2)), toolCall2, toolOut2)
		rw := NewCodex(src).Rewrite("s", "t2", []byte(codexReq(thread2, append(context("b", "read-only"), prompt("b", told(p2)), toolCall2, toolOut2)...)), allBetas)
		eqItems(t, "turn 2", inputOf(t, rw.Body), want)
		src.addCodexCall(t, "t2", "x2", string(rw.Body), completedCall, items(answer2))
		src.setEnd("t2", store.TurnEnd{Closed: true, ExitCode: intp(0)})
		src.addTurn("t3", told(p3), "t2")
		rw = NewCodex(src).Rewrite("s", "t3", []byte(codexReq(thread3, append(context("c", "read-only"), prompt("c", told(p3)))...)), allBetas)
		eqItems(t, "turn 3", inputOf(t, rw.Body), append(want, answer2, prompt("c", told(p3))))
	})
}

// The log of an older turn holds the person's words, not the rules before them:
// those could fill all the log keeps, and the person did not write them.
func TestTheLogHoldsThePersonsWords(t *testing.T) {
	words := notice.Told(strings.Repeat("A long rule. ", 1000)) + "List the files."
	log := turnLog(chatCompletions{}, segment{turn: "t1", prompt: words}, []json.RawMessage{json.RawMessage(chatUser(words)), json.RawMessage(chatAsst)})
	if !strings.Contains(log, "The person wrote:\nList the files.") || strings.Contains(log, "A long rule") {
		t.Errorf("%.300s", log)
	}
}
