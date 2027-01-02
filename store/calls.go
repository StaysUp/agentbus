package store

// Model calls' request bodies, split into pieces. Each piece is kept once in
// pieces, under the SHA-256 of its bytes; a call keeps its other top-level
// fields and the ordered list of its pieces' hashes, in runs (lists.go). A session sends the same
// system prompt and tools on every call, and each call repeats the
// conversation so far, so most of a call's pieces are already stored.
//
// Only bodies are kept, never headers. A reply is kept as the message the
// adapter rebuilt from it (body.Reply), as one piece, under the call's
// exchange in replies: a turn's last reply comes back in no later request of
// that turn, and replaying the turn needs it exactly.

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/staysup/agentbus/body"
	"github.com/staysup/agentbus/redact"
)

const callsSchema = `
CREATE TABLE IF NOT EXISTS pieces (
	hash    TEXT    PRIMARY KEY, -- of the raw bytes
	held    INTEGER NOT NULL,    -- how bytes holds them (held.go)
	size    INTEGER NOT NULL,    -- of the raw bytes
	bytes   BLOB    NOT NULL,
	created INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS calls (
	exchange TEXT    PRIMARY KEY,
	session  TEXT    NOT NULL,
	vendor   TEXT    NOT NULL,
	time     INTEGER NOT NULL,
	size     INTEGER NOT NULL,
	top      BLOB    NOT NULL, -- the skeleton of the request's top fields: a run
	top_list BLOB    NOT NULL, -- the pieces of the top, in runs
	list     BLOB    NOT NULL  -- the pieces of the call, in runs
);
CREATE INDEX IF NOT EXISTS calls_session ON calls(session, time);
-- A piece a runner sent whose bytes changed when control hid its own
-- credentials in them: the hash it was sent under, and the hash of the
-- bytes kept (KeepPiece). PieceBytes reads the kept bytes by either.
CREATE TABLE IF NOT EXISTS piece_aliases (
	sent TEXT PRIMARY KEY,
	kept TEXT NOT NULL
);
-- The pieces a runner sent (KeepPiece) that no kept call or reply has used
-- yet: a call's manifest, a protocol-13 runner's whole top, and the call's
-- content pieces as they arrive. They wait here, never in pieces, so pieces
-- holds only what a call or reply names. Keeping the call or reply writes
-- the content into pieces itself (KeepCall, KeepReply), and control then
-- forgets the waiting rows it used (ForgetSent): a transport copy is read
-- once and not kept (2026-12-14: 1.8 GB of pieces were such copies). They
-- are kept as they came: they stay for moments, and are not worth compressing.
CREATE TABLE IF NOT EXISTS sent_pieces (
	hash    TEXT    PRIMARY KEY,
	bytes   BLOB    NOT NULL,
	size    INTEGER NOT NULL,
	created INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS replies (
	exchange TEXT    PRIMARY KEY,
	hash     TEXT    NOT NULL,
	status   INTEGER NOT NULL,
	stop     TEXT    NOT NULL,
	time     INTEGER NOT NULL
);
`

// KeepCall stores a call's top-level fields and piece list, and each piece
// not stored yet. A second call with the same exchange is ignored.
//
// Every credential this process handled is hidden in what is kept, as in
// events (redact.Known): in every string of the pieces and the top fields,
// keys included, and in each piece's label. A request carries the
// conversation, whose tool output can quote one. A piece is named by its
// bytes as kept.
//
// The top's large values are kept as pieces too (body.SplitTop). The row
// names its skeleton and both lists by their runs (lists.go), and
// CallContext joins them back.
func (s *Store) KeepCall(c body.Call) error {
	c.Pieces = append([]body.Piece(nil), c.Pieces...)
	for i := range c.Pieces {
		c.Pieces[i].JSON, _ = redact.Known.HideJSON(c.Pieces[i].JSON, nil)
		c.Pieces[i].Label = redact.Known.Hide(c.Pieces[i].Label)
	}
	c.Top, _ = redact.Known.HideJSON(c.Top, nil)
	skeleton, tops := body.SplitTop(c.Top)
	refs := make([]pieceRef, len(c.Pieces))
	keep := make([]newPiece, 0, len(c.Pieces)+len(tops))
	for i, p := range c.Pieces {
		refs[i] = pieceRef{Hash: p.Hash(), Kind: p.Kind, Label: p.Label}
		keep = append(keep, newPiece{hash: refs[i].Hash, bytes: p.JSON})
	}
	topRefs := make([]topRef, len(tops))
	for i, p := range tops {
		topRefs[i] = topRef{at: p.At, hash: p.Hash()}
		keep = append(keep, newPiece{hash: topRefs[i].hash, bytes: p.JSON})
	}
	form, err := formOf(skeleton, topRefs, refs)
	if err != nil {
		return err
	}
	now := c.Time.UnixNano()
	s.packNew(keep)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return ErrClosed
	}
	tx, err := s.w.Begin()
	if err != nil {
		return fmt.Errorf("store: write a call: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if err := s.keepPieces(tx, keep, now); err != nil {
		return fmt.Errorf("store: write a piece: %w", err)
	}
	if err := s.keepRuns(tx, form.runs); err != nil {
		return fmt.Errorf("store: write a call's list: %w", err)
	}
	if _, err := tx.Exec(`INSERT INTO calls(exchange, session, vendor, time, size, top, top_list, list)
		VALUES(?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT(exchange) DO NOTHING`,
		c.Exchange, c.Session, c.Vendor, now, c.Size, form.top, form.topList, form.list); err != nil {
		return fmt.Errorf("store: write a call: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("store: write a call: %w", err)
	}
	s.wakeIndex()
	return nil
}

// newPiece is a piece a call or reply names, to keep when it is not held.
type newPiece struct {
	hash  string
	bytes []byte
	// packed is bytes as pieces holds them, once packNew has made it.
	packed []byte
	held   form
}

// packNew packs the pieces of ps the record does not hold, before the write
// lock is taken, so no other writer waits for it. It is only work done ahead:
// keepPieces decides what is written, and packs what this passed over.
func (s *Store) packNew(ps []newPiece) {
	hashes := make([]string, len(ps))
	for i, p := range ps {
		hashes[i] = p.hash
	}
	list, err := lacked(s.r, "pieces", hashes)
	if err != nil {
		return // keepPieces reads the same, and says what is wrong
	}
	missing := make(map[string]bool, len(list))
	for _, h := range list {
		missing[h] = true
	}
	for i := range ps {
		if p := &ps[i]; missing[p.hash] {
			delete(missing, p.hash)
			p.held, p.packed = pack(p.bytes)
		}
	}
}

// keepPieces writes the pieces of ps the record does not hold. A sweep
// running now keeps every one of them. Called with s.mu held.
func (s *Store) keepPieces(tx *sql.Tx, ps []newPiece, created int64) error {
	hashes := make([]string, len(ps))
	for i, p := range ps {
		hashes[i] = p.hash
		s.noteNamed(p.hash)
	}
	list, err := lacked(tx, "pieces", hashes)
	if err != nil {
		return err
	}
	missing := make(map[string]bool, len(list))
	for _, h := range list {
		missing[h] = true
	}
	for _, p := range ps {
		if !missing[p.hash] {
			continue
		}
		delete(missing, p.hash)
		if err := putPiece(tx, p, created); err != nil {
			return err
		}
	}
	return nil
}

// putPiece writes a piece the record does not hold.
func putPiece(x execer, p newPiece, created int64) error {
	if p.packed == nil {
		p.held, p.packed = pack(p.bytes)
	}
	_, err := x.Exec(`INSERT INTO pieces(hash, held, size, bytes, created) VALUES(?, ?, ?, ?, ?)`, p.hash, p.held, len(p.bytes), p.packed, created)
	return err
}

// KeepReply stores a call's rebuilt reply: the message as one piece, and the
// row naming it. A second reply for the same exchange is ignored.
//
// Every credential this process handled is hidden in it and its stop word, as
// in KeepCall.
func (s *Store) KeepReply(r body.Reply) error {
	r.Message, _ = redact.Known.HideJSON(r.Message, nil)
	r.Stop = redact.Known.Hide(r.Stop)
	p := body.Piece{Kind: body.Message, Label: "assistant", JSON: r.Message}
	h := p.Hash()
	keep := []newPiece{{hash: h, bytes: r.Message}}
	s.packNew(keep)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return ErrClosed
	}
	tx, err := s.w.Begin()
	if err != nil {
		return fmt.Errorf("store: write a reply: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	now := r.Time.UnixNano()
	if err := s.keepPieces(tx, keep, now); err != nil {
		return fmt.Errorf("store: write a piece: %w", err)
	}
	if _, err := tx.Exec(`INSERT INTO replies(exchange, hash, status, stop, time) VALUES(?, ?, ?, ?, ?)
		ON CONFLICT(exchange) DO NOTHING`, r.Exchange, h, r.Status, r.Stop, now); err != nil {
		return fmt.Errorf("store: write a reply: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("store: write a reply: %w", err)
	}
	s.wakeIndex()
	return nil
}

// KeepPiece keeps a piece a runner sent (jobs.RecordPart), when its bytes,
// as sent, are what hash names: so the check is of the runner's bytes, not
// of what control makes of them. Every credential this process handled is
// then hidden in it, as in KeepCall, and the hidden bytes are kept under
// their own hash; when that differs, hash is noted as naming them, so a body
// that names hash reads the hidden bytes (Codex t_a95d6b80727ee643 P2: a
// credential only control knew changed the hash, and the body was not kept).
// kept is false only for bytes that are not what hash names.
//
// The piece waits in sent_pieces, not in pieces, until the call or reply that
// uses it is kept (ForgetSent). A piece pieces holds already is not kept
// twice.
func (s *Store) KeepPiece(hash string, b []byte) (kept bool, err error) {
	if (body.Piece{JSON: b}).Hash() != hash {
		return false, nil
	}
	hidden, _ := redact.Known.HideJSON(b, nil)
	kh := body.Piece{JSON: hidden}.Hash()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return false, ErrClosed
	}
	tx, err := s.w.Begin()
	if err != nil {
		return false, fmt.Errorf("store: write a piece: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.Exec(`INSERT INTO sent_pieces(hash, bytes, size, created)
		SELECT ?, ?, ?, ? WHERE NOT EXISTS (SELECT 1 FROM pieces WHERE hash = ?)
		ON CONFLICT(hash) DO NOTHING`, kh, hidden, len(hidden), time.Now().UnixNano(), kh); err != nil {
		return false, fmt.Errorf("store: write a piece: %w", err)
	}
	// A piece kept before the call that names it: a sweep running now
	// keeps it (control's; a runner keeps its calls whole, KeepCall).
	s.noteNamed(kh)
	if kh != hash {
		if _, err := tx.Exec(`INSERT INTO piece_aliases(sent, kept) VALUES(?, ?) ON CONFLICT(sent) DO NOTHING`, hash, kh); err != nil {
			return false, fmt.Errorf("store: write a piece: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return false, fmt.Errorf("store: write a piece: %w", err)
	}
	return true, nil
}

// ForgetSent lets go of the pieces a runner sent (KeepPiece) that a call or
// reply just kept has used, by the hashes the runner sent them under: what
// of them is the call's content is in pieces now (KeepCall, KeepReply), and
// the rest (its manifest, a whole top) is a transport copy, read once. A
// hash that names no waiting piece is passed over; a row of pieces is never
// touched. A later body that names a piece let go here finds it missing,
// and its runner sends it again (jobs.RecordAck.Missing).
//
// A piece whose bytes control changed (its hash has an alias) stays: the
// alias is kept once and never moved, so a credential control learns before
// the piece comes again would hide it under another hash, and the alias
// would name bytes let go here, missing on every try (CodeRabbit,
// 2026-12-14). Such pieces quote a credential of control's, so they are few.
func (s *Store) ForgetSent(hashes []string) error {
	if len(hashes) == 0 {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return ErrClosed
	}
	tx, err := s.w.Begin()
	if err != nil {
		return fmt.Errorf("store: forget sent pieces: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	del, err := tx.Prepare(`DELETE FROM sent_pieces WHERE hash = ? AND NOT EXISTS (SELECT 1 FROM piece_aliases WHERE sent = ?)`)
	if err != nil {
		return fmt.Errorf("store: forget sent pieces: %w", err)
	}
	defer del.Close()
	for _, h := range hashes {
		if _, err := del.Exec(h, h); err != nil {
			return fmt.Errorf("store: forget sent pieces: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("store: forget sent pieces: %w", err)
	}
	return nil
}

// PieceBytes reads a kept piece by its hash, or by the hash a runner sent it
// under (KeepPiece), from pieces or, waiting for its call, sent_pieces. found
// is false when neither holds a piece of that hash.
func (s *Store) PieceBytes(hash string) (b []byte, found bool, err error) {
	var f form
	var size int64
	err = s.r.QueryRow(`WITH k(h) AS (SELECT COALESCE((SELECT kept FROM piece_aliases WHERE sent = ?), ?))
		SELECT held, size, bytes FROM pieces WHERE hash = (SELECT h FROM k)
		UNION ALL SELECT 0, size, bytes FROM sent_pieces WHERE hash = (SELECT h FROM k) LIMIT 1`, hash, hash).Scan(&f, &size, &b)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("store: read a piece: %w", err)
	}
	if b, err = unpack(f, size, b); err != nil {
		return nil, false, fmt.Errorf("store: read a piece: %w", err)
	}
	return b, true, nil
}

// Reply reads a call's kept reply. found is false when none is kept.
func (s *Store) Reply(exchange string) (r body.Reply, found bool, err error) {
	return readReply(s.r, exchange)
}

func readReply(q querier, exchange string) (r body.Reply, found bool, err error) {
	var h string
	var t int64
	err = q.QueryRow(`SELECT hash, status, stop, time FROM replies WHERE exchange = ?`, exchange).
		Scan(&h, &r.Status, &r.Stop, &t)
	if errors.Is(err, sql.ErrNoRows) {
		return r, false, nil
	}
	if err != nil {
		return r, false, fmt.Errorf("store: read a reply: %w", err)
	}
	b, err := pieceBytes(q, h)
	if err != nil {
		return r, false, fmt.Errorf("store: read a piece: %w", err)
	}
	r.Exchange, r.Time, r.Message = exchange, time.Unix(0, t).UTC(), json.RawMessage(b)
	return r, true, nil
}

// KeptPiece reads a kept piece by its hash, as CallContext reads each of a
// call's pieces: found is false when no piece of that hash is kept.
func (s *Store) KeptPiece(hash string) (b []byte, found bool, err error) {
	b, err = pieceBytes(s.r, hash)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("store: read a piece: %w", err)
	}
	return b, true, nil
}

// CallContext is a stored call's request: its top-level fields and its pieces
// in the order the request carried them.
type CallContext struct {
	Exchange string    `json:"exchange" doc:"The call: the exchange field of its events."`
	Session  string    `json:"session"`
	Vendor   string    `json:"vendor" doc:"The API format: anthropic or openai."`
	Time     time.Time `json:"time" doc:"When the gateway received the request."`
	Size     int       `json:"size" doc:"The request body's length in bytes, decoded."`
	// StopReason and Reply: the reply the adapter rebuilt, when one is kept.
	StopReason string          `json:"stop_reason,omitempty" doc:"The vendor's stop reason of the kept reply."`
	Reply      *Piece          `json:"reply,omitempty" doc:"The model's reply as the harness sends it back next, rebuilt from the stream. Anthropic: the assistant message, every block in full, thinking signatures included. OpenAI (codex): the list of response.completed's output items, each as the vendor sent it, encrypted reasoning included. Absent when none is kept: a reply that failed, was cut off, or came from an adapter that does not rebuild replies."`
	Request    json.RawMessage `json:"request" doc:"Every other top-level field of the request, such as model and max_tokens, in the request's order, values unchanged except that each credential AgentBus handled is replaced by [hidden]."`
	Pieces     []Piece         `json:"pieces" doc:"The pieces in the request's order."`
}

// Piece is one piece of a call.
type Piece struct {
	Kind         string          `json:"kind" doc:"system, tool, message (Anthropic), instructions, tool, input_item (OpenAI Responses)."`
	Label        string          `json:"label,omitempty" doc:"A tool's name, a message's role, an input item's role or type, a system block's type."`
	Hash         string          `json:"hash" doc:"The SHA-256 of the piece's bytes, in hex. The same piece in two calls has one hash and is stored once."`
	Size         int             `json:"size" doc:"The piece's length in bytes, as kept."`
	ApproxTokens int             `json:"approx_tokens" doc:"A rough token count: size / 2.66, measured on one Claude Code request; off by up to 15%. Not the vendor's tokenizer."`
	JSON         json.RawMessage `json:"json,omitempty" doc:"The piece, byte for byte as the request carried it, except that each credential AgentBus handled (a key or token it sent, got or gave a turn) is replaced by [hidden]: not re-encoded, not compacted, not escaped, so its SHA-256 is hash and its length is size. Read it as raw text to check that. Absent with full=false."`
}

// CallContext reads a stored call. found is false when no request body is
// stored for exchange. With full false, the pieces carry no JSON.
//
// It reads in one transaction, with one statement for the pieces: a call is
// hundreds of small reads, and taking the file's locks and preparing the
// statement for each took longer than reading them.
func (s *Store) CallContext(exchange string, full bool) (c CallContext, found bool, err error) {
	q, err := s.r.Begin()
	if err != nil {
		return c, false, fmt.Errorf("store: read a call: %w", err)
	}
	defer func() { _ = q.Rollback() }()
	st, err := q.Prepare(pieceBytesSQL)
	if err != nil {
		return c, false, fmt.Errorf("store: read a call: %w", err)
	}
	defer st.Close()
	piece := func(hash string) ([]byte, error) { return scanPiece(st.QueryRow(hash)) }
	var t int64
	var top, topList, list []byte
	err = q.QueryRow(`SELECT session, vendor, time, size, top, top_list, list FROM calls WHERE exchange = ?`, exchange).
		Scan(&c.Session, &c.Vendor, &t, &c.Size, &top, &topList, &list)
	if errors.Is(err, sql.ErrNoRows) {
		return c, false, nil
	}
	if err != nil {
		return c, false, fmt.Errorf("store: read a call: %w", err)
	}
	refs, err := newLists(q).pieces(list)
	if err != nil {
		return c, false, err
	}
	c.Exchange, c.Time = exchange, time.Unix(0, t).UTC()
	if c.Request, err = readTop(q, piece, top, topList); err != nil {
		return c, false, err
	}
	type got struct {
		size int
		data []byte
	}
	seen := map[string]got{}
	c.Pieces = make([]Piece, len(refs))
	for i, r := range refs {
		g, ok := seen[r.Hash]
		if !ok {
			var err error
			if full {
				g.data, err = piece(r.Hash)
				g.size = len(g.data)
			} else {
				err = q.QueryRow(`SELECT size FROM pieces WHERE hash = ?`, r.Hash).Scan(&g.size)
			}
			if err != nil {
				return c, false, fmt.Errorf("store: read a piece: %w", err)
			}
			seen[r.Hash] = g
		}
		c.Pieces[i] = Piece{Kind: r.Kind, Label: r.Label, Hash: r.Hash, Size: g.size,
			ApproxTokens: body.ApproxTokens(g.size), JSON: g.data}
	}
	rep, ok, err := readReply(q, exchange)
	if err != nil {
		return c, false, err
	}
	if ok {
		p := Piece{Kind: body.Message, Label: "assistant", Hash: body.Piece{JSON: rep.Message}.Hash(),
			Size: len(rep.Message), ApproxTokens: body.ApproxTokens(len(rep.Message))}
		if full {
			p.JSON = rep.Message
		}
		c.Reply, c.StopReason = &p, rep.Stop
	}
	return c, true, nil
}

// InTurn says the model call exchange is one of the turn's, in session: an
// event of that session's turn carries it.
func (s *Store) InTurn(exchange, session, turn string) (bool, error) {
	var n int
	err := s.r.QueryRow(`SELECT COUNT(*) FROM (SELECT 1 FROM events WHERE session = ? AND turn = ? AND kind IN ('model.requested', 'model.responded')
		AND json_extract(data, '$.exchange') = ? LIMIT 1)`, session, turn, exchange).Scan(&n)
	if err != nil {
		return false, fmt.Errorf("store: read a call: %w", err)
	}
	return n > 0, nil
}

// OtherTurns says an event of a turn other than turn, in session, carries the
// model call exchange: the call is that turn's.
func (s *Store) OtherTurns(exchange, session, turn string) (bool, error) {
	var n int
	err := s.r.QueryRow(`SELECT COUNT(*) FROM (SELECT 1 FROM events WHERE session = ? AND turn <> ? AND kind IN ('model.requested', 'model.responded')
		AND json_extract(data, '$.exchange') = ? LIMIT 1)`, session, turn, exchange).Scan(&n)
	if err != nil {
		return false, fmt.Errorf("store: read a call: %w", err)
	}
	return n > 0, nil
}

// exchangeElsewhereSQL is ExchangeElsewhere's read, of the call's one claim.
const exchangeElsewhereSQL = `SELECT COUNT(*) FROM call_turns WHERE exchange = ? AND NOT (session = ? AND turn = ?)`

// ExchangeElsewhere says a model call event of a turn other than turn of
// session carries exchange, in any session: the call is that turn's. A
// runner's record of a turn on its tool's own login may name only its own
// turn's calls (jobs.record), so a reply it sends is never kept under
// another turn's call.
func (s *Store) ExchangeElsewhere(exchange, session, turn string) (bool, error) {
	var n int
	err := s.r.QueryRow(exchangeElsewhereSQL, exchange, session, turn).Scan(&n)
	if err != nil {
		return false, fmt.Errorf("store: read a call: %w", err)
	}
	return n > 0, nil
}

// CallSession is the session a stored call belongs to. found is false when no
// request body is stored for exchange.
func (s *Store) CallSession(exchange string) (session string, found bool, err error) {
	err = s.r.QueryRow(`SELECT session FROM calls WHERE exchange = ?`, exchange).Scan(&session)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("store: read a call: %w", err)
	}
	return session, true, nil
}

// Why CallPiece found nothing.
var (
	ErrNoCall  = errors.New("store: no request body is stored for this call")
	ErrNoPiece = errors.New("store: the call has no such piece")
	ErrNoReply = errors.New("store: no reply is kept for this call")
)

// CallPiece reads one piece of a stored call, with its bytes: piece n of the
// request, or with reply the kept reply (n is then ignored). It returns
// ErrNoCall, ErrNoPiece or ErrNoReply when there is none, and count, the
// request's number of pieces, whenever the call is found.
func (s *Store) CallPiece(exchange string, n int, reply bool) (p Piece, count int, err error) {
	var list []byte
	err = s.r.QueryRow(`SELECT list FROM calls WHERE exchange = ?`, exchange).Scan(&list)
	if errors.Is(err, sql.ErrNoRows) {
		return p, 0, ErrNoCall
	}
	if err != nil {
		return p, 0, fmt.Errorf("store: read a call: %w", err)
	}
	if reply {
		n = -1 // the count alone
	}
	ref, count, ok, err := newLists(s.r).piece(list, n)
	if err != nil {
		return p, count, err
	}
	switch {
	case reply:
		var h string
		err := s.r.QueryRow(`SELECT hash FROM replies WHERE exchange = ?`, exchange).Scan(&h)
		if errors.Is(err, sql.ErrNoRows) {
			return p, count, ErrNoReply
		}
		if err != nil {
			return p, count, fmt.Errorf("store: read a reply: %w", err)
		}
		ref = pieceRef{Hash: h, Kind: body.Message, Label: "assistant"}
	case !ok:
		return p, count, ErrNoPiece
	}
	b, err := pieceBytes(s.r, ref.Hash)
	if err != nil {
		return p, count, fmt.Errorf("store: read a piece: %w", err)
	}
	if b == nil {
		b = []byte{}
	}
	return Piece{Kind: ref.Kind, Label: ref.Label, Hash: ref.Hash, Size: len(b),
		ApproxTokens: body.ApproxTokens(len(b)), JSON: b}, count, nil
}
