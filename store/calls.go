package store

// Model calls' request bodies, split into pieces. Each piece is kept once in
// pieces, under the SHA-256 of its bytes; a call keeps its other top-level
// fields and the ordered list of its pieces' hashes. A session sends the same
// system prompt and tools on every call, and each call repeats the
// conversation so far, so most of a call's pieces are already stored.
//
// Only bodies are kept, never headers. A reply is kept as the message the
// adapter rebuilt from it (body.Reply), as one piece, under the call's
// exchange in replies: a turn's last reply comes back in no later request of
// that turn, and replaying the turn needs it exactly.

import (
	"crypto/sha256"
	"database/sql"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/staysup/agentbus/body"
	"github.com/staysup/agentbus/redact"
)

const callsSchema = `
CREATE TABLE IF NOT EXISTS pieces (
	hash    TEXT    PRIMARY KEY,
	bytes   BLOB    NOT NULL,
	size    INTEGER NOT NULL,
	created INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS calls (
	exchange TEXT    PRIMARY KEY,
	session  TEXT    NOT NULL,
	vendor   TEXT    NOT NULL,
	time     INTEGER NOT NULL,
	size     INTEGER NOT NULL,
	top      TEXT    NOT NULL,
	pieces   TEXT    NOT NULL,
	top_pieces BLOB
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
-- once and not kept (2026-12-14: 1.8 GB of pieces were such copies).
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

// addTopPieces adds calls.top_pieces to a store from before it, once. A row
// from before keeps it NULL: its top is whole, and reads as it did.
const addTopPieces = `ALTER TABLE calls ADD COLUMN top_pieces BLOB`

// addTopPiecesColumn runs addTopPieces when calls lacks the column.
func addTopPiecesColumn(tx *sql.Tx) error {
	var n int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('calls') WHERE name = 'top_pieces'`).Scan(&n); err != nil {
		return err
	}
	if n > 0 {
		return nil
	}
	_, err := tx.Exec(addTopPieces)
	return err
}

// encodeTopPieces is calls.top_pieces: for each piece of the top
// (body.SplitTop), in order, its placeholder's offset in the skeleton as
// the gap from the previous one's (a uvarint), then its 32-byte SHA-256.
// Nil when the top has no pieces, so its row holds NULL.
func encodeTopPieces(ps []body.TopPiece) []byte {
	if len(ps) == 0 {
		return nil
	}
	out := make([]byte, 0, len(ps)*34)
	prev := 0
	for _, p := range ps {
		out = binary.AppendUvarint(out, uint64(p.At-prev))
		prev = p.At
		h := sha256.Sum256(p.JSON)
		out = append(out, h[:]...)
	}
	return out
}

// topRef is one piece of a call's top, read from calls.top_pieces.
type topRef struct {
	at   int
	hash string
}

// errTopPieces means a row's top_pieces is not what encodeTopPieces writes.
var errTopPieces = errors.New("store: a call's top pieces are not readable")

func decodeTopPieces(b []byte) ([]topRef, error) {
	var out []topRef
	at := 0
	for len(b) > 0 {
		gap, n := binary.Uvarint(b)
		if n <= 0 || gap > uint64(1<<40) || len(b) < n+sha256.Size {
			return nil, errTopPieces
		}
		at += int(gap)
		out = append(out, topRef{at: at, hash: hex.EncodeToString(b[n : n+sha256.Size])})
		b = b[n+sha256.Size:]
	}
	return out, nil
}

// pieceRef is one entry of a call's piece list.
type pieceRef struct {
	Hash  string `json:"h"`
	Kind  string `json:"k"`
	Label string `json:"l,omitempty"`
}

// KeepCall stores a call's top-level fields and piece list, and each piece
// not stored yet. A second call with the same exchange is ignored.
//
// Every credential this process handled is hidden in what is kept, as in
// events (redact.Known): in every string of the pieces and the top fields,
// keys included, and in each piece's label. A request carries the
// conversation, whose tool output can quote one. A piece is named by its
// bytes as kept.
//
// The top's large values are kept as pieces too (body.SplitTop): the row
// holds its skeleton in top and the pieces' offsets and hashes in
// top_pieces, and CallContext joins them back.
func (s *Store) KeepCall(c body.Call) error {
	c.Pieces = append([]body.Piece(nil), c.Pieces...)
	for i := range c.Pieces {
		c.Pieces[i].JSON, _ = redact.Known.HideJSON(c.Pieces[i].JSON, nil)
		c.Pieces[i].Label = redact.Known.Hide(c.Pieces[i].Label)
	}
	c.Top, _ = redact.Known.HideJSON(c.Top, nil)
	skeleton, tops := body.SplitTop(c.Top)
	refs := make([]pieceRef, len(c.Pieces))
	for i, p := range c.Pieces {
		refs[i] = pieceRef{Hash: p.Hash(), Kind: p.Kind, Label: p.Label}
	}
	list, err := json.Marshal(refs)
	if err != nil {
		return fmt.Errorf("store: encode a call's pieces: %w", err)
	}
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
	ins, err := tx.Prepare(`INSERT INTO pieces(hash, bytes, size, created) VALUES(?, ?, ?, ?)
		ON CONFLICT(hash) DO NOTHING`)
	if err != nil {
		return fmt.Errorf("store: write a call: %w", err)
	}
	defer ins.Close()
	now := c.Time.UnixNano()
	for i, p := range c.Pieces {
		if _, err := ins.Exec(refs[i].Hash, []byte(p.JSON), len(p.JSON), now); err != nil {
			return fmt.Errorf("store: write a piece: %w", err)
		}
	}
	for _, p := range tops {
		if _, err := ins.Exec(p.Hash(), p.JSON, len(p.JSON), now); err != nil {
			return fmt.Errorf("store: write a piece: %w", err)
		}
	}
	// A sweep running now keeps every piece this call names.
	for _, r := range refs {
		s.noteNamed(r.Hash)
	}
	for _, p := range tops {
		s.noteNamed(p.Hash())
	}
	if _, err := tx.Exec(`INSERT INTO calls(exchange, session, vendor, time, size, top, pieces, top_pieces)
		VALUES(?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT(exchange) DO NOTHING`,
		c.Exchange, c.Session, c.Vendor, now, c.Size, string(skeleton), string(list), encodeTopPieces(tops)); err != nil {
		return fmt.Errorf("store: write a call: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("store: write a call: %w", err)
	}
	s.wakeIndex()
	return nil
}

// KeepReply stores a call's rebuilt reply: the message as one piece, and the
// row naming it. A second reply for the same exchange is ignored.
//
// Every credential this process handled is hidden in it and its stop word, as
// in KeepCall.
func (s *Store) KeepReply(r body.Reply) error {
	if r.Unbuilt() {
		// One form of the marker: every reader matches its hash
		// (body.UnbuiltHash), and a null with white space around it would
		// hash apart.
		r.Message = body.Unbuilt
	}
	r.Message, _ = redact.Known.HideJSON(r.Message, nil)
	r.Stop = redact.Known.Hide(r.Stop)
	p := body.Piece{Kind: body.Message, Label: "assistant", JSON: r.Message}
	h := p.Hash()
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
	if _, err := tx.Exec(`INSERT INTO pieces(hash, bytes, size, created) VALUES(?, ?, ?, ?)
		ON CONFLICT(hash) DO NOTHING`, h, []byte(r.Message), len(r.Message), now); err != nil {
		return fmt.Errorf("store: write a piece: %w", err)
	}
	s.noteNamed(h)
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
	err = s.r.QueryRow(`WITH k(h) AS (SELECT COALESCE((SELECT kept FROM piece_aliases WHERE sent = ?), ?))
		SELECT bytes FROM pieces WHERE hash = (SELECT h FROM k)
		UNION ALL SELECT bytes FROM sent_pieces WHERE hash = (SELECT h FROM k) LIMIT 1`, hash, hash).Scan(&b)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("store: read a piece: %w", err)
	}
	return b, true, nil
}

// Reply reads a call's kept reply. found is false when none is kept. A
// reply the gateway could not rebuild is found, as body.Unbuilt.
func (s *Store) Reply(exchange string) (r body.Reply, found bool, err error) {
	var h string
	var t int64
	err = s.r.QueryRow(`SELECT hash, status, stop, time FROM replies WHERE exchange = ?`, exchange).
		Scan(&h, &r.Status, &r.Stop, &t)
	if errors.Is(err, sql.ErrNoRows) {
		return r, false, nil
	}
	if err != nil {
		return r, false, fmt.Errorf("store: read a reply: %w", err)
	}
	var b []byte
	if err := s.r.QueryRow(`SELECT bytes FROM pieces WHERE hash = ?`, h).Scan(&b); err != nil {
		return r, false, fmt.Errorf("store: read a piece: %w", err)
	}
	r.Exchange, r.Time, r.Message = exchange, time.Unix(0, t).UTC(), json.RawMessage(b)
	return r, true, nil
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
func (s *Store) CallContext(exchange string, full bool) (c CallContext, found bool, err error) {
	var t int64
	var top, list string
	var topPieces []byte
	err = s.r.QueryRow(`SELECT session, vendor, time, size, top, pieces, top_pieces FROM calls WHERE exchange = ?`, exchange).
		Scan(&c.Session, &c.Vendor, &t, &c.Size, &top, &list, &topPieces)
	if errors.Is(err, sql.ErrNoRows) {
		return c, false, nil
	}
	if err != nil {
		return c, false, fmt.Errorf("store: read a call: %w", err)
	}
	var refs []pieceRef
	if err := json.Unmarshal([]byte(list), &refs); err != nil {
		return c, false, fmt.Errorf("store: read a call's pieces: %w", err)
	}
	c.Exchange, c.Time = exchange, time.Unix(0, t).UTC()
	if c.Request, err = s.joinTop([]byte(top), topPieces); err != nil {
		return c, false, err
	}
	q := `SELECT size, NULL FROM pieces WHERE hash = ?`
	if full {
		q = `SELECT size, bytes FROM pieces WHERE hash = ?`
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
			if err := s.r.QueryRow(q, r.Hash).Scan(&g.size, &g.data); err != nil {
				return c, false, fmt.Errorf("store: read a piece: %w", err)
			}
			seen[r.Hash] = g
		}
		c.Pieces[i] = Piece{Kind: r.Kind, Label: r.Label, Hash: r.Hash, Size: g.size,
			ApproxTokens: body.ApproxTokens(g.size), JSON: g.data}
	}
	rep, ok, err := s.Reply(exchange)
	if err != nil {
		return c, false, err
	}
	// An Unbuilt reply is no message: the call shows none, as for a reply
	// the gateway never kept.
	if ok && !rep.Unbuilt() {
		p := Piece{Kind: body.Message, Label: "assistant", Hash: body.Piece{JSON: rep.Message}.Hash(),
			Size: len(rep.Message), ApproxTokens: body.ApproxTokens(len(rep.Message))}
		if full {
			p.JSON = rep.Message
		}
		c.Reply, c.StopReason = &p, rep.Stop
	}
	return c, true, nil
}

// joinTop is a call's whole top: its skeleton with the pieces top_pieces
// names put back. A row from before top_pieces, or whose top had no large
// value, holds NULL there, and its top is whole already.
func (s *Store) joinTop(skeleton, topPieces []byte) (json.RawMessage, error) {
	if len(topPieces) == 0 {
		return json.RawMessage(skeleton), nil
	}
	refs, err := decodeTopPieces(topPieces)
	if err != nil {
		return nil, err
	}
	at := make([]int, len(refs))
	got := make([][]byte, len(refs))
	seen := map[string][]byte{}
	for i, r := range refs {
		b, ok := seen[r.hash]
		if !ok {
			if err := s.r.QueryRow(`SELECT bytes FROM pieces WHERE hash = ?`, r.hash).Scan(&b); err != nil {
				return nil, fmt.Errorf("store: read a piece: %w", err)
			}
			seen[r.hash] = b
		}
		at[i], got[i] = r.at, b
	}
	top, err := body.JoinTop(skeleton, at, got)
	if err != nil {
		return nil, fmt.Errorf("store: read a call's top: %w", err)
	}
	return top, nil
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
	var list string
	err = s.r.QueryRow(`SELECT pieces FROM calls WHERE exchange = ?`, exchange).Scan(&list)
	if errors.Is(err, sql.ErrNoRows) {
		return p, 0, ErrNoCall
	}
	if err != nil {
		return p, 0, fmt.Errorf("store: read a call: %w", err)
	}
	var refs []pieceRef
	if err := json.Unmarshal([]byte(list), &refs); err != nil {
		return p, 0, fmt.Errorf("store: read a call's pieces: %w", err)
	}
	count = len(refs)
	var ref pieceRef
	switch {
	case reply:
		var h string
		err := s.r.QueryRow(`SELECT hash FROM replies WHERE exchange = ?`, exchange).Scan(&h)
		if errors.Is(err, sql.ErrNoRows) || (err == nil && h == body.UnbuiltHash) {
			return p, count, ErrNoReply
		}
		if err != nil {
			return p, count, fmt.Errorf("store: read a reply: %w", err)
		}
		ref = pieceRef{Hash: h, Kind: body.Message, Label: "assistant"}
	case n < 0 || n >= len(refs):
		return p, count, ErrNoPiece
	default:
		ref = refs[n]
	}
	var b []byte
	if err := s.r.QueryRow(`SELECT bytes FROM pieces WHERE hash = ?`, ref.Hash).Scan(&b); err != nil {
		return p, count, fmt.Errorf("store: read a piece: %w", err)
	}
	if b == nil {
		b = []byte{}
	}
	return Piece{Kind: ref.Kind, Label: ref.Label, Hash: ref.Hash, Size: len(b),
		ApproxTokens: body.ApproxTokens(len(b)), JSON: b}, count, nil
}
