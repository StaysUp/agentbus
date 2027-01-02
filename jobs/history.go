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
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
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
	TurnStarts(session string, keys func(prompt string, context int) []string, each func(store.TurnStartRow) error) error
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
	Turns    []string `json:"turns,omitempty" doc:"For turn_prompts: the turns whose prompts are read, at most MaxPromptTurns."`
}

// A read of turn_record, turn_starts or turn_prompts is answered as one
// stream, written as control walks the record once: one HistoryEntry a line
// (application/x-ndjson), the last one End. A stream without its End (cut,
// control stopped, or an error after its first line) is no answer: the
// runner throws it away and reads again, as any read that failed. One line is
// no larger than one read's whole answer before, the whole has no bound, and
// control holds one entry of it at a time.
const StreamType = "application/x-ndjson"

// MaxPromptTurns bounds the turns one turn_prompts names: 100,000 turn ids
// would pass MaxBody, so a runner asks for them in parts.
const MaxPromptTurns = 10_000

// HistoryEntry is one line of a stream.
//
// turn_record: for the turn read, and each turn its history may be built on
// (the one before a turn that ran no model, or none of whose calls got a
// 2xx: replay's ranHistory and notReached), one after another, first an
// entry for what each of turn_start, turn_budget, turn_ran, turn_incomplete,
// turn_closed, turn_end, turn_notes and turn_calls answers (Op, Found,
// Value), then for each call, the pieces of it no line before held (Piece),
// and the call itself (Call, Reply), as call_context with full and reply read
// it. A call names each piece by its place among the pieces sent before it
// in the same stream, so the stream agrees with itself whatever the record
// gains meanwhile.
//
// turn_starts: one Start for each of the session's turns, newest first.
//
// turn_prompts: for each turn asked that has a turn.started, its Prompt, or,
// when a turn before it in the stream has the same one, Like, that turn.
type HistoryEntry struct {
	Turn   string           `json:"turn,omitempty"`
	Op     string           `json:"op,omitempty" doc:"The read whose answer this is: Found and Value as it answers them."`
	Found  bool             `json:"found,omitempty"`
	Value  json.RawMessage  `json:"value,omitempty"`
	Piece  *HistoryBytes    `json:"piece,omitempty"`
	Call   *HistoryRequest  `json:"call,omitempty"`
	Reply  *HistoryReplyRef `json:"reply,omitempty"`
	Start  *replay.Start    `json:"start,omitempty"`
	Prompt *string          `json:"prompt,omitempty"`
	Like   string           `json:"like,omitempty"`
	End    bool             `json:"end,omitempty" doc:"The last line: the answer is whole."`
}

// HistoryBytes is a piece's bytes, base64, once for every call that
// carries it.
type HistoryBytes struct {
	Hash string `json:"hash"`
	JSON []byte `json:"json"`
}

// HistoryRef is a piece of a call, by its place among the pieces sent before
// it in the same stream: the Nth piece line, counting from 0.
type HistoryRef struct {
	Kind  string `json:"k,omitempty"`
	Label string `json:"l,omitempty"`
	N     int    `json:"n"`
}

// HistoryRequest is a call's stored request, as call_context with full
// reads it, each piece by its place (HistoryRef). Found is false for a call
// with no request stored.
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
// by its place (HistoryRef).
type HistoryReplyRef struct {
	Status int       `json:"status"`
	Stop   string    `json:"stop,omitempty"`
	Time   time.Time `json:"time"`
	N      int       `json:"n"`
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
	if IsStream(b.Op) {
		s.stream(w, b)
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

// stream answers the stream read b (Stream). An error before the first line
// is answered as any read's; one after it ends the connection with no End,
// so the runner reads again.
func (s *Server) stream(w http.ResponseWriter, b HistoryRead) {
	started, err := ServeStream(w, s.cfg.History, b)
	switch {
	case err == nil:
	case started:
		if s.Logf != nil {
			s.Logf("history.stream_cut op=%s session=%s", b.Op, b.Session)
		}
		panic(http.ErrAbortHandler)
	case errors.Is(err, errReadOther):
		fail(w, http.StatusForbidden, readOther)
	case errors.Is(err, errTooManyTurns):
		fail(w, http.StatusBadRequest, "turns names more than "+strconv.Itoa(MaxPromptTurns)+" turns")
	default:
		s.internal(w)
	}
}

// ServeStream writes the stream read b of h to w, a line at a time, each
// flushed as it is made: control holds one line, whatever the whole, and
// no read of the store while it writes (Stream). The server sets no limit on
// writing a reply (cmd/agentbus), and none is set here: a runner that stops
// reading holds this handler and its one line until its connection ends, and
// a runner that is gone ends it by TCP's keepalive. started says the first
// line went out: past it, an error cannot be a status any more.
func ServeStream(w http.ResponseWriter, h HistoryReader, b HistoryRead) (started bool, err error) {
	rc := http.NewResponseController(w)
	var line bytes.Buffer
	enc := json.NewEncoder(&line)
	enc.SetEscapeHTML(false)
	err = Stream(h, b, func(e HistoryEntry) error {
		line.Reset()
		if err := enc.Encode(e); err != nil { // one line, with its newline
			return err
		}
		if !started {
			w.Header().Set("Content-Type", StreamType)
			w.WriteHeader(http.StatusOK)
			started = true
		}
		if _, err := w.Write(line.Bytes()); err != nil {
			return errStreamWrite
		}
		if err := rc.Flush(); err != nil {
			return errStreamWrite
		}
		return nil
	})
	return started, err
}

var errStreamWrite = errors.New("jobs: a line of a stream could not be written")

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

// IsStream says the read op is answered as a stream (Stream).
func IsStream(op string) bool {
	return op == ReadTurnRecord || op == ReadTurnStarts || op == ReadTurnPrompts
}

// Stream answers the stream read b from h, line by line into emit, the last
// one End. b.Session is the runner's own: the caller checked it. A call of
// another session is refused (errReadOther). It walks the record once and
// holds one entry at a time; each read of h is its own, so emit may wait for
// a slow runner while the store goes on.
func Stream(h HistoryReader, b HistoryRead, emit func(HistoryEntry) error) error {
	var err error
	switch b.Op {
	case ReadTurnRecord:
		w := recordWalk{h: h, session: b.Session, emit: emit, seen: map[string]int{}}
		for t := b.Turn; t != "" && err == nil; {
			t, err = w.turn(t)
		}
	case ReadTurnStarts:
		err = h.TurnStarts(b.Session, replay.PromptKeys, func(r store.TurnStartRow) error {
			return emit(HistoryEntry{Start: &replay.Start{Turn: r.Turn, Transcript: r.Transcript, Context: r.Context, Keys: r.Keys}})
		})
	case ReadTurnPrompts:
		err = turnPrompts(h, b.Session, b.Turns, emit)
	default:
		return errUnknownRead
	}
	if err != nil {
		return err
	}
	return emit(HistoryEntry{End: true})
}

// recordWalk walks turn_record's entries once.
type recordWalk struct {
	h       HistoryReader
	session string
	emit    func(HistoryEntry) error
	seen    map[string]int // each piece sent, by hash: its place (HistoryRef)
	tools   []bool         // whether each piece sent offers a tool, by its place
	turns   []string       // the session's, read once, when a turn leans on an earlier one
}

// value sends the entry of turn's read op: v, found.
func (w *recordWalk) value(turn, op string, v any, found bool) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return w.emit(HistoryEntry{Turn: turn, Op: op, Found: found, Value: b})
}

// turn sends the entries of turn, and answers the turn its history is built
// on, if any. Each value is read once, sent, and used.
func (w *recordWalk) turn(turn string) (string, error) {
	h, s := w.h, w.session
	var st TurnStartValue
	var found bool
	var err error
	if st.Prompt, st.Context, st.ReplayFrom, st.Transcript, found, err = h.TurnStart(s, turn); err != nil {
		return "", err
	}
	if err := w.value(turn, ReadTurnStart, st, found); err != nil {
		return "", err
	}
	share, ok, err := h.TurnBudget(s, turn)
	if err != nil {
		return "", err
	}
	if err := w.value(turn, ReadTurnBudget, share, ok); err != nil {
		return "", err
	}
	ran, err := h.TurnRan(s, turn)
	if err != nil {
		return "", err
	}
	if err := w.value(turn, ReadTurnRan, ran, false); err != nil {
		return "", err
	}
	incomplete, err := h.TurnIncomplete(s, turn)
	if err != nil {
		return "", err
	}
	if err := w.value(turn, ReadTurnIncomplete, incomplete, false); err != nil {
		return "", err
	}
	closed, err := h.TurnClosed(s, turn)
	if err != nil {
		return "", err
	}
	if err := w.value(turn, ReadTurnClosed, closed, false); err != nil {
		return "", err
	}
	end, err := h.TurnEnd(s, turn)
	if err != nil {
		return "", err
	}
	if err := w.value(turn, ReadTurnEnd, end, false); err != nil {
		return "", err
	}
	notes, err := h.TurnNotes(s, turn)
	if err != nil {
		return "", err
	}
	if err := w.value(turn, ReadTurnNotes, notes, false); err != nil {
		return "", err
	}
	calls, err := h.TurnCalls(s, turn)
	if err != nil {
		return "", err
	}
	if err := w.value(turn, ReadTurnCalls, calls, false); err != nil {
		return "", err
	}
	// The model may have read the turn when a call that offers tools got a
	// 2xx: the turn is then its own history. With none, its history is the
	// turn before it and a note, whatever its side calls got (replay's
	// notReached), so the walk goes on. Which turn a history needs is
	// replay's to say: one this stream lacks the runner reads by another.
	read := false
	for _, c := range calls {
		tools, err := w.call(turn, c.Exchange)
		if err != nil {
			return "", err
		}
		read = read || tools && c.Responded && c.Status >= 200 && c.Status < 300
	}
	if !found || read && !ran.NoModel {
		return "", nil
	}
	if w.turns == nil {
		if w.turns, err = h.SessionTurns(s); err != nil {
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

// piece sends the piece hash, of kind, the first time it comes, and answers
// its place; b, when set, is its bytes, else they are read now.
func (w *recordWalk) piece(kind, hash string, b []byte) (int, error) {
	if n, ok := w.seen[hash]; ok {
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
	if err := w.emit(HistoryEntry{Piece: &HistoryBytes{Hash: hash, JSON: b}}); err != nil {
		return 0, err
	}
	n := len(w.seen)
	w.seen[hash] = n
	w.tools = append(w.tools, replay.OffersTools(kind, b))
	return n, nil
}

// call sends the call x of turn: its pieces no line before held, then the
// call. Its request and its reply are each read once. tools says it offers the
// model tools, or that its request is not kept, so nothing says it does not.
func (w *recordWalk) call(turn, x string) (tools bool, err error) {
	// As call_context and reply: a call whose body is another session's is
	// refused, and one with none is not there.
	owner, found, err := w.h.ExchangeSession(x)
	if err != nil {
		return false, err
	}
	if !found {
		return true, nil
	}
	if owner != w.session {
		return false, errReadOther
	}
	rep, replied, err := w.h.Reply(x)
	if err != nil {
		return false, err
	}
	cc, ok, err := w.h.CallContext(x, false)
	if err != nil {
		return false, err
	}
	tools = !ok
	q := HistoryRequest{Exchange: x}
	if ok {
		q = HistoryRequest{Exchange: x, Found: true, Session: cc.Session, Vendor: cc.Vendor, Time: cc.Time, Size: cc.Size,
			StopReason: cc.StopReason, Request: []byte(cc.Request), Pieces: make([]HistoryRef, len(cc.Pieces))}
		for i, p := range cc.Pieces {
			n, err := w.piece(p.Kind, p.Hash, nil)
			if err != nil {
				return false, err
			}
			tools = tools || w.tools[n]
			q.Pieces[i] = HistoryRef{Kind: p.Kind, Label: p.Label, N: n}
		}
		if cc.Reply != nil {
			// The kept reply CallContext reads is the one Reply read, unless
			// a reply came between the two reads: then it is read now.
			var msg []byte
			if replied && (body.Piece{JSON: rep.Message}).Hash() == cc.Reply.Hash {
				msg = rep.Message
			}
			n, err := w.piece(cc.Reply.Kind, cc.Reply.Hash, msg)
			if err != nil {
				return false, err
			}
			q.Reply = &HistoryRef{Kind: cc.Reply.Kind, Label: cc.Reply.Label, N: n}
		}
	}
	var r *HistoryReplyRef
	if replied {
		n, err := w.piece(body.Message, body.Piece{JSON: rep.Message}.Hash(), rep.Message)
		if err != nil {
			return false, err
		}
		r = &HistoryReplyRef{Status: rep.Status, Stop: rep.Stop, Time: rep.Time, N: n}
	}
	return tools, w.emit(HistoryEntry{Turn: turn, Call: &q, Reply: r})
}

// turnPrompts sends the prompt of each of turns that has a turn.started,
// each text once: a turn whose text a turn before it in the stream had names
// that turn (Like).
func turnPrompts(h HistoryReader, session string, turns []string, emit func(HistoryEntry) error) error {
	if len(turns) > MaxPromptTurns {
		return errTooManyTurns
	}
	sent := map[string]string{} // the turn each text went with, by its hash
	for _, t := range turns {
		p, _, _, _, found, err := h.TurnStart(session, t)
		if err != nil {
			return err
		}
		if !found {
			continue
		}
		key := body.Piece{JSON: json.RawMessage(p)}.Hash()
		if like, ok := sent[key]; ok {
			err = emit(HistoryEntry{Turn: t, Like: like})
		} else {
			sent[key] = t
			err = emit(HistoryEntry{Turn: t, Prompt: &p})
		}
		if err != nil {
			return err
		}
	}
	return nil
}

var errTooManyTurns = errors.New("turns names more than MaxPromptTurns turns")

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
