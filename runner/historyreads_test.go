package runner

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/staysup/agentbus/body"
	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/gateway"
	"github.com/staysup/agentbus/notice"
	"github.com/staysup/agentbus/replay"
	"github.com/staysup/agentbus/store"
	"github.com/staysup/agentbus/testwait"
)

// How many times continuing a session reads control, and how much (#1035).
// Control's record is a real store, read through the runner protocol
// (jobs.Answer), and the runner's own replay reads it as a runner does: its
// plan before the turn starts (BaseFor), then the turn's first model call.

// historyEnv is the system message Claude Code sends after the prompt.
const historyEnv = `{"role":"system","content":[{"type":"text","text":"# Environment\nenv\n\nToday's date is d."}]}`

const historyTools = `{"name":"Bash","input_schema":{"type":"object"}}`

// userText is a user message of one text block.
func userText(text string) string {
	q, _ := json.Marshal(text)
	return `{"role":"user","content":[{"type":"text","text":` + string(q) + `}]}`
}

// storedCall is one model call of a turn: its messages, its reply and how
// the reply stopped.
type storedCall struct {
	msgs  []string
	reply string
	stop  string
	late  bool // its reply is not stored by seedTurn: it comes later
}

// seedTurn records a finished turn of session in st: its start, its calls,
// each stored with its request and reply, and its end.
func seedTurn(t *testing.T, st *store.Store, session, turn, from, prompt string, calls []storedCall) {
	t.Helper()
	seedToldTurn(t, st, session, turn, from, "", prompt, calls)
}

// seedToldTurn is seedTurn for a turn that was told something before its
// prompt (turn.started's context).
func seedToldTurn(t *testing.T, st *store.Store, session, turn, from, told, prompt string, calls []storedCall) {
	t.Helper()
	now := time.Now().UTC()
	evs := []event.Event{{ID: "ts-" + turn, Kind: event.TurnStarted, Session: session, Turn: turn, Time: now, Context: told, Text: prompt, ReplayFrom: from}}
	for i, c := range calls {
		x := fmt.Sprintf("x-%s-%d", turn, i)
		evs = append(evs,
			event.Event{ID: "rq-" + x, Kind: event.ModelRequested, Session: session, Turn: turn, Exchange: x, Time: now},
			event.Event{ID: "rs-" + x, Kind: event.ModelResponded, Session: session, Turn: turn, Exchange: x, Time: now, Status: 200, StopReason: c.stop})
		pieces := []body.Piece{{Kind: body.Tool, Label: "Bash", JSON: json.RawMessage(historyTools)}}
		for _, m := range c.msgs {
			pieces = append(pieces, body.Piece{Kind: body.Message, Label: body.Label(json.RawMessage(m), "role"), JSON: json.RawMessage(m)})
		}
		if err := st.KeepCall(body.Call{Exchange: x, Session: session, Vendor: "anthropic", Time: now, Size: 100,
			Request: body.Request{Top: json.RawMessage(`{"model":"claude-x","stream":true}`), Pieces: pieces}}); err != nil {
			t.Fatal(err)
		}
		if c.late {
			continue
		}
		if err := st.KeepReply(body.Reply{Exchange: x, Status: 200, Stop: c.stop, Time: now, Message: json.RawMessage(c.reply)}); err != nil {
			t.Fatal(err)
		}
	}
	zero := 0
	evs = append(evs, event.Event{ID: "re-" + turn, Kind: event.RunEnded, Session: session, Turn: turn, Time: now, ExitCode: &zero})
	for _, e := range evs {
		if _, _, err := st.Append(e); err != nil {
			t.Fatal(err)
		}
	}
}

// continued is what the next turn of a session read of control: the plan,
// the body its first model call went out with, and control's reads and
// their bytes.
type continued struct {
	plan         replay.Plan
	body         []byte
	reads, bytes int
	// counted and countedBytes are what the runner counted of them, for the
	// steps of the turn's start (attempt.reads).
	counted, countedBytes int64
}

// continueSession starts turn "t_next" of session s1 on a runner whose
// control holds the earlier turns seed records, and makes its first model
// call. budget is the history budget its turn.started records.
func continueSession(t *testing.T, budget float64, seed func(st *store.Store) (from string), prep ...func(c *storeControl, r *Runner, at *attempt)) continued {
	t.Helper()
	w := newOutboxWorld(t)
	c := newStoreControl(t)
	from := seed(c.st)
	r := w.historyRunner(t, c)
	at := relayedAttempt(r)
	at.job.Turn = "t_next"
	for _, p := range prep {
		p(c, r, at)
	}
	r.registerAttempt(at)
	h := NewHistory(w.st)
	h.Use(r)
	rp := replay.New(h)

	plan, err := rp.BaseFor("s1", "t_next")
	if err != nil {
		t.Fatal(err)
	}
	if plan.Turn != from {
		t.Fatalf("the turn continues %q, want %q", plan.Turn, from)
	}
	// The turn's start, recorded before its agent starts: in the runner's
	// store first, and on control.
	start := event.Event{ID: "ts-t_next", Kind: event.TurnStarted, Session: "s1", Turn: "t_next", Time: time.Now().UTC(),
		Text: "and now?", ReplayFrom: from, HistoryBudget: budget}
	for _, st := range []*store.Store{w.st, c.st} {
		if _, _, err := st.Append(start); err != nil {
			t.Fatal(err)
		}
	}
	req := `{"model":"claude-x","messages":[` + userText("and now?") + `,` + historyEnv + `],"tools":[` + historyTools + `],"stream":true}`
	rw := rp.Rewrite("s1", "t_next", []byte(req), gateway.Betas{InlineTools: true, TurnControl: true})
	if rw.Refuse != nil {
		t.Fatalf("the first call was refused: %s", rw.Refuse.Body)
	}
	if rw.Body == nil {
		t.Fatal("the first call carries no history")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	out := continued{plan: plan, body: rw.Body, reads: c.reads, bytes: c.bytes}
	out.counted, out.countedBytes = at.reads.Reads()

	// The same turn, its history built from control's own store: the body
	// the model gets is the same, byte for byte.
	local := replay.New(c.st)
	if got := local.Rewrite("s1", "t_next", []byte(req), gateway.Betas{InlineTools: true, TurnControl: true}); !bytes.Equal(got.Body, rw.Body) {
		t.Fatalf("the history read through the runner differs from control's own:\n%s\n%s", rw.Body, got.Body)
	}
	return out
}

// longSession records turns finished turns, the last one's history long, so
// the next turn's budget shortens it and finds each turn by its prompt.
func longSession(turns int) func(st *store.Store) string {
	return func(st *store.Store) string {
		return seedMany(st, turns)
	}
}

func seedMany(st *store.Store, turns int) string {
	from := ""
	now := time.Now().UTC()
	var evs []event.Event
	for i := 1; i < turns; i++ {
		turn := fmt.Sprintf("t_%05d", i)
		evs = append(evs, event.Event{ID: "ts-" + turn, Kind: event.TurnStarted, Session: "s1", Turn: turn, Time: now,
			Text: fmt.Sprintf("turn %d", i), ReplayFrom: from})
		from = turn
	}
	for _, e := range evs {
		if _, _, err := st.Append(e); err != nil {
			panic(err)
		}
	}
	return from
}

// The two cases of #1035, each continued once. A long session (4,000 turns)
// and a long last turn (120 calls whose requests repeat each other) each
// read control a few times, the same few whatever the count, and the first
// model call reads nothing Base read.
func TestContinuingReadsControlAFewTimes(t *testing.T) {
	long := strings.Repeat("a long answer. ", 2000) // over the budget below
	last := func(n int) func(st *store.Store) string {
		return func(st *store.Store) string {
			from := seedMany(st, 4)
			turn := "t_last"
			msgs := []string{userText("the last turn"), historyEnv}
			var calls []storedCall
			for i := 1; i < n; i++ {
				use := fmt.Sprintf(`{"role":"assistant","content":[{"type":"tool_use","id":"tu_%d","name":"Bash","input":{"command":"echo %d"}}]}`, i, i)
				calls = append(calls, storedCall{msgs: append([]string{}, msgs...), reply: use, stop: "tool_use"})
				msgs = append(msgs, use, fmt.Sprintf(`{"role":"user","content":[{"type":"tool_result","tool_use_id":"tu_%d","content":"output %d %s"}]}`, i, i, strings.Repeat("x", 4000)))
			}
			calls = append(calls, storedCall{msgs: msgs, reply: `{"role":"assistant","content":[{"type":"text","text":"done"}]}`, stop: "end_turn"})
			seedTurn(t, st, "s1", turn, from, "the last turn", calls)
			return turn
		}
	}
	session := func(n int, first string) func(st *store.Store) string {
		return func(st *store.Store) string {
			from := seedMany(st, n)
			seedTurn(t, st, "s1", "t_last", from, "the last turn", []storedCall{{
				msgs:  []string{first, historyEnv},
				reply: `{"role":"assistant","content":[{"type":"text","text":"` + long + `"}]}`, stop: "end_turn"}})
			return "t_last"
		}
	}
	plain := userText("the last turn")
	// Its CLAUDE.md, which the next turn has no more.
	instructed := strings.Replace(plain, `[`, `[{"type":"text","text":"<system-reminder>\nContents of CLAUDE.md: be brief.\n</system-reminder>"},`, 1)
	for _, tc := range []struct {
		name         string
		small, big   func(st *store.Store) string
		budget       float64
		smallN, bigN int
	}{
		{"a long session", session(10, plain), session(4000, plain), 0.01, 10, 4000},
		{"a long session whose instructions changed", session(10, instructed), session(4000, instructed), 0.01, 10, 4000},
		{"a long last turn", last(10), last(120), 0.01, 10, 120},
	} {
		t.Run(tc.name, func(t *testing.T) {
			small := continueSession(t, tc.budget, tc.small)
			big := continueSession(t, tc.budget, tc.big)
			t.Logf("%d: %d reads, %d bytes; %d: %d reads, %d bytes", tc.smallN, small.reads, small.bytes, tc.bigN, big.reads, big.bytes)
			if big.reads != small.reads {
				t.Errorf("continuing read control %d times at %d and %d times at %d: the count grows", small.reads, tc.smallN, big.reads, tc.bigN)
			}
			if big.reads > 4 {
				t.Errorf("continuing read control %d times, want at most 4", big.reads)
			}
		})
	}
}

// A turn that was told its rules in its message: the shortened history shows
// the person's own words of it, read through the runner too, where control
// says with each turn's start how much comes before them (replay.Start's
// Context).
func TestAShortenedHistoryReadFromControlShowsThePersonsWords(t *testing.T) {
	told := notice.Told("Rules from the key above yours: be brief.")
	got := continueSession(t, 0.02, func(st *store.Store) string {
		var msgs []string
		from := ""
		for i := 1; i <= 8; i++ {
			turn, words := fmt.Sprintf("t_%d", i), fmt.Sprintf("the words of turn %d", i)
			msgs = append(msgs, userText(told+words), historyEnv)
			reply := `{"role":"assistant","content":[{"type":"text","text":"` + strings.Repeat("an answer. ", 1000) + `"}]}`
			seedToldTurn(t, st, "s1", turn, from, told, words, []storedCall{{msgs: append([]string{}, msgs...), reply: reply, stop: "end_turn"}})
			msgs = append(msgs, reply)
			from = turn
		}
		return from
	})
	if !bytes.Contains(got.body, []byte(`Turn t_2. The person wrote:\nthe words of turn 2\n`)) {
		t.Errorf("the log of turn 2 does not show the person's words alone: %.3000s", got.body)
	}
}

// A read of control made for a model call stops once the call's agent
// leaves (#1036): control that does not answer holds it no longer than the
// call's context.
func TestAReadStopsWithItsCall(t *testing.T) {
	w := newOutboxWorld(t)
	entered, release := make(chan struct{}, 1), make(chan struct{})
	r := w.historyRunner(t, http.HandlerFunc(func(rw http.ResponseWriter, q *http.Request) {
		entered <- struct{}{}
		select {
		case <-q.Context().Done():
		case <-release:
		}
	}))
	t.Cleanup(func() { close(release) })
	at := relayedAttempt(r)
	at.job.Turn = "t_next"
	r.registerAttempt(at)
	h := NewHistory(w.st)
	h.Use(r)
	ctx, leave := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, err := h.WithContext(ctx).SessionTurns("s1")
		done <- err
	}()
	testwait.Recv(t, "the read reached control", entered)
	leave()
	if err := testwait.Recv(t, "the read", done); err == nil {
		t.Fatal("a read whose call was left answered")
	}
}

// smallReads lowers the runner's read limit to 1 MiB, so a read past the
// limit stays small in a test.
func smallReads(t *testing.T) {
	limit := readLimit
	readLimit = 1 << 20
	t.Cleanup(func() { readLimit = limit })
}

// What one read of the old protocol could read, a read of the new one reads
// too, in one stream each: a turn of several large calls, none of which
// repeats another, where each call alone is within the read limit and all of
// them are not; and the prompts of thousands of turns that share a key, each
// different (spaces around it), which together are over the limit. The
// reads are the same few, whatever the bytes, and the history is the one
// control's own store builds.
func TestReadsPastTheLimitGoInOneStream(t *testing.T) {
	smallReads(t)
	big := func(i int) string { return strings.Repeat(string(rune('a'+i)), 500<<10) }
	for _, tc := range []struct {
		name string
		seed func(st *store.Store) string
	}{
		{"several large calls in one turn", func(st *store.Store) string {
			from := seedMany(st, 4)
			var calls []storedCall
			for i := range 6 {
				use := fmt.Sprintf(`{"role":"assistant","content":[{"type":"tool_use","id":"tu_%d","name":"Bash","input":{}}]}`, i)
				res := fmt.Sprintf(`{"role":"user","content":[{"type":"tool_result","tool_use_id":"tu_%d","content":%q}]}`, i, big(i))
				stop, reply := "tool_use", fmt.Sprintf(`{"role":"assistant","content":[{"type":"text","text":"call %d"}]}`, i)
				if i == 5 {
					stop = "end_turn"
				}
				calls = append(calls, storedCall{msgs: []string{userText("the last turn"), historyEnv, use, res}, reply: reply, stop: stop})
			}
			seedTurn(t, st, "s1", "t_last", from, "the last turn", calls)
			return "t_last"
		}},
		{"thousands of long prompts of one key", func(st *store.Store) string {
			prompt := strings.Repeat("the same long prompt ", 50)
			now := time.Now().UTC()
			from := ""
			for i := range 3000 {
				turn := fmt.Sprintf("t_%05d", i)
				text := strings.Repeat("\n", i/55) + prompt + strings.Repeat(" ", i%55)
				if _, _, err := st.Append(event.Event{ID: "ts-" + turn, Kind: event.TurnStarted, Session: "s1", Turn: turn, Time: now, Text: text, ReplayFrom: from}); err != nil {
					t.Fatal(err)
				}
				from = turn
			}
			seedTurn(t, st, "s1", "t_last", from, prompt, []storedCall{{
				msgs:  []string{userText(prompt), historyEnv},
				reply: `{"role":"assistant","content":[{"type":"text","text":"` + strings.Repeat("a long answer. ", 2000) + `"}]}`, stop: "end_turn"}})
			return "t_last"
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := continueSession(t, 0.01, tc.seed)
			t.Logf("%d reads, %d bytes", got.reads, got.bytes)
			if int64(got.bytes) <= readLimit {
				t.Fatalf("%d bytes were read, within the limit of %d: the test proves nothing", got.bytes, readLimit)
			}
			if got.reads > 4 {
				t.Errorf("%d reads for %d bytes, want at most 4: session_turns, turn_record, turn_starts, turn_prompts", got.reads, got.bytes)
			}
		})
	}
}
