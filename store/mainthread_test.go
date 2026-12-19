package store

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/staysup/agentbus/body"
	"github.com/staysup/agentbus/event"
)

// A call of turn t1 in session s: its request is kept with a system prompt
// and messages, then its model.requested and its reply are recorded.
type testCall struct {
	exchange, model, client string
	system                  string // the system prompt's text, after Claude Code's billing block
	msgs                    []string
	reply                   string
}

func keepCalls(t *testing.T, s *Store, prompt string, calls ...testCall) {
	t.Helper()
	mustAppend(t, s, started("s", "t1", prompt))
	for _, c := range calls {
		pieces := []body.Piece{
			{Kind: body.System, Label: "text", JSON: json.RawMessage(`{"type":"text","text":"x-billing: ` + c.exchange + `"}`)},
			{Kind: body.System, Label: "text", JSON: json.RawMessage(`{"type":"text","text":"` + c.system + `"}`)},
		}
		for _, m := range c.msgs {
			pieces = append(pieces, body.Piece{Kind: body.Message, Label: body.Label(json.RawMessage(m), "role"), JSON: json.RawMessage(m)})
		}
		if err := s.KeepCall(body.Call{Exchange: c.exchange, Session: "s", Vendor: "anthropic", Time: time.Now(),
			Request: body.Request{Top: json.RawMessage(`{}`), Pieces: pieces}}); err != nil {
			t.Fatal(err)
		}
		q := modelCall("s", "t1", c.exchange, c.model)
		q.Client = c.client
		mustAppend(t, s, q)
		r := modelReply("s", "t1", c.exchange, c.reply)
		r.Client = c.client
		mustAppend(t, s, r)
	}
}

func user(text string) string {
	return `{"role":"user","content":[{"type":"text","text":"` + text + `"}]}`
}
func system(text string) string { return `{"role":"system","content":"` + text + `"}` }

// checkReply asks Turns, TurnText and Transcript for the turn's model and reply.
func checkReply(t *testing.T, s *Store, model, reply string) {
	t.Helper()
	l, err := s.Turns(TurnQuery{Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if x := byID(l)["t1"]; x.Model != model {
		t.Errorf("Turns: model %q, want %q", x.Model, model)
	}
	if _, r, _, err := s.TurnText("s", "t1"); err != nil || r != reply {
		t.Errorf("TurnText: reply %q err %v, want %q", r, err, reply)
	}
	tr, err := s.Transcript("s")
	if err != nil || len(tr) != 1 || tr[0].Reply != reply || tr[0].Model != model {
		t.Errorf("Transcript: %+v err %v, want %q from %q", tr, err, reply, model)
	}
}

const (
	agentPrompt = "You are Claude Code."
	prompt      = "add multiply"
)

// #104: a Stop hook calls the model after the agent's answer. Its call is
// the turn's last, but not the main thread's.
func TestHookCallAfterTheAnswerIsNotTheReply(t *testing.T) {
	s := newStore(t)
	keepCalls(t, s, prompt,
		testCall{"x1", "claude-sonnet-5-5", "claude-cli/2.1.332", agentPrompt,
			[]string{user(prompt), system("hooks")}, "I added multiply(a, b)."},
		testCall{"x2", "claude-opus-5-5", "Python-urllib/3.12", "Review this diff.",
			[]string{user("diff --git a/m.py")}, `{"hasVulnerabilities":false}`})
	checkReply(t, s, "claude-sonnet-5-5", "I added multiply(a, b).")
}

// A sub-agent that answers last, with the agent's own client, and a hook
// before the main thread that is given the prompt: neither is the main
// thread's (its system prompt is not the one the oldest main-layout call
// has), so the reply is the main thread's last call.
func TestSubAgentLastIsNotTheReply(t *testing.T) {
	s := newStore(t)
	keepCalls(t, s, prompt,
		testCall{"x0", "claude-haiku-5-5", "Python-urllib/3.12", "Check the prompt.",
			[]string{user(prompt)}, "ok"},
		testCall{"x1", "claude-sonnet-5-5", "claude-cli/2.1.332", agentPrompt,
			[]string{user(prompt), system("hooks")}, "Let me look for the tests."},
		testCall{"x2", "claude-sonnet-5-5", "claude-cli/2.1.332", agentPrompt,
			[]string{user(prompt), system("hooks"), `{"role":"assistant","content":"Let me look for the tests."}`, user("go on")},
			"I added multiply(a, b)."},
		testCall{"x3", "claude-haiku-5-5", "claude-cli/2.1.332", "You are a search agent.",
			[]string{user("Find the tests of m.py.")}, "tests/test_m.py"})
	checkReply(t, s, "claude-sonnet-5-5", "I added multiply(a, b).")
}

// No call has the main layout (no call carries the prompt with a system
// message): the main thread cannot be told apart, and the turn's last call
// stands, as before #104.
func TestNoMainLayoutKeepsTheLastCall(t *testing.T) {
	s := newStore(t)
	keepCalls(t, s, prompt,
		testCall{"x1", "claude-sonnet-5-5", "claude-cli/2.1.332", agentPrompt,
			[]string{user("something else")}, "first"},
		testCall{"x2", "claude-opus-5-5", "claude-cli/2.1.332", "Another prompt.",
			[]string{user("more")}, "last"})
	checkReply(t, s, "claude-opus-5-5", "last")
}

// A turn whose calls are not stored (bodies not kept) keeps its last call.
func TestUnstoredCallsKeepTheLastCall(t *testing.T) {
	s := newStore(t)
	mustAppend(t, s, started("s", "t1", prompt))
	for _, c := range [][3]string{{"x1", "m1", "first"}, {"x2", "m2", "last"}} {
		mustAppend(t, s, modelCall("s", "t1", c[0], c[1]))
		mustAppend(t, s, modelReply("s", "t1", c[0], c[2]))
	}
	checkReply(t, s, "m2", "last")
}

// Claude Code's reminder layout: no role-system message, its reminders in the
// user message with the prompt. That call still has the main layout (as in
// replay), so a hook's call after it is not the reply.
func TestReminderLayoutIsTheMainThread(t *testing.T) {
	s := newStore(t)
	reminded := `{"role":"user","content":[{"type":"text","text":"<system-reminder>hooks</system-reminder>"},{"type":"text","text":"` + prompt + `"}]}`
	keepCalls(t, s, prompt,
		testCall{"x1", "claude-sonnet-5-5", "claude-cli/2.1.332", agentPrompt,
			[]string{reminded}, "I added multiply(a, b)."},
		testCall{"x2", "claude-opus-5-5", "Python-urllib/3.12", "Review this diff.",
			[]string{user("diff --git a/m.py")}, `{"hasVulnerabilities":false}`})
	checkReply(t, s, "claude-sonnet-5-5", "I added multiply(a, b).")
}

// A side call (a harness's check of a command) after the main thread's
// answer, with the main thread's own system prompt: it is never the main
// thread's call, so the reply stays the agent's answer.
func TestSideCallIsNotTheMainThread(t *testing.T) {
	s := newStore(t)
	keepCalls(t, s, prompt,
		testCall{"x1", "claude-sonnet-5-5", "claude-cli/2.1.332", agentPrompt,
			[]string{user(prompt), system("hooks")}, "I added multiply(a, b)."},
		testCall{"x2", "claude-opus-5-5", "Python-urllib/3.12", "Review this diff.",
			[]string{user("diff --git a/m.py")}, `{"hasVulnerabilities":false}`})
	if err := s.KeepCall(body.Call{Exchange: "x3", Session: "s", Vendor: "anthropic", Time: time.Now(),
		Request: body.Request{Top: json.RawMessage(`{}`), Pieces: []body.Piece{
			{Kind: body.System, Label: "text", JSON: json.RawMessage(`{"type":"text","text":"x-billing: x3"}`)},
			{Kind: body.System, Label: "text", JSON: json.RawMessage(`{"type":"text","text":"` + agentPrompt + `"}`)},
			{Kind: body.Message, Label: "user", JSON: json.RawMessage(user("is ls safe?"))},
		}}}); err != nil {
		t.Fatal(err)
	}
	q := modelCall("s", "t1", "x3", "claude-haiku-5-5")
	q.Side = true
	mustAppend(t, s, q)
	mustAppend(t, s, modelReply("s", "t1", "x3", "yes"))
	checkReply(t, s, "claude-sonnet-5-5", "I added multiply(a, b).")
}

// A hook answers after the main thread, then a side call is refused and the
// harness stops: the turn's model is the main thread's, and its failure
// reason stays the side call's refusal (CodeRabbit, #348 on 8f0c4ef).
func TestMainThreadModelKeepsTheNewestRefusal(t *testing.T) {
	s := newStore(t)
	keepCalls(t, s, prompt,
		testCall{"x1", "claude-sonnet-5-5", "claude-cli/2.1.332", agentPrompt,
			[]string{user(prompt), system("hooks")}, "I added multiply(a, b)."},
		testCall{"x2", "claude-opus-5-5", "Python-urllib/3.12", "Review this diff.",
			[]string{user("diff --git a/m.py")}, `{"hasVulnerabilities":false}`})
	q := modelCall("s", "t1", "x3", "claude-haiku-5-5")
	q.Side = true
	mustAppend(t, s, q)
	r := modelReply("s", "t1", "x3", "")
	r.Side, r.Status, r.Error = true, 429, "rate limited"
	mustAppend(t, s, r)
	exit := 1
	mustAppend(t, s, event.Event{ID: "rs", Kind: event.RunStarted, Session: "s", Turn: "t1", Hold: "h1", Harness: "claude"})
	mustAppend(t, s, event.Event{ID: "re", Kind: event.RunEnded, Session: "s", Turn: "t1", Hold: "h1", ExitCode: &exit, State: RunFailed})
	l, err := s.Turns(TurnQuery{Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if got := byID(l)["t1"]; got.State != TurnFailed || got.Error != "rate limited" || got.Model != "claude-sonnet-5-5" {
		t.Errorf("turn: state %q error %q model %q, want failed for the side call's refusal, on the main thread's model", got.State, got.Error, got.Model)
	}
}
