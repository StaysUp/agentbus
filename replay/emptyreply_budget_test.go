package replay

import (
	"encoding/json"
	"strconv"
	"strings"
	"testing"

	"github.com/staysup/agentbus/settings"
)

// A history that fits the budget carries the notes of empty replies like any
// other message: whole while the turn is whole, and as AgentBus's own note in
// the turn's log once the turn is summarised, never as the model's last words
// and never as an empty message. The budget measures and shortens what was
// built, so it must not count, trim or drop the note, and the history it
// returns must still hold nothing the vendor refuses. Claude Code's standing
// context stays in front, and budgetcheck's rebuild (WhatIf) gives the same
// histories from the record.
func TestEmptyRepliesUnderTheBudget(t *testing.T) {
	const turns = 14
	byName := map[string]emptyFormat{}
	for _, f := range emptyFormats() {
		byName[f.name] = f
	}
	nothing := map[string]string{
		"claude":   `{"role":"assistant","content":[]}`,
		"codex":    items(),
		"opencode": `{"role":"assistant","content":""}`,
	}
	reasoning := map[string]string{
		"claude":   `{"role":"assistant","content":[{"type":"thinking","thinking":"","signature":"U0lHLXR3bw=="}]}`,
		"codex":    items(reasoning1),
		"opencode": `{"role":"assistant","content":null,"reasoning_content":"secret"}`,
	}
	for _, s := range formats() {
		fm := byName[s.name]
		empties := map[int]string{3: nothing[s.name], 6: reasoning[s.name], 9: nothing[s.name], 12: reasoning[s.name]}
		t.Run(s.name, func(t *testing.T) {
			s := s
			plain := s.add
			s.add = func(t *testing.T, src *fakeSource, turn, x, req string, n int) {
				if reply, ok := empties[n]; ok {
					fm.store(t, src, turn, x, req, reply, fm.stop)
					return
				}
				plain(t, src, turn, x, req, n)
			}
			summarised, logged := 0, 0
			for _, budget := range []int{9000, 14000, 20000} {
				ps, src := s.runSrc(t, turns, budget)
				// One rebuild per format: it costs as much as playing the
				// session several times over.
				if budget == 14000 {
					whatIfAgrees(t, s, src, budget, ps)
				}
				within(t, s, ps, budget)
				for i := 2; i < len(ps); i++ {
					for _, msgs := range [][]json.RawMessage{ps[i].first, ps[i].loop} {
						if why := fm.refused(msgs); why != "" {
							t.Fatalf("t%d: the vendor refuses this history: %s", i, why)
						}
					}
					if s.name == "claude" && !strings.HasPrefix(string(ps[i].first[0]), `{"role":"user","content":[`+reminder) {
						t.Errorf("t%d: the standing context is not in front: %.200s", i, ps[i].first[0])
					}
					text, whole := "", 0
					for _, m := range ps[i].first {
						if strings.Contains(string(m), "Earlier turns of this session") {
							text = summaryOf(t, s, m)
						} else {
							whole += strings.Count(string(m), emptyWords)
						}
					}
					upTo := 0
					if text != "" {
						left, logs := parseSummary(text)
						upTo = left.n
						for _, e := range logs {
							n, err := strconv.Atoi(strings.TrimPrefix(e.turn, "t"))
							if err != nil {
								t.Fatalf("t%d: a log names turn %q", i, e.turn)
							}
							upTo = max(upTo, n)
							if _, ok := empties[n]; !ok {
								continue
							}
							logged++
							if !strings.Contains(e.text, "AgentBus noted: The model's reply here was empty.") {
								t.Errorf("t%d: turn %d's log lacks the note: %q", i, n, e.text)
							}
							if strings.Contains(e.text, "The model's last words") {
								t.Errorf("t%d: turn %d's log gives the note as the model's words: %q", i, n, e.text)
							}
						}
					}
					summarised = max(summarised, upTo)
					want := 0
					for k := upTo + 1; k < i; k++ {
						if _, ok := empties[k]; ok {
							want++
						}
					}
					if whole != want {
						t.Errorf("t%d: %d notes in the whole turns, want %d (turns up to %d are summarised)", i, whole, want, upTo)
					}
				}
			}
			if logged == 0 {
				t.Fatalf("no summary ever held an empty reply's turn, so its log was never checked")
			}
			if summarised == 0 {
				t.Fatal("the budget never summarised a turn, so this proves nothing")
			}
		})
	}
}

// whatIfAgrees holds budgetcheck's rebuild of a played session to what its
// turns carried.
func whatIfAgrees(t *testing.T, s session, src *fakeSource, budget int, ps []played) {
	t.Helper()
	rebuilt, err := s.newR(src).WhatIf("s", float64(budget)/float64(settings.ModelWindow(s.model)))
	if err != nil || len(rebuilt) != len(ps)-1 {
		t.Fatalf("WhatIf: %d turns, %v", len(rebuilt), err)
	}
	for i, w := range rebuilt {
		if n := i + 1; w.Problem != "" || (n > 1 && (w.Real.Tokens != ps[n].fitted || w.On.Tokens != ps[n].fitted)) {
			t.Errorf("WhatIf t%d: problem %q, real %d, on %d, the turn carried %d", n, w.Problem, w.Real.Tokens, w.On.Tokens, ps[n].fitted)
		}
	}
}
