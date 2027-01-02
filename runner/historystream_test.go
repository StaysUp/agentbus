package runner

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/staysup/agentbus/body"
	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/jobs"
	"github.com/staysup/agentbus/replay"
	"github.com/staysup/agentbus/store"
	"github.com/staysup/agentbus/testwait"
)

// A read of a turn's record is one stream from one walk of control's record
// (jobs.Stream): what arrives in the record while it is walked leaves the
// stream agreeing with itself, and a stream that does not end whole is
// thrown away and read again.

// hookReader is control's store with hooks in the middle of a walk.
type hookReader struct {
	*store.Store
	onCall  func(exchange string) error               // before each call is read
	onStart func(n int, row store.TurnStartRow) error // before the nth turn start goes out
}

func (h *hookReader) CallContext(x string, full bool) (store.CallContext, bool, error) {
	if h.onCall != nil {
		if err := h.onCall(x); err != nil {
			return store.CallContext{}, false, err
		}
	}
	return h.Store.CallContext(x, full)
}

func (h *hookReader) TurnStarts(session string, keys func(string, int) []string, each func(store.TurnStartRow) error) error {
	n := 0
	return h.Store.TurnStarts(session, keys, func(r store.TurnStartRow) error {
		n++
		if h.onStart != nil {
			if err := h.onStart(n, r); err != nil {
				return err
			}
		}
		return each(r)
	})
}

// reading makes the attempt's reads wait for control as a running turn's
// do (await), with no wait between tries.
func reading(c *storeControl, r *Runner, at *attempt) {
	r.clock = noWait
	at.run = context.Background()
}

// useTu1 is the first call's reply of threeCallTurn's last turn.
const useTu1 = `{"role":"assistant","content":[{"type":"tool_use","id":"tu_1","name":"Bash","input":{}}]}`

// lateReply is the reply the middle call's late store keeps: a piece of its
// own, which no request holds, so it takes a place of its own in a walk.
const lateReply = `{"role":"assistant","content":[{"type":"text","text":"a reply of its own"},{"type":"tool_use","id":"tu_2","name":"Bash","input":{}}]}`

// threeCallTurn records a session of four turns and a last one of three
// calls, the reply of its middle call (x-t_last-1) not stored yet; late
// stores it. The newest call's request holds what the replay needs.
func threeCallTurn(t *testing.T) (seed func(st *store.Store) string, late func(st *store.Store)) {
	result := func(id string) string {
		return `{"role":"user","content":[{"type":"tool_result","tool_use_id":"` + id + `","content":"ok"}]}`
	}
	useTu2 := `{"role":"assistant","content":[{"type":"tool_use","id":"tu_2","name":"Bash","input":{}}]}`
	seed = func(st *store.Store) string {
		from := seedMany(st, 4)
		seedTurn(t, st, "s1", "t_last", from, "the last turn", []storedCall{
			{msgs: []string{userText("the last turn"), historyEnv}, reply: useTu1, stop: "tool_use"},
			{msgs: []string{userText("the last turn"), historyEnv, useTu1, result("tu_1")}, reply: lateReply, stop: "tool_use", late: true},
			{msgs: []string{userText("the last turn"), historyEnv, useTu1, result("tu_1"), useTu2, result("tu_2")},
				reply: `{"role":"assistant","content":[{"type":"text","text":"done"}]}`, stop: "end_turn"},
		})
		return "t_last"
	}
	late = func(st *store.Store) {
		if err := st.KeepReply(body.Reply{Exchange: "x-t_last-1", Status: 200, Stop: "tool_use", Time: time.Now().UTC(), Message: []byte(lateReply)}); err != nil {
			t.Fatal(err)
		}
	}
	return seed, late
}

// A reply that arrives in the record between the walk's two calls of a turn
// (the review of #1043's probe: the paged read refused the piece references
// that came after it): the stream agrees with itself, and the history is the
// one control's own store builds of the finished record.
func TestAReplyThatArrivesInTheMiddleOfAWalk(t *testing.T) {
	seed, late := threeCallTurn(t)
	arrived := false
	continueSession(t, 0.01, seed, func(c *storeControl, r *Runner, at *attempt) {
		c.reader = &hookReader{Store: c.st, onCall: func(x string) error {
			// The calls go newest first: the middle one's reply is
			// stored once it went out without it, as the oldest is read.
			if x == "x-t_last-0" && !arrived {
				arrived = true
				late(c.st)
			}
			return nil
		}}
	})
	if !arrived {
		t.Fatal("the walk read no call: the test proves nothing")
	}
}

// A turn.started that arrives while the session's turns are walked: each
// turn comes once to the runner, and the new one not at all, past a batch
// of the store's walk too (the review's second probe: with pages, a turn
// came twice).
func TestATurnThatStartsInTheMiddleOfAWalk(t *testing.T) {
	c := newStoreControl(t)
	seedMany(c.st, 1500)
	arrived := false
	c.reader = &hookReader{Store: c.st, onStart: func(n int, row store.TurnStartRow) error {
		if n == 2 && !arrived {
			arrived = true
			if _, _, err := c.st.Append(event.Event{ID: "ts-t_late", Kind: event.TurnStarted, Session: "s1", Turn: "t_late", Time: time.Now().UTC(), Text: "late"}); err != nil {
				return err
			}
		}
		return nil
	}}
	starts := turnStartsThrough(t, c)
	if !arrived || len(starts) < 1499 {
		t.Fatalf("%d turns were read: the test proves nothing", len(starts))
	}
	seen := map[string]bool{}
	for _, s := range starts {
		if seen[s.Turn] || s.Turn == "t_late" {
			t.Fatalf("turn %s came twice, or came after the walk began", s.Turn)
		}
		seen[s.Turn] = true
	}
}

// turnStartsThrough reads session s1's turn starts through the runner from
// control c, as a running turn does.
func turnStartsThrough(t *testing.T, c *storeControl) []replay.Start {
	t.Helper()
	w := newOutboxWorld(t)
	r := w.historyRunner(t, c)
	at := relayedAttempt(r)
	at.job.Turn = "t_next"
	r.registerAttempt(at)
	h := NewHistory(w.st)
	h.Use(r)
	starts, err := h.TurnStarts("s1")
	if err != nil {
		t.Fatal(err)
	}
	return starts
}

// A stream cut before its last line (control failed after its first line,
// and ended the connection) is thrown away, and read again whole.
func TestAStreamCutBeforeItsEndIsReadAgain(t *testing.T) {
	seed, _ := threeCallTurn(t)
	whole := func(st *store.Store) string {
		from := seed(st)
		_, late := threeCallTurn(t)
		late(st)
		return from
	}
	base := continueSession(t, 0.01, whole, reading)
	var cut atomic.Bool
	got := continueSession(t, 0.01, whole, reading, func(c *storeControl, r *Runner, at *attempt) {
		c.reader = &hookReader{Store: c.st, onCall: func(string) error {
			if cut.CompareAndSwap(false, true) {
				return errors.New("the store failed")
			}
			return nil
		}}
	})
	if !cut.Load() {
		t.Fatal("no stream was cut: the test proves nothing")
	}
	if got.reads != base.reads+1 {
		t.Fatalf("%d reads, want %d: the cut stream and the whole one", got.reads, base.reads+1)
	}
}

// The history step counts what the streams really read (#1033): one read
// for each stream control opened, a stream cut and read again twice, and
// the bytes that arrived, those of the cut stream too. Whole, they are
// control's own count of what it answered; with the cut, as many reads, and
// no byte more than control wrote.
func TestTheHistoryStepCountsACutStreamAgain(t *testing.T) {
	seed, _ := threeCallTurn(t)
	whole := func(st *store.Store) string {
		from := seed(st)
		_, late := threeCallTurn(t)
		late(st)
		return from
	}
	base := continueSession(t, 0.01, whole, reading)
	if base.counted != int64(base.reads) || base.countedBytes != int64(base.bytes) || base.counted == 0 {
		t.Fatalf("whole: the runner counted %d reads of %d bytes, control answered %d of %d", base.counted, base.countedBytes, base.reads, base.bytes)
	}
	var cut atomic.Bool
	got := continueSession(t, 0.01, whole, reading, func(c *storeControl, r *Runner, at *attempt) {
		c.reader = &hookReader{Store: c.st, onCall: func(string) error {
			if cut.CompareAndSwap(false, true) {
				return errors.New("the store failed")
			}
			return nil
		}}
	})
	if !cut.Load() {
		t.Fatal("no stream was cut: the test proves nothing")
	}
	if got.counted != base.counted+1 || got.counted != int64(got.reads) {
		t.Fatalf("a stream cut once: the runner counted %d reads, want %d, as control's %d", got.counted, base.counted+1, got.reads)
	}
	if got.countedBytes <= base.countedBytes || got.countedBytes > int64(got.bytes) {
		t.Fatalf("a stream cut once: the runner counted %d bytes, want more than the whole reads' %d and at most control's %d", got.countedBytes, base.countedBytes, got.bytes)
	}
}

// A stream that ends without its End line is no answer, whatever lines it
// carried (callStream).
func TestAStreamWithoutItsEndIsNoAnswer(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		markControl(w)
		w.Header().Set("Content-Type", jobs.StreamType)
		fmt.Fprintln(w, `{"turn":"t1","op":"turn_start","found":true,"value":{"prompt":"p"}}`)
	}))
	defer srv.Close()
	n := 0
	_, err := callStream(context.Background(), srv.Client(), nil, srv.URL, "tok", jobs.HistoryRead{Op: jobs.ReadTurnRecord}, 1<<20, func(jobs.HistoryEntry) error { n++; return nil }, nil)
	if !errors.Is(err, errReplyUnread) || n != 1 {
		t.Fatalf("a stream with no End answered %v after %d lines", err, n)
	}
}

// 100,000 turns: their prompts are asked for in parts, none past control's
// limit on a request, and each text comes once in a part.
func TestPromptsOfAHundredThousandTurns(t *testing.T) {
	const n = 100_000
	var parts, longest int
	c := newStoreControl(t)
	var ids []string
	now := time.Now().UTC()
	prompt := strings.Repeat("the same prompt ", 8)
	evs := make([]event.Event, 0, n)
	for i := range n {
		id := fmt.Sprintf("t_%016x", i) // the shape of a turn id
		ids = append(ids, id)
		evs = append(evs, event.Event{ID: "ts-" + id, Kind: event.TurnStarted, Session: "s1", Turn: id, Time: now, Text: prompt})
	}
	if _, err := c.st.AppendOnceAll(evs); err != nil {
		t.Fatal(err)
	}
	w := newOutboxWorld(t)
	r := w.historyRunner(t, http.HandlerFunc(func(rw http.ResponseWriter, q *http.Request) {
		parts++
		longest = max(longest, int(q.ContentLength))
		c.ServeHTTP(rw, q)
	}))
	at := relayedAttempt(r)
	at.job.Turn = "t_next"
	r.registerAttempt(at)
	h := NewHistory(w.st)
	h.Use(r)
	got, err := h.TurnPrompts("s1", ids)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != n {
		t.Fatalf("%d prompts, want %d", len(got), n)
	}
	for _, id := range ids {
		if got[id] != prompt {
			t.Fatalf("turn %s's prompt is %q", id, got[id])
		}
	}
	if longest >= jobs.MaxBody || parts != (n+jobs.MaxPromptTurns-1)/jobs.MaxPromptTurns {
		t.Fatalf("%d parts, the longest %d bytes, want %d parts under %d", parts, longest, n/jobs.MaxPromptTurns, jobs.MaxBody)
	}
	// A line a turn, of its id and the turn whose text it has, and one line
	// with the text: the text goes once a part.
	like := len(`{"turn":"","like":""}`+"\n") + 2*len(ids[0])
	c.mu.Lock()
	defer c.mu.Unlock()
	if per := c.bytes / parts; per > jobs.MaxPromptTurns*like+len(prompt)+64 {
		t.Fatalf("%d bytes a part, want at most %d: the same text went more than once", per, jobs.MaxPromptTurns*like+len(prompt)+64)
	}
}

// A turn larger than a read's 128 MiB limit in all, each of its calls
// within it: the runner reads it through control in one stream, with its
// limit as it is, and control writes it a line at a time, never holding
// more than one (ServeStream): the largest write is one call's piece. Each
// call the runner read is control's, byte for byte, compared one call at a
// time, so the test holds the turn once (under -race, twice the turn ran
// this VM's 3 GiB out).
func TestATurnLargerThanTheReadLimit(t *testing.T) {
	const calls, size = 5, 28 << 20
	var largest, total atomic.Int64
	c := newStoreControl(t)
	from := seedMany(c.st, 3)
	var cs []storedCall
	for i := range calls {
		res := fmt.Sprintf(`{"role":"user","content":[{"type":"tool_result","tool_use_id":"tu_%d","content":"%s"}]}`, i, strings.Repeat(string(rune('a'+i)), size))
		use := fmt.Sprintf(`{"role":"assistant","content":[{"type":"tool_use","id":"tu_%d","name":"Bash","input":{}}]}`, i)
		stop, reply := "tool_use", fmt.Sprintf(`{"role":"assistant","content":[{"type":"text","text":"call %d"}]}`, i)
		if i == calls-1 {
			stop = "end_turn"
		}
		cs = append(cs, storedCall{msgs: []string{userText("the last turn"), historyEnv, use, res}, reply: reply, stop: stop})
	}
	seedTurn(t, c.st, "s1", "t_last", from, "the last turn", cs)
	cs = nil
	c.onWrite = func(n int) {
		total.Add(int64(n))
		if int64(n) > largest.Load() {
			largest.Store(int64(n))
		}
	}
	w := newOutboxWorld(t)
	r := w.historyRunner(t, c)
	at := relayedAttempt(r)
	at.job.Turn = "t_next"
	r.registerAttempt(at)
	h := NewHistory(w.st)
	h.Use(r)
	got, err := h.TurnCalls("s1", "t_last")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != calls {
		t.Fatalf("%d calls, want %d", len(got), calls)
	}
	for _, call := range got {
		mine, ok, err := h.CallContext(call.Exchange, true)
		if err != nil || !ok {
			t.Fatalf("call %s: %v %v", call.Exchange, ok, err)
		}
		theirs, _, err := c.st.CallContext(call.Exchange, true)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(mine.Request, theirs.Request) || len(mine.Pieces) != len(theirs.Pieces) {
			t.Fatalf("call %s differs from control's", call.Exchange)
		}
		for i := range mine.Pieces {
			if mine.Pieces[i].Hash != theirs.Pieces[i].Hash || !bytes.Equal(mine.Pieces[i].JSON, theirs.Pieces[i].JSON) {
				t.Fatalf("call %s, piece %d differs from control's", call.Exchange, i)
			}
		}
		rep, _, _ := h.Reply(call.Exchange)
		want, _, _ := c.st.Reply(call.Exchange)
		if !bytes.Equal(rep.Message, want.Message) {
			t.Fatalf("call %s's reply differs from control's", call.Exchange)
		}
	}
	c.mu.Lock()
	reads := c.reads
	c.mu.Unlock()
	t.Logf("%d reads, %d bytes, the largest write %d", reads, total.Load(), largest.Load())
	if total.Load() <= readLimit {
		t.Fatalf("%d bytes were read, within the limit: the test proves nothing", total.Load())
	}
	if largest.Load() > 2*size {
		t.Fatalf("control wrote %d bytes at once: more than one call's piece", largest.Load())
	}
	if reads != 1 {
		t.Fatalf("%d reads, want 1: the turn in one stream", reads)
	}
}

// A control that stands still in the middle of a stream, its first lines
// sent: once a wait of the still clock goes by with no byte, the runner
// throws the part away and reads again (callStream), and the turn goes on
// with the whole one. The test is the clock: the first try's waits are over
// once control stands still, and no other try's ever is.
func TestAStreamThatStandsStillIsReadAgain(t *testing.T) {
	seed, late := threeCallTurn(t)
	whole := func(st *store.Store) string {
		from := seed(st)
		late(st)
		return from
	}
	base := continueSession(t, 0.01, whole, reading)
	stalled, release := make(chan struct{}), make(chan struct{})
	var stood atomic.Int64
	got := continueSession(t, 0.01, whole, reading, func(c *storeControl, r *Runner, at *attempt) {
		// A limit, so the stream is watched; the still clock is the test's.
		client := *r.cfg.HTTP
		client.Timeout = time.Hour
		r.cfg.HTTP = &client
		r.still = func() func(time.Duration) <-chan time.Time {
			// It runs out for the stream that stands still, whichever read
			// that is, and not for the one made after it.
			before := stood.Load() == 0
			return func(time.Duration) <-chan time.Time {
				ch := make(chan time.Time, 1)
				if before {
					go func() { <-stalled; ch <- time.Time{} }()
				}
				return ch
			}
		}
		c.reader = &hookReader{Store: c.st, onCall: func(string) error {
			if stood.Add(1) == 1 {
				close(stalled)
				<-release // stands still, its first lines sent
			}
			return nil
		}}
		t.Cleanup(func() { close(release) })
	})
	if stood.Load() == 0 {
		t.Fatal("control never stood still: the test proves nothing")
	}
	if got.reads != base.reads+1 {
		t.Fatalf("%d reads, want %d: the one that stood still and the whole one", got.reads, base.reads+1)
	}
}

// watchStill cuts a stream only once a whole wait went by with no byte: one
// that goes on, a read between each two waits, is never cut, however many
// waits go by.
func TestAStreamThatGoesOnIsNotCut(t *testing.T) {
	asked := make(chan chan time.Time)
	after := func(time.Duration) <-chan time.Time {
		ch := make(chan time.Time, 1)
		asked <- ch
		return ch
	}
	var moved atomic.Int64
	cut := make(chan struct{})
	done := make(chan struct{})
	defer close(done)
	go watchStill(after, time.Second, time.Second, &moved, func() { close(cut) }, done)
	for range 50 {
		select {
		case w := <-asked:
			moved.Add(1) // bytes came while it ran
			w <- time.Time{}
		case <-cut:
			t.Fatal("a stream that went on was cut")
		}
	}
	w := testwait.Recv(t, "a wait", asked)
	w <- time.Time{} // and now none came
	testwait.Recv(t, "the cut", cut)
}
