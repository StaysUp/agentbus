package replay

import (
	"strings"
	"testing"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/store"
)

// emptyTurn is one format's turn "one", played through the replayer: its
// requests come from noteCases, its replies from emptyFormats.
type emptyTurn struct {
	f     emptyFormat
	c     noteCase
	src   *fakeSource
	r     *Replayer
	notes *fakeNotes
}

func emptyTurns() []func() emptyTurn {
	var out []func() emptyTurn
	for i, c := range noteCases() {
		out = append(out, func() emptyTurn {
			e := emptyTurn{f: emptyFormats()[i], c: c, src: newSource(), notes: &fakeNotes{}}
			e.src.addTurn("t1", "one", "")
			e.r = c.replayer(e.src)
			e.r.SetNotes(e.notes)
			return e
		})
	}
	return out
}

// call sends one request of turn 1 and stores it with this reply. A note the
// request took is recorded, as a vendor that accepts the call does.
func (e emptyTurn) call(t *testing.T, x, request string, row emptyRow) {
	t.Helper()
	stop := row.stop
	if stop == "" {
		stop = e.f.stop
	}
	rw := e.src.through(t, e.r, "t1", x, request, func(sent string) { e.f.store(t, e.src, "t1", x, sent, row.reply, stop) })
	if rw.Replied != nil {
		for _, ev := range rw.Replied(200) {
			for _, a := range ev.Added {
				e.src.notes = append(e.src.notes, store.GivenNote{Exchange: x, Added: a})
			}
		}
	}
}

// next ends turn 1 and returns the conversation of turn 2's first request,
// and it joined.
func (e emptyTurn) next(t *testing.T) ([]string, string) {
	t.Helper()
	e.src.setEnd("t1", store.TurnEnd{Closed: true, ExitCode: intp(0)})
	if p, err := e.r.Base("s"); err != nil || p.Turn != "t1" || p.Failed != "" {
		t.Fatalf("base %+v %v", p, err)
	}
	e.src.addTurn("t2", "two", "t1")
	rw := e.c.replayer(e.src).Rewrite("s", "t2", []byte(e.c.next), allBetas)
	if rw.Refuse != nil || rw.Body == nil {
		t.Fatalf("turn 2 not spliced: %+v", rw.Events)
	}
	if why := e.f.refused(e.f.items(t, rw.Body)); why != "" {
		t.Errorf("the vendor refuses this history: %s", why)
	}
	msgs := conversationOf(t, rw.Body, e.c.conversation)
	return msgs, strings.Join(msgs, "\n")
}

// A turn whose harness compacted its context is rebuilt with a note that
// quotes the model's last words. A last reply that said nothing has none, and
// AgentBus's note for it is never quoted as the model's words.
func TestEmptyReplyIsNotTheLastWordsOfACompactedTurn(t *testing.T) {
	words := map[string]string{"claude": "ok", "codex": "kiwi", "opencode": "ok"}
	for _, start := range emptyTurns() {
		f := start().f
		for _, row := range append([]emptyRow{f.plain}, f.rows...) {
			if row.name != "plain" && !row.silent {
				continue
			}
			t.Run(f.name+"/"+row.name, func(t *testing.T) {
				e := start()
				e.call(t, "x0", e.c.second, f.plain)
				e.call(t, "x1", e.c.compacted, row)
				_, hist := e.next(t)
				if !strings.Contains(hist, "compacted its context") {
					t.Fatalf("not rebuilt as a compacted turn:\n%s", hist)
				}
				if row.silent {
					if strings.Contains(hist, "last words") || strings.Contains(hist, emptyWords) {
						t.Errorf("the empty reply is quoted as the model's last words:\n%s", hist)
					}
					return
				}
				if !strings.Contains(hist, `last words in the turn were:\n`+words[f.name]) {
					t.Errorf("the model's last words are gone:\n%s", hist)
				}
			})
		}
	}
}

// A note given to a running turn (notes.go) and the note for an empty reply
// are two different messages: the next turn's history holds each once, the
// given one where the agent got it, before the empty reply's.
func TestEmptyReplyInATurnGivenANote(t *testing.T) {
	text := notePrefix + folderNote
	waiting := []event.Added{{Kind: event.AddedNote, Bytes: len(text), Text: text, Note: 7}}
	for _, start := range emptyTurns() {
		f := start().f
		t.Run(f.name, func(t *testing.T) {
			e := start()
			e.notes.waiting = waiting
			e.call(t, "x0", e.c.second, f.rows[0])
			msgs, hist := e.next(t)
			if strings.Count(hist, folderNote) != 1 || strings.Count(hist, emptyWords) != 1 {
				t.Fatalf("want the given note once and the empty reply's once:\n%s", hist)
			}
			given, empty := -1, -1
			for i, m := range msgs {
				if strings.Contains(m, folderNote) {
					given = i
				}
				if strings.Contains(m, emptyWords) {
					empty = i
				}
			}
			if given >= empty {
				t.Errorf("the given note is message %d, the empty reply's %d:\n%s", given, empty, hist)
			}
		})
		t.Run(f.name+"/after a compaction", func(t *testing.T) {
			e := start()
			e.call(t, "x0", e.c.second, f.plain)
			e.notes.waiting = waiting
			e.call(t, "x1", e.c.compacted, f.rows[0])
			_, hist := e.next(t)
			if strings.Count(hist, folderNote) != 1 {
				t.Errorf("want the given note once:\n%s", hist)
			}
			if strings.Contains(hist, "last words") || strings.Contains(hist, emptyWords) {
				t.Errorf("the empty reply is quoted as the model's last words:\n%s", hist)
			}
		})
	}
}
