package jobs

// A runner reads a session's history from control (protocol 15). Control's
// record is the one source of truth: a runner's own store is where its turns
// are recorded first, and once control holds a finished turn whole the runner
// removes its copy (runner/outbox.go). So a runner's next turn of a session,
// its own replay of the earlier turns and how the turn continues them, read
// control's record through these two routes, as Temporal's workers fetch a
// workflow's history from its server rather than keep their own.
//
// POST /api/v0/runner/attempts/{id}/read: one read of the session of the
// runner's own current attempt, the reads own replay and a turn's start make
// (replay.Source, run.History). Any other session answers 403.
//
// POST /api/v0/runner/record/held: what control lacks of a turn the runner
// ran and holds, so the runner removes only what control holds.

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/staysup/agentbus/body"
	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/replay"
	"github.com/staysup/agentbus/store"
)

// HistoryReader is the record a runner's reads are answered from: control's
// store.
type HistoryReader interface {
	TurnStart(session, turn string) (prompt string, context int, replayFrom string, transcript, found bool, err error)
	TurnBudget(session, turn string) (share float64, found bool, err error)
	SessionTurns(session string) ([]string, error)
	TurnCalls(session, turn string) ([]store.Call, error)
	TurnIncomplete(session, turn string) (bool, error)
	TurnClosed(session, turn string) (bool, error)
	TurnNotes(session, turn string) ([]store.GivenNote, error)
	TurnEnd(session, turn string) (store.TurnEnd, error)
	TurnRan(session, turn string) (store.Ran, error)
	CallContext(exchange string, full bool) (store.CallContext, bool, error)
	Reply(exchange string) (body.Reply, bool, error)
	Continuation(session string) (store.Continuation, error)
	UsedReplay(session string) (bool, error)
	Transcript(session string) ([]store.TranscriptTurn, error)
	ExchangeSession(exchange string) (session string, found bool, err error)
	LacksContext(ctx context.Context, session, turn string, h store.TurnHolding) (store.Lacking, error)
	TurnStarts(session string, keys func(prompt string) []string) ([]store.TurnStartRow, error)
	KeptPiece(hash string) ([]byte, bool, error)
}

// The reads of POST /api/v0/runner/attempts/{id}/read, one per method of
// HistoryReader that a runner calls.
const (
	ReadTurnStart      = "turn_start"
	ReadTurnBudget     = "turn_budget"
	ReadSessionTurns   = "session_turns"
	ReadTurnCalls      = "turn_calls"
	ReadTurnIncomplete = "turn_incomplete"
	ReadTurnClosed     = "turn_closed"
	ReadTurnNotes      = "turn_notes"
	ReadTurnEnd        = "turn_end"
	ReadTurnRan        = "turn_ran"
	ReadCallContext    = "call_context"
	ReadReply          = "reply"
	ReadContinuation   = "continuation"
	ReadUsedReplay     = "used_replay"
	ReadTranscript     = "transcript"
	// Protocol 29 (#1035): one read for what the ones above read a turn at
	// a time or a call at a time.
	ReadTurnRecord  = "turn_record"
	ReadTurnStarts  = "turn_starts"
	ReadTurnPrompts = "turn_prompts"
)

// HistoryRead is the body of POST /api/v0/runner/attempts/{id}/read.
type HistoryRead struct {
	Number   int      `json:"number" doc:"The current attempt's number."`
	Protocol int      `json:"protocol,omitempty" doc:"The runner protocol the runner speaks."`
	Op       string   `json:"op" doc:"The read: turn_start, turn_budget, session_turns, turn_calls, turn_incomplete, turn_closed, turn_notes, turn_end, turn_ran, call_context, reply, continuation, used_replay, transcript, turn_record, turn_starts or turn_prompts."`
	Session  string   `json:"session" doc:"The session read: the attempt's own. Any other gets 403."`
	Turn     string   `json:"turn,omitempty" doc:"The turn read, for a turn_ read."`
	Exchange string   `json:"exchange,omitempty" doc:"The call read, for call_context and reply: a call of the session. One of another session gets 403."`
	Full     bool     `json:"full,omitempty" doc:"For call_context: each piece's bytes too."`
	Turns    []string `json:"turns,omitempty" doc:"For turn_prompts: the turns whose prompts are read."`
	After    int      `json:"after,omitempty" doc:"For turn_record, turn_starts and turn_prompts: where the answer before this one said to go on (next)."`
}

// HistoryPageBytes is how much an answer of turn_record, turn_starts or
// turn_prompts is filled up to: well below a runner's read limit (128 MiB),
// so an answer holds many entries, and never over it by more than its last
// entry, which is no bigger than one earlier read's whole answer. An answer
// holds at least one entry, and says where the next goes on (More, Next): the
// round trips of one read grow with the bytes read, never with the count of
// turns or calls. A variable for tests only.
var HistoryPageBytes = 16 << 20

// HistoryPage is turn_record's value: one page of the entries the reads of
// one turn answer, and of each turn its history may be built on (the one
// before a turn that ran no model, or none of whose calls got a 2xx:
// replay's ranHistory and notReached), in order. For each turn, what each of
// turn_start, turn_budget, turn_ran, turn_incomplete, turn_closed, turn_end,
// turn_notes and turn_calls answers, one entry each; then for each of its
// calls, the pieces of it no entry before held, one entry each, and the call
// itself, as call_context with full and reply read it, its pieces by hash.
// Each piece's bytes go once in the whole read: a turn's calls repeat most
// of each other's pieces.
type HistoryPage struct {
	Entries []HistoryEntry `json:"entries"`
	More    bool           `json:"more,omitempty"`
	Next    int            `json:"next,omitempty" doc:"Where the next answer goes on: the read's after."`
}

// HistoryEntry is one entry of a page: a value of a turn (Op), a piece, or
// a call.
type HistoryEntry struct {
	Turn  string          `json:"turn,omitempty"`
	Op    string          `json:"op,omitempty" doc:"The read whose answer this is: Found and Value as it answers them."`
	Found bool            `json:"found,omitempty"`
	Value json.RawMessage `json:"value,omitempty"`
	Piece *HistoryBytes   `json:"piece,omitempty"`
	// Call is a call's request, or with none stored its exchange only; Reply
	// its reply, when one is stored.
	Call  *HistoryRequest  `json:"call,omitempty"`
	Reply *HistoryReplyRef `json:"reply,omitempty"`
}

// HistoryBytes is a piece's bytes, base64, once for every call that
// carries it.
type HistoryBytes struct {
	Hash string `json:"hash"`
	JSON []byte `json:"json"`
}

// HistoryRef is a piece of a call, by its place among the pieces of the
// whole read: the Nth piece entry, counting from 0 across its pages.
type HistoryRef struct {
	Kind  string `json:"k,omitempty"`
	Label string `json:"l,omitempty"`
	N     int    `json:"n"`
}

// HistoryRequest is a call's stored request, as call_context with full
// reads it, each piece by hash. Found is false for a call with no request
// stored.
type HistoryRequest struct {
	Exchange   string       `json:"exchange"`
	Found      bool         `json:"found,omitempty"`
	Session    string       `json:"session,omitempty"`
	Vendor     string       `json:"vendor,omitempty"`
	Time       time.Time    `json:"time"`
	Size       int          `json:"size,omitempty"`
	StopReason string       `json:"stop_reason,omitempty"`
	Reply      *HistoryRef  `json:"reply,omitempty"`
	Request    []byte       `json:"request,omitempty"`
	Pieces     []HistoryRef `json:"pieces,omitempty"`
}

// HistoryReplyRef is a call's stored reply, as reply reads it, its message
// by hash.
type HistoryReplyRef struct {
	Status int       `json:"status"`
	Stop   string    `json:"stop,omitempty"`
	Time   time.Time `json:"time"`
	N      int       `json:"n"`
}

// HistoryStarts is turn_starts' value: a page of the session's turns, each
// with its prompt's keys in place of the prompt (replay.Start).
type HistoryStarts struct {
	Starts []replay.Start `json:"starts"`
	More   bool           `json:"more,omitempty"`
	Next   int            `json:"next,omitempty"`
}

// HistoryPrompts is turn_prompts' value: a page of the prompts of the turns
// asked, from after on, each text once however many turns have it: Of
// names, for each turn with a turn.started, its text's place in Texts.
type HistoryPrompts struct {
	Texts []string       `json:"texts"`
	Of    map[string]int `json:"of"`
	More  bool           `json:"more,omitempty"`
	Next  int            `json:"next,omitempty"`
}

// HistoryPiece is a store.Piece on the wire. Its bytes go base64, never as
// raw JSON: encoding/json would compact a raw message and escape <, > and &
// in it, and own replay needs each piece byte for byte.
type HistoryPiece struct {
	Kind         string `json:"kind"`
	Label        string `json:"label,omitempty"`
	Hash         string `json:"hash"`
	Size         int    `json:"size"`
	ApproxTokens int    `json:"approx_tokens"`
	JSON         []byte `json:"json,omitempty"`
}

// HistoryCall is a store.CallContext on the wire, its bytes base64.
type HistoryCall struct {
	Exchange   string         `json:"exchange"`
	Session    string         `json:"session"`
	Vendor     string         `json:"vendor"`
	Time       time.Time      `json:"time"`
	Size       int            `json:"size"`
	StopReason string         `json:"stop_reason,omitempty"`
	Reply      *HistoryPiece  `json:"reply,omitempty"`
	Request    []byte         `json:"request,omitempty"`
	Pieces     []HistoryPiece `json:"pieces"`
}

// HistoryReply is a body.Reply on the wire, its message base64.
type HistoryReply struct {
	Exchange string    `json:"exchange"`
	Status   int       `json:"status"`
	Stop     string    `json:"stop,omitempty"`
	Time     time.Time `json:"time"`
	Message  []byte    `json:"message"`
}

// HistoryAnswer answers a read: found, where the read has one, and value,
// the read's result as JSON: a string for turn_start's prompt (TurnStartValue),
// a number, a list of turn ids, a store type's JSON, a HistoryCall or a
// HistoryReply, as the op's HistoryReader method returns it.
type HistoryAnswer struct {
	Found bool            `json:"found,omitempty" doc:"For turn_start, turn_budget, call_context and reply: the record holds it."`
	Value json.RawMessage `json:"value,omitempty" doc:"The read's result, as its op returns it. A call's request and pieces, and a reply's message, are base64 in it, byte for byte."`
}

// TurnStartValue is turn_start's value.
type TurnStartValue struct {
	Prompt string `json:"prompt"`
	// Context is how many bytes of Prompt come before the person's own words.
	Context    int    `json:"context,omitempty"`
	ReplayFrom string `json:"replay_from,omitempty"`
	Transcript bool   `json:"transcript,omitempty"`
}

// WirePiece and the functions below turn the store's types into their wire
// shapes and back, for both ends.
func wirePiece(p store.Piece) HistoryPiece {
	return HistoryPiece{Kind: p.Kind, Label: p.Label, Hash: p.Hash, Size: p.Size, ApproxTokens: p.ApproxTokens, JSON: []byte(p.JSON)}
}

func (p HistoryPiece) piece() store.Piece {
	return store.Piece{Kind: p.Kind, Label: p.Label, Hash: p.Hash, Size: p.Size, ApproxTokens: p.ApproxTokens, JSON: json.RawMessage(p.JSON)}
}

// WireCall is c on the wire.
func WireCall(c store.CallContext) *HistoryCall {
	out := &HistoryCall{Exchange: c.Exchange, Session: c.Session, Vendor: c.Vendor, Time: c.Time, Size: c.Size,
		StopReason: c.StopReason, Request: []byte(c.Request), Pieces: make([]HistoryPiece, len(c.Pieces))}
	if c.Reply != nil {
		p := wirePiece(*c.Reply)
		out.Reply = &p
	}
	for i, p := range c.Pieces {
		out.Pieces[i] = wirePiece(p)
	}
	return out
}

// Context is the call as the store reads it.
func (c HistoryCall) Context() store.CallContext {
	out := store.CallContext{Exchange: c.Exchange, Session: c.Session, Vendor: c.Vendor, Time: c.Time, Size: c.Size,
		StopReason: c.StopReason, Request: json.RawMessage(c.Request), Pieces: make([]store.Piece, len(c.Pieces))}
	if c.Reply != nil {
		p := c.Reply.piece()
		out.Reply = &p
	}
	for i, p := range c.Pieces {
		out.Pieces[i] = p.piece()
	}
	return out
}

// WireReply is r on the wire.
func WireReply(r body.Reply) *HistoryReply {
	return &HistoryReply{Exchange: r.Exchange, Status: r.Status, Stop: r.Stop, Time: r.Time, Message: []byte(r.Message)}
}

// Body is the reply as the store reads it.
func (r HistoryReply) Body() body.Reply {
	return body.Reply{Exchange: r.Exchange, Status: r.Status, Stop: r.Stop, Time: r.Time, Message: json.RawMessage(r.Message)}
}

// readOther is the 403 of a read of another session than the attempt's.
const readOther = "a runner reads only the session of its own current attempt"

func (s *Server) read(w http.ResponseWriter, r *http.Request, rn queue.Runner) {
	if s.cfg.History == nil {
		fail(w, http.StatusNotFound, "this service keeps no record")
		return
	}
	var b HistoryRead
	if !decode(r, &b) || b.Op == "" || b.Session == "" {
		fail(w, http.StatusBadRequest, "the body must be one JSON object with number, op and session")
		return
	}
	// The attempt must be this runner's and current: a runner reads the
	// history of the turn it runs, never of one that ended.
	j, _, err := s.cfg.Queue.CurrentAttempt(rn.ID, r.PathValue("id"), b.Number)
	if err != nil {
		s.queueError(w, err)
		return
	}
	if own := assignedSession(j); own == "" || b.Session != own {
		fail(w, http.StatusForbidden, readOther)
		return
	}
	a, err := Answer(s.cfg.History, b)
	switch {
	case errors.Is(err, errReadOther):
		fail(w, http.StatusForbidden, readOther)
	case errors.Is(err, errUnknownRead):
		fail(w, http.StatusBadRequest, "op is not a read this service knows")
	case err != nil:
		s.internal(w)
	default:
		writeJSON(w, http.StatusOK, a)
	}
}

var (
	errReadOther   = errors.New(readOther)
	errUnknownRead = errors.New("op is not a read this service knows")
)

// Answer answers the read b from h. b.Session is the runner's own: the
// caller checked it. A call of another session is refused (errReadOther).
func Answer(h HistoryReader, b HistoryRead) (HistoryAnswer, error) {
	if b.Op == ReadCallContext || b.Op == ReadReply {
		session, found, err := h.ExchangeSession(b.Exchange)
		if err != nil {
			return HistoryAnswer{}, err
		}
		if !found {
			return HistoryAnswer{}, nil
		}
		if session != b.Session {
			return HistoryAnswer{}, errReadOther
		}
	}
	sess, turn := b.Session, b.Turn
	var a HistoryAnswer
	var v any
	var err error
	switch b.Op {
	case ReadTurnStart:
		var t TurnStartValue
		t.Prompt, t.Context, t.ReplayFrom, t.Transcript, a.Found, err = h.TurnStart(sess, turn)
		v = t
	case ReadTurnBudget:
		var share float64
		share, a.Found, err = h.TurnBudget(sess, turn)
		v = share
	case ReadSessionTurns:
		v, err = h.SessionTurns(sess)
	case ReadTurnCalls:
		v, err = h.TurnCalls(sess, turn)
	case ReadTurnIncomplete:
		v, err = h.TurnIncomplete(sess, turn)
	case ReadTurnClosed:
		v, err = h.TurnClosed(sess, turn)
	case ReadTurnNotes:
		v, err = h.TurnNotes(sess, turn)
	case ReadTurnEnd:
		v, err = h.TurnEnd(sess, turn)
	case ReadTurnRan:
		v, err = h.TurnRan(sess, turn)
	case ReadCallContext:
		var c store.CallContext
		if c, a.Found, err = h.CallContext(b.Exchange, b.Full); a.Found {
			v = WireCall(c)
		}
	case ReadReply:
		var rep body.Reply
		if rep, a.Found, err = h.Reply(b.Exchange); a.Found {
			v = WireReply(rep)
		}
	case ReadContinuation:
		v, err = h.Continuation(sess)
	case ReadUsedReplay:
		v, err = h.UsedReplay(sess)
	case ReadTranscript:
		v, err = h.Transcript(sess)
	case ReadTurnRecord:
		v, err = turnRecord(h, sess, turn, b.After)
	case ReadTurnStarts:
		v, err = turnStarts(h, sess, b.After)
	case ReadTurnPrompts:
		v, err = turnPrompts(h, sess, b.Turns, b.After)
	default:
		return HistoryAnswer{}, errUnknownRead
	}
	if err == nil && v != nil {
		a.Value, err = json.Marshal(v)
	}
	if err != nil {
		return HistoryAnswer{}, err
	}
	return a, nil
}

// turnRecord is turn_record's value: the page of turn's entries, and of the
// turns its history is built on, from after on (HistoryPage).
func turnRecord(h HistoryReader, session, turn string, after int) (HistoryPage, error) {
	w := recordWalk{h: h, session: session, p: pageFrom(after), seen: map[string]int{}}
	t := turn
	for t != "" && !w.p.full {
		next, err := w.turn(t)
		if err != nil {
			return HistoryPage{}, err
		}
		t = next
	}
	out := HistoryPage{Entries: w.out}
	if w.p.full {
		out.More, out.Next = true, w.p.stop
	}
	return out, nil
}

// pageFrom is an empty page of entries from after on.
func pageFrom(after int) *answerFill { return &answerFill{after: after} }

// answerFill fills one answer up to HistoryPageBytes, entry by entry, from entry
// after on. At least one entry goes in; stop is the first that did not.
type answerFill struct {
	after, n, size, stop int
	full                 bool
}

// idle says the next entry goes in no answer this read makes: it is before
// after, or the answer is full. It counts the entry. An entry the walk must
// still see (a piece, to know it was held) goes through take instead.
func (f *answerFill) idle() bool {
	if f.full || f.n < f.after {
		f.n++
		return true
	}
	return false
}

// take says whether the next entry, of about size bytes on the wire, goes in
// the answer: false for the entries before after, and once it is full.
func (f *answerFill) take(size int) bool {
	n := f.n
	f.n++
	if n < f.after || f.full {
		return false
	}
	if n > f.after && f.size+size > HistoryPageBytes {
		f.full, f.stop = true, n
		return false
	}
	f.size += size
	return true
}

// base64Size is the length of b's base64 on the wire.
func base64Size(n int) int { return (n + 2) / 3 * 4 }

// recordWalk walks turn_record's entries, keeping the page's.
type recordWalk struct {
	h       HistoryReader
	session string
	p       *answerFill
	seen    map[string]int // each piece an entry held, by hash: its place (HistoryRef)
	out     []HistoryEntry
	turns   []string // the session's, read once a turn leans on an earlier one
}

// value adds the entry of turn's read op, if it goes in.
func (w *recordWalk) value(turn, op string) error {
	if w.p.idle() {
		return nil
	}
	a, err := Answer(w.h, HistoryRead{Op: op, Session: w.session, Turn: turn})
	if err != nil {
		return err
	}
	if w.p.take(len(a.Value) + len(turn) + 64) {
		w.out = append(w.out, HistoryEntry{Turn: turn, Op: op, Found: a.Found, Value: a.Value})
	}
	return nil
}

// piece adds the entry of the piece hash of size bytes, the first time it
// comes, and answers its place; b, when set, is its bytes.
func (w *recordWalk) piece(hash string, size int, b []byte) (int, error) {
	if n, ok := w.seen[hash]; ok {
		return n, nil
	}
	n := len(w.seen)
	w.seen[hash] = n
	if !w.p.take(base64Size(size) + len(hash) + 64) {
		return n, nil
	}
	if b == nil {
		got, found, err := w.h.KeptPiece(hash)
		if err != nil {
			return 0, err
		}
		if !found {
			return 0, errors.New("jobs: a piece of a stored call is not kept")
		}
		b = got
	}
	w.out = append(w.out, HistoryEntry{Piece: &HistoryBytes{Hash: hash, JSON: b}})
	return n, nil
}

// turn adds the entries of turn, and answers the turn its history is built
// on, if any.
func (w *recordWalk) turn(turn string) (string, error) {
	for _, op := range []string{ReadTurnStart, ReadTurnBudget, ReadTurnRan, ReadTurnIncomplete, ReadTurnClosed, ReadTurnEnd, ReadTurnNotes, ReadTurnCalls} {
		if err := w.value(turn, op); err != nil {
			return "", err
		}
	}
	_, _, _, _, found, err := w.h.TurnStart(w.session, turn)
	if err != nil {
		return "", err
	}
	ran, err := w.h.TurnRan(w.session, turn)
	if err != nil {
		return "", err
	}
	calls, err := w.h.TurnCalls(w.session, turn)
	if err != nil {
		return "", err
	}
	for _, c := range calls {
		if err := w.call(turn, c.Exchange); err != nil {
			return "", err
		}
	}
	if !found || !(ran.NoModel || noneAccepted(calls)) {
		return "", nil
	}
	if w.turns == nil {
		if w.turns, err = w.h.SessionTurns(w.session); err != nil {
			return "", err
		}
	}
	for i, u := range w.turns {
		if u == turn && i+1 < len(w.turns) {
			return w.turns[i+1], nil
		}
	}
	return "", nil
}

// call adds the entries of the call x of turn: its pieces no entry before
// held, then the call.
func (w *recordWalk) call(turn, x string) error {
	if w.p.full {
		return nil
	}
	// As call_context and reply: a call whose body is another session's is
	// refused, and one with none is not there.
	owner, found, err := w.h.ExchangeSession(x)
	if err != nil {
		return err
	}
	if !found {
		return nil
	}
	if owner != w.session {
		return errReadOther
	}
	rep, replied, err := w.h.Reply(x)
	if err != nil {
		return err
	}
	cc, ok, err := w.h.CallContext(x, false)
	if err != nil {
		return err
	}
	q := HistoryRequest{Exchange: x}
	size := len(x) + 128
	if ok {
		q = HistoryRequest{Exchange: x, Found: true, Session: cc.Session, Vendor: cc.Vendor, Time: cc.Time, Size: cc.Size,
			StopReason: cc.StopReason, Request: []byte(cc.Request), Pieces: make([]HistoryRef, len(cc.Pieces))}
		size += base64Size(len(cc.Request))
		for i, p := range cc.Pieces {
			n, err := w.piece(p.Hash, p.Size, nil)
			if err != nil {
				return err
			}
			q.Pieces[i] = HistoryRef{Kind: p.Kind, Label: p.Label, N: n}
			size += len(p.Kind) + len(p.Label) + 32
		}
		if cc.Reply != nil {
			// The kept reply CallContext reads is the one Reply reads.
			var msg []byte
			if replied {
				msg = rep.Message
			}
			n, err := w.piece(cc.Reply.Hash, cc.Reply.Size, msg)
			if err != nil {
				return err
			}
			q.Reply = &HistoryRef{Kind: cc.Reply.Kind, Label: cc.Reply.Label, N: n}
		}
	}
	var r *HistoryReplyRef
	if replied {
		n, err := w.piece(body.Piece{JSON: rep.Message}.Hash(), len(rep.Message), rep.Message)
		if err != nil {
			return err
		}
		r = &HistoryReplyRef{Status: rep.Status, Stop: rep.Stop, Time: rep.Time, N: n}
	}
	if w.p.take(size) {
		w.out = append(w.out, HistoryEntry{Turn: turn, Call: &q, Reply: r})
	}
	return nil
}

// noneAccepted says no call of calls got a 2xx: a turn whose history may be
// the turn before it and a note (replay's notReached).
func noneAccepted(calls []store.Call) bool {
	for _, c := range calls {
		if c.Responded && c.Status >= 200 && c.Status < 300 {
			return false
		}
	}
	return true
}

// turnStarts is turn_starts' value: the page of the session's turns from
// after on, each with its prompt's keys in place of the prompt
// (replay.Start). The store holds one prompt at a time to make the keys.
func turnStarts(h HistoryReader, session string, after int) (HistoryStarts, error) {
	rows, err := h.TurnStarts(session, replay.PromptKeys)
	if err != nil {
		return HistoryStarts{}, err
	}
	f := pageFrom(after)
	out := HistoryStarts{Starts: []replay.Start{}}
	for _, r := range rows {
		size := len(r.Turn) + 64
		for _, k := range r.Keys {
			size += len(k) + 3
		}
		if f.take(size) {
			out.Starts = append(out.Starts, replay.Start{Turn: r.Turn, Transcript: r.Transcript, Context: r.Context, Keys: r.Keys})
		}
		if f.full {
			break
		}
	}
	out.More, out.Next = f.full, f.stop
	return out, nil
}

// turnPrompts is turn_prompts' value: the page of the prompts of turns from
// after on, each text once.
func turnPrompts(h HistoryReader, session string, turns []string, after int) (HistoryPrompts, error) {
	f := pageFrom(after)
	out := HistoryPrompts{Texts: []string{}, Of: map[string]int{}}
	at := map[string]int{} // a text's place in out.Texts, by its hash
	for _, t := range turns {
		if f.idle() {
			if f.full {
				break
			}
			continue
		}
		p, _, _, _, found, err := h.TurnStart(session, t)
		if err != nil {
			return HistoryPrompts{}, err
		}
		key := body.Piece{JSON: json.RawMessage(p)}.Hash()
		i, have := at[key]
		size := len(t) + 16
		if !have {
			q, _ := json.Marshal(p)
			size += len(q)
		}
		if !f.take(size) {
			break
		}
		if !found {
			continue
		}
		if !have {
			i = len(out.Texts)
			at[key] = i
			out.Texts = append(out.Texts, p)
		}
		out.Of[t] = i
	}
	out.More, out.Next = f.full, f.stop
	return out, nil
}

// MaxHeld bounds the events, calls and replies one held question names.
const MaxHeld = 2000

// HeldAsk is the body of POST /api/v0/runner/record/held: what the runner
// holds of one turn it ran, or a part of it.
type HeldAsk struct {
	Protocol int               `json:"protocol"`
	Session  string            `json:"session"`
	Turn     string            `json:"turn"`
	Events   []store.HeldEvent `json:"events,omitempty"`
	Calls    []string          `json:"calls,omitempty"`
	Replies  []string          `json:"replies,omitempty"`
}

// held answers what control lacks of a turn the runner ran and that has
// ended there. A turn it did not run, or one it still runs, gets 403.
func (s *Server) held(w http.ResponseWriter, r *http.Request, rn queue.Runner) {
	if s.cfg.History == nil {
		fail(w, http.StatusNotFound, "this service keeps no record")
		return
	}
	var b HeldAsk
	if !decode(r, &b) || b.Session == "" || b.Turn == "" || len(b.Events) > MaxHeld || len(b.Calls) > MaxHeld || len(b.Replies) > MaxHeld {
		fail(w, http.StatusBadRequest, "the body must be one JSON object with protocol, session and turn, and at most 2000 events, calls and replies")
		return
	}
	ran, err := s.cfg.Queue.RanOn(rn.ID, b.Session, b.Turn)
	if err != nil {
		s.internal(w)
		return
	}
	if !ran {
		fail(w, http.StatusForbidden, "a runner asks only of a turn it ran and has ended")
		return
	}
	// The check stops when the runner stops waiting for it (its client's
	// timeout, or a stop): control does no work no one reads. Its reply then
	// says so, never a 200: an empty 200 would read as nothing lacking (Fable
	// t_7de2f8c9c8e28cc5 P1).
	lacking, err := s.cfg.History.LacksContext(r.Context(), b.Session, b.Turn, store.TurnHolding{Events: b.Events, Calls: b.Calls, Replies: b.Replies})
	if err != nil {
		if r.Context().Err() != nil {
			fail(w, http.StatusServiceUnavailable, "the check stopped: the runner stopped waiting for it")
			return
		}
		s.internal(w)
		return
	}
	writeJSON(w, http.StatusOK, lacking)
}
