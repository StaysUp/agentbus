package replay

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/settings"
)

type countingSource struct {
	*fakeSource
	starts, budgets int
	budgetErr       error
}

func (c *countingSource) TurnStart(session, turn string) (string, string, bool, bool, error) {
	c.starts++
	return c.fakeSource.TurnStart(session, turn)
}

func (c *countingSource) TurnBudget(session, turn string) (float64, bool, error) {
	c.budgets++
	if c.budgetErr != nil {
		return 0, false, c.budgetErr
	}
	return c.fakeSource.TurnBudget(session, turn)
}

func (s session) coldStep(t *testing.T, n, budget int) *countingSource {
	t.Helper()
	_, fake := s.runSrc(t, n, budget)
	src := &countingSource{fakeSource: fake}
	r := s.newR(src)
	share := float64(budget/2) / float64(settings.ModelWindow(s.model))
	r.SetBudget(func() float64 { return share })
	plan, err := r.Base("s")
	if err != nil {
		t.Fatal(err)
	}
	id, p := fmt.Sprintf("t%d", n+1), turnPrompt(n+1)
	fake.addTurn(id, p, plan.Turn)
	rw := r.Rewrite("s", id, []byte(s.first(n+1, p)), allBetas)
	if rw.Body == nil || rw.Refuse != nil {
		t.Fatalf("%s: first request not spliced: %+v", s.name, rw.Events)
	}
	shortened := false
	for _, e := range rw.Events {
		shortened = shortened || e.Kind == event.HistoryShortened
	}
	if !shortened {
		t.Fatalf("%s: a session of %d turns took no step", s.name, n)
	}
	return src
}

func TestReadsOfAStepDoNotGrowWithTheSession(t *testing.T) {
	const budget = 9000
	for _, s := range formats() {
		t.Run(s.name, func(t *testing.T) {
			short, long := s.coldStep(t, 20, budget), s.coldStep(t, 80, budget)
			t.Logf("turn.started reads: %d at 20 turns, %d at 80; budget reads: %d and %d", short.starts, long.starts, short.budgets, long.budgets)
			if long.starts > 20 {
				t.Errorf("80 turns: %d reads of a turn.started, want no more than the turns the history still holds", long.starts)
			}
			if short.budgets != 1 || long.budgets != 1 {
				t.Errorf("budget reads: %d at 20 turns, %d at 80, want the running turn's alone", short.budgets, long.budgets)
			}
		})
	}
}

func TestAPromptThatStartsLikeASummaryIsStillFound(t *testing.T) {
	p := summaryMark + " Please inspect the repository."
	for _, c := range []struct {
		name string
		r    *Replayer
		msg  string
	}{
		{"claude", New(nil), `{"role":"user","content":[{"type":"text","text":` + jsonQuote(p) + `}]}`},
		{"codex", NewCodex(nil), prompt("p1", p)},
		{"opencode", NewChatCompletions(nil), chatUser(p)},
	} {
		src := newSource()
		src.addTurn("t1", p, "")
		c.r.src = src
		segs := c.r.segments("s", "t1", []json.RawMessage{json.RawMessage(c.msg)})
		if len(segs) != 1 || segs[0].turn != "t1" || segs[0].start != 0 {
			t.Errorf("%s: segments %+v, want turn t1 at message 0", c.name, segs)
		}
	}
}

func TestABudgetThatCannotBeReadRefusesTheRequest(t *testing.T) {
	s := claudeSession
	_, fake := s.runSrc(t, 2, 9000)
	src := &countingSource{fakeSource: fake, budgetErr: errors.New("secret detail")}
	r := s.newR(src)
	plan, err := r.Base("s")
	if err != nil {
		t.Fatal(err)
	}
	fake.addTurn("t3", turnPrompt(3), plan.Turn)
	rw := r.Rewrite("s", "t3", []byte(s.first(3, turnPrompt(3))), allBetas)
	if rw.Refuse == nil || !strings.Contains(string(rw.Refuse.Body), "the store could not be read") || strings.Contains(string(rw.Refuse.Body), "secret detail") {
		t.Fatalf("want a refusal in fixed words, got %+v", rw)
	}
}
