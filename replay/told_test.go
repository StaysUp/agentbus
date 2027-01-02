package replay

import (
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

// A shortened history shows the person's words of an older turn, whatever the texts
// around them hold: a role with the line that ends what a turn is told, and a prompt
// that quotes a whole notice. The record says where the words begin.
func TestAShortenedHistoryShowsThePersonsWords(t *testing.T) {
	told := notice.Told("You are the agent. " + strings.TrimSpace(notice.Told("A quoted notice.")) + "\n\nThis is still the role.")
	for _, c := range []struct{ name, told, quoted string }{
		{"the closing line in a role", told, ""},
		{"a quoted notice in a prompt", "", notice.Told("Quoted by the person.")},
		{"both", told, notice.Told("Quoted by the person.")},
	} {
		for _, s := range []session{claudeSession, codexSession, chatSession} {
			t.Run(c.name+"/"+s.name, func(t *testing.T) {
				s.told, s.quoted = c.told, c.quoted
				ps := s.run(t, 16, 12000)
				var b strings.Builder
				for _, m := range ps[len(ps)-1].first {
					b.Write(m)
				}
				raw := b.String()
				in := func(x string) string { q := jsonQuote(x); return q[1 : len(q)-1] }
				if !strings.Contains(raw, in("The person wrote:\n"+c.quoted+turnPrompt(8))) {
					t.Errorf("turn 8's words are not in its log: %.3000s", raw)
				}
				if strings.Contains(raw, in("The person wrote:\nThis is still the role.")) || c.told != "" && strings.Contains(raw, in("The person wrote:\n"+c.told)) {
					t.Error("the log takes what the turn was told for the person's words")
				}
			})
		}
	}
}
