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
	"net/http"
	"time"

	"github.com/staysup/agentbus/body"
	"github.com/staysup/agentbus/queue"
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
)

// HistoryRead is the body of POST /api/v0/runner/attempts/{id}/read.
type HistoryRead struct {
	Number   int    `json:"number" doc:"The current attempt's number."`
	Protocol int    `json:"protocol,omitempty" doc:"The runner protocol the runner speaks."`
	Op       string `json:"op" doc:"The read: turn_start, turn_budget, session_turns, turn_calls, turn_incomplete, turn_closed, turn_notes, turn_end, turn_ran, call_context, reply, continuation, used_replay or transcript."`
	Session  string `json:"session" doc:"The session read: the attempt's own. Any other gets 403."`
	Turn     string `json:"turn,omitempty" doc:"The turn read, for a turn_ read."`
	Exchange string `json:"exchange,omitempty" doc:"The call read, for call_context and reply: a call of the session. One of another session gets 403."`
	Full     bool   `json:"full,omitempty" doc:"For call_context: each piece's bytes too."`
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
	if b.Op == ReadCallContext || b.Op == ReadReply {
		session, found, err := s.cfg.History.ExchangeSession(b.Exchange)
		if err != nil {
			s.internal(w)
			return
		}
		if !found {
			writeJSON(w, http.StatusOK, HistoryAnswer{})
			return
		}
		if session != b.Session {
			fail(w, http.StatusForbidden, readOther)
			return
		}
	}
	h, sess, turn := s.cfg.History, b.Session, b.Turn
	var a HistoryAnswer
	var v any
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
		fail(w, http.StatusBadRequest, "op is not a read this service knows")
		return
	}
	if err == nil && v != nil {
		a.Value, err = json.Marshal(v)
	}
	if err != nil {
		s.internal(w)
		return
	}
	writeJSON(w, http.StatusOK, a)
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
