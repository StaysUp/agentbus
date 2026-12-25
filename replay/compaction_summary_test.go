package replay

import (
	"os"
	"strings"
	"testing"

	"github.com/staysup/agentbus/store"
)

// claudeCompactionPrompt is Claude Code's compaction summary prompt, as its
// prompt.ts builds it for a full conversation. The test fixture is a snapshot
// of that prompt; TestCompactionSummaryFixtureMatchesClassifier keeps it in
// step with the adapter's constants.
func claudeCompactionPrompt(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile("../testdata/compaction-summary-prompt.txt")
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// claudeSummaryReq is Claude Code's compaction summary request in the main
// thread's layout: the main system prompt and tools, a transcript that holds
// the turn's prompt, and the summary prompt as the last user message.
func claudeSummaryReq(summaryPrompt string, before ...string) string {
	msgs := append(append([]string{}, before...),
		`{"role":"user","content":[{"type":"text","text":`+jsonQuote(summaryPrompt)+`}]}`)
	return `{"model":"claude-x","messages":[` + strings.Join(msgs, ",") + `],` + top + `}`
}

// claudeSummaryAtPrompt is a compaction summary request laid out like a fresh
// main request: a prior summary and the prompt in user messages, Claude Code's
// system message, then the summary prompt as the last user message, with the
// main system prompt and tools. It has the fresh layout and carries a prior
// summary, so only the summary guard keeps it from being spliced or judged
// compacted.
func claudeSummaryAtPrompt(summaryPrompt, prompt string) string {
	return `{"model":"claude-x","messages":[` +
		`{"role":"user","content":"This session is being continued from a previous conversation that ran out of context.\n\n<summary>old</summary>"},` +
		`{"role":"user","content":[` + reminder + `,{"type":"text","text":` + jsonQuote(prompt) + `}]},` +
		`{"role":"system","content":[{"type":"text","text":"` + sys2 + `"}]},` +
		`{"role":"user","content":[{"type":"text","text":` + jsonQuote(summaryPrompt) + `}]}` +
		`],` + top + `}`
}

// A compaction summary request is a side call even though it offers tools
// and carries the conversation, so replay passes it as the harness sent it,
// with no history and no history.compacted verdict. It never fixes the main
// thread's identity: the agent's own first request still splices.
func TestClaudeCompactionSummaryIsASideCall(t *testing.T) {
	summaryPrompt := claudeCompactionPrompt(t)
	prior := `{"role":"user","content":[` + reminder + `,{"type":"text","text":"This session is being continued from a previous conversation that ran out of context.\n\n<summary>old</summary>"}]}`
	prompt := `{"role":"user","content":[{"type":"text","text":"remember the word kiwi"}]}`
	summary := claudeSummaryReq(summaryPrompt, prior, prompt)

	t.Run("judged on the first turn", func(t *testing.T) {
		src := newSource()
		src.addTurn("t1", "remember the word kiwi", "")
		r := New(src)
		if rw := r.Rewrite("s", "t1", []byte(t2First("remember the word kiwi")), allBetas); rw.Refuse != nil {
			t.Fatalf("the main request was refused: %+v", rw.Events)
		}
		rw := r.Rewrite("s", "t1", []byte(summary), allBetas)
		if rw.Body != nil || rw.Refuse != nil || len(rw.Events) != 0 {
			t.Fatalf("the summary request was changed or judged: body %v refuse %+v events %+v", rw.Body, rw.Refuse, rw.Events)
		}
	})

	t.Run("first before the main request", func(t *testing.T) {
		_, r := twoTurns(t)
		summary := claudeSummaryReq(summaryPrompt, prior,
			`{"role":"user","content":[{"type":"text","text":"which word?"}]}`)
		rw := r.Rewrite("s", "t2", []byte(summary), allBetas)
		if rw.Body != nil || rw.Refuse != nil || len(rw.Events) != 0 {
			t.Fatalf("the summary request was changed or refused: body %v refuse %+v events %+v", rw.Body, rw.Refuse, rw.Events)
		}
		rw = r.Rewrite("s", "t2", []byte(t2First("which word?")), allBetas)
		if rw.Body == nil || rw.Refuse != nil {
			t.Fatalf("the agent's own first request was not spliced after the summary: %+v", rw.Events)
		}
	})

	t.Run("after the history is carried", func(t *testing.T) {
		_, r := twoTurns(t)
		main := r.Rewrite("s", "t2", []byte(t2First("which word?")), allBetas)
		if main.Body == nil || main.Refuse != nil {
			t.Fatalf("the main request was not spliced: %+v", main.Events)
		}
		// Laid out like a fresh main request and carrying a prior summary, the
		// summary must still go on as sent, with no history injected and no
		// history.compacted verdict.
		summary := claudeSummaryAtPrompt(summaryPrompt, "which word?")
		rw := r.Rewrite("s", "t2", []byte(summary), allBetas)
		if rw.Body != nil || rw.Refuse != nil || len(rw.Events) != 0 {
			t.Fatalf("the summary request was changed, refused or judged: body %v refuse %+v events %+v", rw.Body, rw.Refuse, rw.Events)
		}
	})
}

// The summary guard holds at every parsing decision: the request is not main,
// carries no compaction verdict of its own, and never supplies the main
// thread's identity or history base.
func TestClaudeCompactionSummaryIsNotMainOrCompacted(t *testing.T) {
	summaryPrompt := claudeCompactionPrompt(t)
	const prompt = "remember the word kiwi"
	prior := `{"role":"user","content":[` + reminder + `,{"type":"text","text":"This session is being continued from a previous conversation that ran out of context.\n\n<summary>old</summary>"}]}`
	body := claudeSummaryReq(summaryPrompt, prior,
		`{"role":"user","content":[{"type":"text","text":`+jsonQuote(prompt)+`}]}`)

	src := newSource()
	src.addTurn("t1", prompt, "")
	r := New(src)
	ti, err := r.turn("s", "t1")
	if err != nil {
		t.Fatal(err)
	}
	req, ok := r.parse([]byte(body), prompt)
	if !ok {
		t.Fatal("the summary request could not be parsed")
	}
	if !req.summary || !req.side() || req.main || req.summarised {
		t.Fatalf("summary %v side %v main %v summarised %v, want only summary and side", req.summary, req.side(), req.main, req.summarised)
	}
	if isMain(req, req.id, true) {
		t.Error("the summary request was judged main")
	}
	if r.compacted(call{a: store.Call{Compacted: true}, req: req}, ti) {
		t.Error("a recorded history.compacted made the summary request compacted")
	}
	if evs := r.judge("s", ti, []byte(body)); len(evs) != 0 {
		t.Errorf("the summary request was judged a compaction: %+v", evs)
	}

	// A stored summary call is never the main thread's identity.
	src.addCall(t, "t1", "x-summary", body, "", "")
	ft := src.turns["t1"]
	ft.exchanges[0].Compacted = true
	src.turns["t1"] = ft
	restarted := New(src)
	ti, err = restarted.turn("s", "t1")
	if err != nil {
		t.Fatal(err)
	}
	id, found, unread, err := restarted.storedIdentity(src.turns["t1"].exchanges, ti)
	if err != nil || found || unread || id != "" {
		t.Errorf("storedIdentity = %q found %v unread %v err %v, want none", id, found, unread, err)
	}
	const freshID = "the agent's own first line"
	got, known, err := restarted.mainIdentity("s", ti, freshID, true)
	if err != nil || !known || got != freshID {
		t.Errorf("mainIdentity = %q known %v err %v, want the fresh request's %q", got, known, err, freshID)
	}
}

// A summary request and its reply stay out of the next turn's history: the
// newest main-thread call before them is the base.
func TestClaudeCompactionSummaryIsNotTheHistoryBase(t *testing.T) {
	summaryPrompt := claudeCompactionPrompt(t)
	src, r := twoTurns(t)
	main := r.Rewrite("s", "t2", []byte(t2First("which word?")), allBetas)
	if main.Body == nil || main.Refuse != nil {
		t.Fatalf("the main request was not spliced: %+v", main.Events)
	}
	src.addCall(t, "t2", "y0", string(main.Body), `{"role":"assistant","content":[{"type":"text","text":"kiwi"}]}`, "end_turn")

	prior := `{"role":"user","content":[` + reminder + `,{"type":"text","text":"This session is being continued from a previous conversation that ran out of context.\n\n<summary>old</summary>"}]}`
	summary := claudeSummaryReq(summaryPrompt, prior,
		`{"role":"user","content":[{"type":"text","text":"which word?"}]}`)
	rw := r.Rewrite("s", "t2", []byte(summary), allBetas)
	if rw.Body != nil || rw.Refuse != nil || len(rw.Events) != 0 {
		t.Fatalf("the summary request was changed or judged: body %v refuse %+v events %+v", rw.Body, rw.Refuse, rw.Events)
	}
	src.addCall(t, "t2", "y1", summary, `{"role":"assistant","content":[{"type":"text","text":"CONFIDENTIAL-SUMMARY"}]}`, "end_turn")
	ft := src.turns["t2"]
	ft.exchanges[0].Compacted = true
	src.turns["t2"] = ft
	src.setEnd("t2", store.TurnEnd{Closed: true, ExitCode: intp(0)})

	if plan, err := r.Base("s"); err != nil || plan.Turn != "t2" || plan.Failed != "" {
		t.Fatalf("base %+v %v", plan, err)
	}
	src.addTurn("t3", "and next?", "t2")
	next := r.Rewrite("s", "t3", []byte(t2First("and next?")), allBetas)
	if next.Body == nil || next.Refuse != nil {
		t.Fatalf("the next turn was not spliced: %+v", next.Events)
	}
	msgs := string(field(next.Body, "messages"))
	if strings.Contains(msgs, "CONFIDENTIAL-SUMMARY") || strings.Contains(msgs, "compacted its context") || !strings.Contains(msgs, "kiwi") {
		t.Errorf("the history used the summary call or lost the main reply:\n%s", msgs)
	}
}

// A turn whose only stored call is a summary request made no main-thread call:
// its history is not built from the summary, even though the request offers
// tools and carries the prompt.
func TestClaudeCompactionSummaryOnlyIsNotActedOn(t *testing.T) {
	summaryPrompt := claudeCompactionPrompt(t)
	src := newSource()
	src.addTurn("t1", "remember the word kiwi", "")
	summary := claudeSummaryReq(summaryPrompt,
		`{"role":"user","content":[{"type":"text","text":"remember the word kiwi"}]}`)
	src.addCall(t, "t1", "x-summary", summary, `{"role":"assistant","content":[{"type":"text","text":"CONFIDENTIAL-SUMMARY"}]}`, "end_turn")
	src.setEnd("t1", store.TurnEnd{Closed: true, ExitCode: intp(1)})
	h, err := New(src).history("s", "t1", false)
	if err != nil {
		t.Fatalf("history: %v", err)
	}
	joined := ""
	for _, m := range h.messages {
		joined += string(m)
	}
	if strings.Contains(joined, "CONFIDENTIAL-SUMMARY") || !strings.Contains(joined, "remember the word kiwi") || !strings.Contains(joined, "not acted on") {
		t.Errorf("history was not the turn's prompt and not-acted-on note:\n%s", joined)
	}
}
