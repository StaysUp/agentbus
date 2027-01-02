package runner

// A runner reads its sessions' history from control (runner protocol 15).
// Control's record is the one source of truth (AGENTS.md); this runner's own
// store is where its turns are recorded first, and it removes a finished turn
// once control holds it whole (outbox.go). So every read of a session's
// earlier turns goes to control: own replay's (replay.Source), and a turn
// start's (run.History: how the turn continues the session, and the text of
// its earlier turns). Only the turn running now is read here, from this
// runner's own store, which records it first: control holds it only as it is
// sent. That is Temporal's shape: a worker fetches a workflow's history from
// its server and keeps no history of its own.
//
// A read goes through the attempt of its session that this runner holds now
// (POST /api/v0/runner/attempts/{id}/read), so control answers only for that
// session. Under a control older than 15, or with no attempt of the session
// here, everything is read from this runner's store, as before: such a
// control does not serve the reads, and this runner removes nothing then.
//
// Nothing read from control is kept here. Own replay keeps in memory what it
// built for a turn, and History.Done, called when the turn's attempt ends,
// has it dropped (replay.Replayer.Forget), so nothing outlives its turn.

import (
	"context"
	"encoding/json"
	"net/http"
	"sync"

	"github.com/staysup/agentbus/body"
	"github.com/staysup/agentbus/gateway"
	"github.com/staysup/agentbus/jobs"
	"github.com/staysup/agentbus/replay"
	"github.com/staysup/agentbus/run"
	"github.com/staysup/agentbus/store"
)

// History is a runner's reader of its sessions' history: control's record
// for the earlier turns, this runner's store for the turn running now. It is
// made before its runner (NewHistory), since own replay and the engine are
// made first, and reads only this runner's store until Use.
type History struct {
	local *store.Store

	mu sync.RWMutex
	r  *Runner
	// done are told when a turn's attempt ended here (OnDone).
	done []func(session, turn string)

	xmu sync.Mutex
	// reads is what was read from control for each turn running here, by
	// its attempt's (session, turn), until its attempt ends (Done).
	reads map[[2]string]*readFor
}

// NewHistory is a History of local, this runner's store.
func NewHistory(local *store.Store) *History {
	return &History{local: local, reads: map[[2]string]*readFor{}}
}

// readFor is what one attempt read of its session's earlier turns from
// control (runner protocol 29, #1035). Own replay reads a turn a value at a
// time (replay.Source); each earlier turn is read from control once, whole
// (jobs.ReadTurnRecord), and every read of it, and of its calls, is answered
// from that. So continuing a session reads control a few times, however
// many turns it has, and however many calls its last turn made: its turns
// (session_turns), the turn continued with the turns its history is built
// on (turn_record), and for the history budget every turn's start and the
// few prompts a message carries (turn_starts, turn_prompts). Each of the last
// three is one stream from one walk of control's record (jobs.Stream), so a
// read takes one round trip however many bytes it holds.
//
// Only what control's record holds of earlier turns is kept, and it does
// not change: a next turn reads its session once the one before ended
// (replay.Replayer.Base). The session's turn list gains the turn running
// here while it runs, which no reader of the list asks for: each looks only
// at turns older than an earlier one.
type readFor struct {
	mu      sync.Mutex
	turns   []string
	starts  []replay.Start
	prompts map[string]string
	records map[string]*turnRecord // by turn
	calls   map[string]*turnRecord // by the exchange of each of its calls
}

// turnRecord is one earlier turn as control's turn_record read it: what
// each read of it answers.
type turnRecord struct {
	Found       bool
	Start       jobs.TurnStartValue
	Budget      float64
	BudgetFound bool
	Ran         store.Ran
	Incomplete  bool
	Closed      bool
	End         store.TurnEnd
	Notes       []store.GivenNote
	Calls       []store.Call
	requests    map[string]store.CallContext // full
	replies     map[string]body.Reply
}

// Use reads through r from now on.
func (h *History) Use(r *Runner) {
	h.mu.Lock()
	h.r = r
	h.mu.Unlock()
	r.hist = h
}

// OnDone adds f, told each turn whose attempt ended here.
func (h *History) OnDone(f func(session, turn string)) {
	h.mu.Lock()
	h.done = append(h.done, f)
	h.mu.Unlock()
}

// Done is told the attempt of (session, turn) ended here: what was read for
// it goes.
func (h *History) Done(session, turn string) {
	h.xmu.Lock()
	delete(h.reads, [2]string{session, turn})
	h.xmu.Unlock()
	h.mu.RLock()
	done := append([]func(string, string){}, h.done...)
	h.mu.RUnlock()
	for _, f := range done {
		f(session, turn)
	}
}

// ErrControlRead is why a read of control's record failed. A turn that needs
// it does not start (run.Engine refuses it in these words).
var ErrControlRead error = &run.Refusal{Status: http.StatusServiceUnavailable,
	Msg: "control's record of this session could not be read, so the turn did not start; check that the runner reaches control, then send it again"}

// readLimit bounds a read's reply: a call's whole request, as large as a
// model's window, base64 (gateway/bodies.go keeps at most 64 MiB at once).
// A stream's line has the same bound, and its whole none (History.stream).
// A variable for tests only.
var readLimit int64 = 128 << 20

// at is the attempt a read of (session, turn) goes to control through, or nil
// when it is read here: under a control that serves no history, for a session
// no attempt here holds, and for the turn the attempt runs now.
func (h *History) at(session, turn string) *attempt {
	h.mu.RLock()
	r := h.r
	h.mu.RUnlock()
	if r == nil || !r.controlServesHistory() {
		return nil
	}
	at := r.attemptOf(session)
	if at == nil || (turn != "" && turn == at.job.Turn) {
		return nil
	}
	return at
}

// read asks control one read through at. While the attempt runs here, a
// read control does not answer waits for control by the runner's one rule
// (await, forSetup): until control answers, the attempt is no longer
// control's, the person stops the job or the runner stops; a reply that will
// not get better, or a read that does not get through while control answers
// the runner's other calls, ends it after recordTries. A turn set up, or a call made, while
// control restarts reads its history once control is back.
func (h *History) read(at *attempt, q jobs.HistoryRead) (jobs.HistoryAnswer, error) {
	return h.readIn(context.Background(), at, q)
}

// readIn is read, stopped once ctx ends.
func (h *History) readIn(ctx context.Context, at *attempt, q jobs.HistoryRead) (jobs.HistoryAnswer, error) {
	var a jobs.HistoryAnswer
	err := h.ask(ctx, at, q, func(ctx context.Context, c *http.Client, u, token string, q jobs.HistoryRead, got *int64) (int, error) {
		a = jobs.HistoryAnswer{}
		return callCounted(ctx, c, u, token, q, &a, nil, readLimit, got)
	})
	return a, err
}

// stream asks control the stream read q through at (jobs.Stream): each try
// hands its lines to the adder start makes for it, and a try that fails, cut
// before its last line or standing still (callStream), is thrown away and
// made again by the rule of any read (ask). Each line is at most readLimit;
// the whole has no bound.
func (h *History) stream(ctx context.Context, at *attempt, q jobs.HistoryRead, start func() func(jobs.HistoryEntry) error) error {
	return h.ask(ctx, at, q, func(ctx context.Context, c *http.Client, u, token string, q jobs.HistoryRead, got *int64) (int, error) {
		return callStream(ctx, c, at.r.stillClock(), u, token, q, readLimit, start(), got)
	})
}

// ask makes the read q through at with do, waiting for control as read says.
// do sets *got to the bytes of the reply that arrived.
func (h *History) ask(ctx context.Context, at *attempt, q jobs.HistoryRead, do func(ctx context.Context, c *http.Client, u, token string, q jobs.HistoryRead, got *int64) (int, error)) error {
	q.Number, q.Protocol = at.a.Number, jobs.ProtocolVersion
	r := at.r
	var status int
	var err error
	said := false
	var got int64
	// The model call's Meter, when a gateway's goes with the read: of ctx,
	// the caller's, not of the wait each try is made under.
	meter := gateway.MeterOf(ctx)
	try := func(ctx context.Context) verdict {
		got = 0
		status, err = do(ctx, r.client(), r.cfg.Queue+"/api/v0/runner/attempts/"+at.a.ID+"/read", r.token, q, &got)
		if status == http.StatusOK {
			// A read control opened: it counts once for each try, a stream
			// cut and read again too, with the bytes of it that arrived. It
			// counts for the attempt's start (at.reads, read as the turn
			// starts) and for the model call it was made for, when a
			// gateway's Meter goes with it.
			at.reads.Read(got)
			if meter != nil {
				meter.Read(got)
			}
		}
		v := verdictOf(status, err)
		if v == noAnswer && !said {
			said = true
			r.cfg.Logf("history.read_waits op=%s session=%s status=%d", q.Op, q.Session, status)
		}
		return v
	}
	// The read stops with the attempt's run and with ctx: a model call's
	// preparing whose agent left stops its reads (#1036).
	run := at.run
	if run == nil {
		run = context.Background()
	}
	wait, stop := context.WithCancel(run)
	defer stop()
	defer context.AfterFunc(ctx, stop)()
	if at.run != nil {
		at.await(wait, forSetup, try)
	} else {
		try(wait)
	}
	if ctx.Err() != nil {
		r.cfg.Logf("history.read_stopped op=%s session=%s", q.Op, q.Session)
		return ErrControlRead
	}
	if err != nil || status != http.StatusOK {
		r.cfg.Logf("history.read_failed op=%s session=%s status=%d", q.Op, q.Session, status)
		return ErrControlRead
	}
	return nil
}

// readInto asks control one read through at and decodes its value into v:
// found says the record holds it (for a read that has one).
func (h *History) readInto(ctx context.Context, at *attempt, q jobs.HistoryRead, v any) (found bool, err error) {
	a, err := h.readIn(ctx, at, q)
	if err != nil {
		return false, err
	}
	if len(a.Value) > 0 && json.Unmarshal(a.Value, v) != nil {
		return false, ErrControlRead
	}
	return a.Found, nil
}

// readOf is what at's attempt read from control, made at its first read.
func (h *History) readOf(at *attempt) *readFor {
	k := [2]string{at.job.Session, at.job.Turn}
	h.xmu.Lock()
	defer h.xmu.Unlock()
	rf := h.reads[k]
	if rf == nil {
		rf = &readFor{prompts: map[string]string{}, records: map[string]*turnRecord{}, calls: map[string]*turnRecord{}}
		h.reads[k] = rf
	}
	return rf
}

// record is turn of session as control's record holds it, read through at
// once for the attempt, with the turns its history is built on: one stream
// of turn_record (jobs.HistoryEntry).
func (h *History) record(ctx context.Context, at *attempt, session, turn string) (*turnRecord, error) {
	rf := h.readOf(at)
	rf.mu.Lock()
	rec := rf.records[turn]
	rf.mu.Unlock()
	if rec != nil {
		return rec, nil
	}
	var got *recordRead
	err := h.stream(ctx, at, jobs.HistoryRead{Op: jobs.ReadTurnRecord, Session: session, Turn: turn}, func() func(jobs.HistoryEntry) error {
		got = &recordRead{recs: map[string]*turnRecord{}}
		return got.add
	})
	if err != nil {
		return nil, err
	}
	rf.mu.Lock()
	defer rf.mu.Unlock()
	for _, t := range got.order {
		if rf.records[t] == nil {
			r := got.recs[t]
			rf.records[t] = r
			for _, c := range r.Calls {
				rf.calls[c.Exchange] = r
			}
		}
	}
	rec = rf.records[turn]
	if rec == nil {
		return nil, ErrControlRead // control answered another turn than asked
	}
	return rec, nil
}

// recordRead is one try of a turn_record stream, line by line.
type recordRead struct {
	recs   map[string]*turnRecord
	order  []string
	pieces []jobs.HistoryBytes // each piece sent, in order: HistoryRef.N
}

// of is the record of turn t, made at its first line.
func (g *recordRead) of(t string) *turnRecord {
	r := g.recs[t]
	if r == nil {
		r = &turnRecord{requests: map[string]store.CallContext{}, replies: map[string]body.Reply{}}
		g.recs[t] = r
		g.order = append(g.order, t)
	}
	return r
}

// piece is the piece ref names: one sent before it in the same stream.
func (g *recordRead) piece(ref jobs.HistoryRef) (store.Piece, error) {
	if ref.N < 0 || ref.N >= len(g.pieces) {
		return store.Piece{}, ErrControlRead
	}
	p := g.pieces[ref.N]
	return store.Piece{Kind: ref.Kind, Label: ref.Label, Hash: p.Hash, Size: len(p.JSON), ApproxTokens: body.ApproxTokens(len(p.JSON)), JSON: json.RawMessage(p.JSON)}, nil
}

// add takes one line.
func (g *recordRead) add(e jobs.HistoryEntry) error {
	switch {
	case e.Piece != nil:
		g.pieces = append(g.pieces, *e.Piece)
	case e.Call != nil:
		r := g.of(e.Turn)
		q := e.Call
		if q.Found {
			c := store.CallContext{Exchange: q.Exchange, Session: q.Session, Vendor: q.Vendor, Time: q.Time, Size: q.Size,
				StopReason: q.StopReason, Request: json.RawMessage(q.Request), Pieces: make([]store.Piece, len(q.Pieces))}
			for i, ref := range q.Pieces {
				p, err := g.piece(ref)
				if err != nil {
					return err
				}
				c.Pieces[i] = p
			}
			if q.Reply != nil {
				p, err := g.piece(*q.Reply)
				if err != nil {
					return err
				}
				c.Reply = &p
			}
			r.requests[q.Exchange] = c
		}
		if e.Reply != nil {
			p, err := g.piece(jobs.HistoryRef{N: e.Reply.N})
			if err != nil {
				return err
			}
			r.replies[q.Exchange] = body.Reply{Exchange: q.Exchange, Status: e.Reply.Status, Stop: e.Reply.Stop, Time: e.Reply.Time, Message: p.JSON}
		}
	case e.Op != "":
		return g.of(e.Turn).set(e)
	default:
		return ErrControlRead
	}
	return nil
}

// set takes the answer of one read of the turn, an entry of turn_record.
func (r *turnRecord) set(e jobs.HistoryEntry) error {
	var v any
	switch e.Op {
	case jobs.ReadTurnStart:
		r.Found, v = e.Found, &r.Start
	case jobs.ReadTurnBudget:
		r.BudgetFound, v = e.Found, &r.Budget
	case jobs.ReadTurnRan:
		v = &r.Ran
	case jobs.ReadTurnIncomplete:
		v = &r.Incomplete
	case jobs.ReadTurnClosed:
		v = &r.Closed
	case jobs.ReadTurnEnd:
		v = &r.End
	case jobs.ReadTurnNotes:
		v = &r.Notes
	case jobs.ReadTurnCalls:
		v = &r.Calls
	default:
		return ErrControlRead
	}
	if len(e.Value) == 0 {
		return nil
	}
	if json.Unmarshal(e.Value, v) != nil {
		return ErrControlRead
	}
	return nil
}

// turnOf is the record of an earlier turn read from control, or nil when
// (session, turn) is read here (at).
func (h *History) turnOf(ctx context.Context, session, turn string) (*turnRecord, error) {
	at := h.at(session, turn)
	if at == nil {
		return nil, nil
	}
	return h.record(ctx, at, session, turn)
}

// exchangeOf is the record of the earlier turn whose call x is, read from
// control for the attempt of x's session running here, or nil.
func (h *History) exchangeOf(x string) *turnRecord {
	h.xmu.Lock()
	defer h.xmu.Unlock()
	for _, rf := range h.reads {
		rf.mu.Lock()
		rec := rf.calls[x]
		rf.mu.Unlock()
		if rec != nil {
			return rec
		}
	}
	return nil
}

// TurnStart implements replay.Source.
func (v historyIn) TurnStart(session, turn string) (string, int, string, bool, bool, error) {
	rec, err := v.h.turnOf(v.ctx, session, turn)
	if err != nil {
		return "", 0, "", false, false, err
	}
	if rec == nil {
		return v.h.local.TurnStart(session, turn)
	}
	return rec.Start.Prompt, rec.Start.Context, rec.Start.ReplayFrom, rec.Start.Transcript, rec.Found, nil
}

// TurnBudget implements replay.Source.
func (v historyIn) TurnBudget(session, turn string) (float64, bool, error) {
	rec, err := v.h.turnOf(v.ctx, session, turn)
	if err != nil {
		return 0, false, err
	}
	if rec == nil {
		return v.h.local.TurnBudget(session, turn)
	}
	return rec.Budget, rec.BudgetFound, nil
}

// SessionTurns implements replay.Source. Read from control once for the
// attempt (readFor).
func (v historyIn) SessionTurns(session string) ([]string, error) {
	at := v.h.at(session, "")
	if at == nil {
		return v.h.local.SessionTurns(session)
	}
	rf := v.h.readOf(at)
	rf.mu.Lock()
	turns := rf.turns
	rf.mu.Unlock()
	if turns != nil {
		return turns, nil
	}
	if _, err := v.h.readInto(v.ctx, at, jobs.HistoryRead{Op: jobs.ReadSessionTurns, Session: session}, &turns); err != nil {
		return nil, err
	}
	if turns == nil {
		turns = []string{}
	}
	rf.mu.Lock()
	rf.turns = turns
	rf.mu.Unlock()
	return turns, nil
}

// TurnStarts implements replay.Starts. Read from control once for the
// attempt (readFor), as one stream.
func (v historyIn) TurnStarts(session string) ([]replay.Start, error) {
	at := v.h.at(session, "")
	if at == nil {
		var out []replay.Start
		err := v.h.local.TurnStarts(session, replay.PromptKeys, func(r store.TurnStartRow) error {
			out = append(out, replay.Start{Turn: r.Turn, Transcript: r.Transcript, Context: r.Context, Keys: r.Keys})
			return nil
		})
		return out, err
	}
	rf := v.h.readOf(at)
	rf.mu.Lock()
	starts := rf.starts
	rf.mu.Unlock()
	if starts != nil {
		return starts, nil
	}
	err := v.h.stream(v.ctx, at, jobs.HistoryRead{Op: jobs.ReadTurnStarts, Session: session}, func() func(jobs.HistoryEntry) error {
		starts = []replay.Start{}
		return func(e jobs.HistoryEntry) error {
			if e.Start == nil {
				return ErrControlRead
			}
			starts = append(starts, *e.Start)
			return nil
		}
	})
	if err != nil {
		return nil, err
	}
	rf.mu.Lock()
	rf.starts = starts
	rf.mu.Unlock()
	return starts, nil
}

// TurnPrompts implements replay.Starts: the prompts not read yet for the
// attempt, in streams of control's of at most jobs.MaxPromptTurns turns each.
func (v historyIn) TurnPrompts(session string, turns []string) (map[string]string, error) {
	out := map[string]string{}
	at := v.h.at(session, "")
	if at == nil {
		for _, t := range turns {
			p, _, _, _, found, err := v.h.local.TurnStart(session, t)
			if err != nil {
				return nil, err
			}
			if found {
				out[t] = p
			}
		}
		return out, nil
	}
	rf := v.h.readOf(at)
	var ask []string
	rf.mu.Lock()
	for _, t := range turns {
		if p, ok := rf.prompts[t]; ok {
			out[t] = p
		} else if rec := rf.records[t]; rec != nil {
			if rec.Found {
				out[t] = rec.Start.Prompt
			}
		} else {
			ask = append(ask, t)
		}
	}
	rf.mu.Unlock()
	for len(ask) > 0 {
		part := ask[:min(len(ask), jobs.MaxPromptTurns)]
		ask = ask[len(part):]
		var got map[string]string
		err := v.h.stream(v.ctx, at, jobs.HistoryRead{Op: jobs.ReadTurnPrompts, Session: session, Turns: part}, func() func(jobs.HistoryEntry) error {
			got = map[string]string{}
			return func(e jobs.HistoryEntry) error {
				switch p, ok := got[e.Like]; {
				case e.Prompt != nil:
					got[e.Turn] = *e.Prompt
				case e.Like != "" && ok:
					got[e.Turn] = p
				default:
					return ErrControlRead
				}
				return nil
			}
		})
		if err != nil {
			return nil, err
		}
		rf.mu.Lock()
		for _, t := range part {
			if p, ok := got[t]; ok {
				rf.prompts[t] = p
				out[t] = p
			}
		}
		rf.mu.Unlock()
	}
	return out, nil
}

// TurnCalls implements replay.Source.
func (v historyIn) TurnCalls(session, turn string) ([]store.Call, error) {
	rec, err := v.h.turnOf(v.ctx, session, turn)
	if err != nil {
		return nil, err
	}
	if rec == nil {
		return v.h.local.TurnCalls(session, turn)
	}
	return rec.Calls, nil
}

// TurnIncomplete implements replay.Source.
func (v historyIn) TurnIncomplete(session, turn string) (bool, error) {
	rec, err := v.h.turnOf(v.ctx, session, turn)
	if err != nil {
		return false, err
	}
	if rec == nil {
		return v.h.local.TurnIncomplete(session, turn)
	}
	return rec.Incomplete, nil
}

// TurnClosed implements replay.Source. An earlier turn not read whole is
// asked alone: whether a turn ended is asked of turns that need nothing
// else read (replay's evictClosed).
func (v historyIn) TurnClosed(session, turn string) (bool, error) {
	at := v.h.at(session, turn)
	if at == nil {
		return v.h.local.TurnClosed(session, turn)
	}
	rf := v.h.readOf(at)
	rf.mu.Lock()
	rec := rf.records[turn]
	rf.mu.Unlock()
	if rec != nil {
		return rec.Closed, nil
	}
	var closed bool
	_, err := v.h.readInto(v.ctx, at, jobs.HistoryRead{Op: jobs.ReadTurnClosed, Session: session, Turn: turn}, &closed)
	return closed, err
}

// TurnNotes implements replay.Source.
func (v historyIn) TurnNotes(session, turn string) ([]store.GivenNote, error) {
	rec, err := v.h.turnOf(v.ctx, session, turn)
	if err != nil {
		return nil, err
	}
	if rec == nil {
		return v.h.local.TurnNotes(session, turn)
	}
	return rec.Notes, nil
}

// TurnEnd implements replay.Source.
func (v historyIn) TurnEnd(session, turn string) (store.TurnEnd, error) {
	rec, err := v.h.turnOf(v.ctx, session, turn)
	if err != nil {
		return store.TurnEnd{}, err
	}
	if rec == nil {
		return v.h.local.TurnEnd(session, turn)
	}
	return rec.End, nil
}

// TurnRan implements replay.Source.
func (v historyIn) TurnRan(session, turn string) (store.Ran, error) {
	rec, err := v.h.turnOf(v.ctx, session, turn)
	if err != nil {
		return store.Ran{}, err
	}
	if rec == nil {
		return v.h.local.TurnRan(session, turn)
	}
	return rec.Ran, nil
}

// CallContext implements replay.Source. A call of an earlier turn read from
// control is answered from that turn's record; any other is read here.
func (v historyIn) CallContext(exchange string, full bool) (store.CallContext, bool, error) {
	rec := v.h.exchangeOf(exchange)
	if rec == nil {
		return v.h.local.CallContext(exchange, full)
	}
	c, ok := rec.requests[exchange]
	if !ok {
		return store.CallContext{}, false, nil
	}
	if !full {
		pieces := make([]store.Piece, len(c.Pieces))
		for i, p := range c.Pieces {
			p.JSON = nil
			pieces[i] = p
		}
		c.Pieces = pieces
		if c.Reply != nil {
			p := *c.Reply
			p.JSON = nil
			c.Reply = &p
		}
	}
	return c, true, nil
}

// Reply implements replay.Source, as CallContext.
func (v historyIn) Reply(exchange string) (body.Reply, bool, error) {
	rec := v.h.exchangeOf(exchange)
	if rec == nil {
		return v.h.local.Reply(exchange)
	}
	rep, ok := rec.replies[exchange]
	return rep, ok, nil
}

// Continuation implements run.History. A session's folder is this runner's,
// never control's (which keeps none of another machine, jobs/record.go): it
// is the folder this runner placed the attempt in, from its job.
func (h *History) Continuation(session string) (store.Continuation, error) {
	at := h.at(session, "")
	if at == nil {
		return h.local.Continuation(session)
	}
	var c store.Continuation
	if _, err := h.readInto(context.Background(), at, jobs.HistoryRead{Op: jobs.ReadContinuation, Session: session}, &c); err != nil {
		return store.Continuation{}, err
	}
	at.mu.Lock()
	if at.folder != "" {
		c.Folder = at.folder
	}
	if at.ref != "" {
		c.FolderRef = at.ref
	}
	at.mu.Unlock()
	return c, nil
}

// UsedReplay implements run.History.
func (h *History) UsedReplay(session string) (bool, error) {
	at := h.at(session, "")
	if at == nil {
		return h.local.UsedReplay(session)
	}
	var v bool
	_, err := h.readInto(context.Background(), at, jobs.HistoryRead{Op: jobs.ReadUsedReplay, Session: session}, &v)
	return v, err
}

// Transcript implements run.History.
func (h *History) Transcript(session string) ([]store.TranscriptTurn, error) {
	at := h.at(session, "")
	if at == nil {
		return h.local.Transcript(session)
	}
	var turns []store.TranscriptTurn
	_, err := h.readInto(context.Background(), at, jobs.HistoryRead{Op: jobs.ReadTranscript, Session: session}, &turns)
	return turns, err
}

// attemptOf is the attempt of session this runner runs now, or nil. An
// attempt whose finish has begun is not one: its job may have ended on
// control, which then refuses its reads, and the session's next turn, which
// may already be registered while the earlier one still sends its record,
// reads through its own (Fable t_359b32b5ad4e4b46 P1: the map's order picked
// either, so the next turn's reads failed, or were filed under the earlier
// turn and dropped when it ended).
func (r *Runner) attemptOf(session string) *attempt {
	if session == "" {
		return nil
	}
	r.attemptsMu.Lock()
	defer r.attemptsMu.Unlock()
	for _, at := range r.attempts {
		if at.job.Session == session && !at.finishing.Load() {
			return at
		}
	}
	return nil
}

// controlServesHistory says control speaks runner protocol 15 or later: it
// serves a session's history, and says what it lacks of a turn.
func (r *Runner) controlServesHistory() bool {
	return r.ctlProto.Load() >= 15
}

// historyIn is h whose reads of control stop once ctx ends:
// the reads of one model call's preparing (replay.Bound, #1036).
type historyIn struct {
	h   *History
	ctx context.Context
}

// in is h reading under ctx.
func (h *History) in(ctx context.Context) historyIn { return historyIn{h: h, ctx: ctx} }

// WithContext implements replay.Bound.
func (h *History) WithContext(ctx context.Context) replay.Source { return h.in(ctx) }

// WithContext implements replay.Bound.
func (v historyIn) WithContext(ctx context.Context) replay.Source { return v.h.in(ctx) }

func (h *History) TurnStart(session, turn string) (string, int, string, bool, bool, error) {
	return h.in(context.Background()).TurnStart(session, turn)
}
func (h *History) TurnBudget(session, turn string) (float64, bool, error) {
	return h.in(context.Background()).TurnBudget(session, turn)
}
func (h *History) SessionTurns(session string) ([]string, error) {
	return h.in(context.Background()).SessionTurns(session)
}
func (h *History) TurnStarts(session string) ([]replay.Start, error) {
	return h.in(context.Background()).TurnStarts(session)
}
func (h *History) TurnPrompts(session string, turns []string) (map[string]string, error) {
	return h.in(context.Background()).TurnPrompts(session, turns)
}
func (h *History) TurnCalls(session, turn string) ([]store.Call, error) {
	return h.in(context.Background()).TurnCalls(session, turn)
}
func (h *History) TurnIncomplete(session, turn string) (bool, error) {
	return h.in(context.Background()).TurnIncomplete(session, turn)
}
func (h *History) TurnClosed(session, turn string) (bool, error) {
	return h.in(context.Background()).TurnClosed(session, turn)
}
func (h *History) TurnNotes(session, turn string) ([]store.GivenNote, error) {
	return h.in(context.Background()).TurnNotes(session, turn)
}
func (h *History) TurnEnd(session, turn string) (store.TurnEnd, error) {
	return h.in(context.Background()).TurnEnd(session, turn)
}
func (h *History) TurnRan(session, turn string) (store.Ran, error) {
	return h.in(context.Background()).TurnRan(session, turn)
}
func (h *History) CallContext(exchange string, full bool) (store.CallContext, bool, error) {
	return h.in(context.Background()).CallContext(exchange, full)
}
func (h *History) Reply(exchange string) (body.Reply, bool, error) {
	return h.in(context.Background()).Reply(exchange)
}
