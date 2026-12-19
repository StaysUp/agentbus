package store

// Mail: mail.sent events are the mail. There is no mail table: a message
// is the event (api/mail.go appends it through AppendMail), an inbox is a
// query over the mail_to index, and the only new state is a mailbox's
// cursor -- how far its reader has acked -- in mail_cursors, beside
// consumer_cursors, in this database: there is no cross-database
// transaction, so a cursor lives where the capacity check that reads it
// runs.
//
// A mailbox is an addressee: a participant's id (pax_ and 16 hex digits) or
// a session reference. Unread is what the mailbox holds past its cursor:
// "unread" is the cursor's word, never a flag on the message, so a message
// is never copied or marked, and two readers of one session share the one
// cursor (a session has one inbox).
//
// Admission is one transaction under the store's lock: the sender's
// idempotency check (its key is its own, so two senders may use one key
// without meeting), the recipient's capacity (MaxMailUnread messages and
// MaxMailBytes bytes unread, counted past the cursor, so reading and acking
// makes room again), the body bound (MaxMailBody), and the append. A full
// mailbox refuses with ErrMailFull and records nothing.

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/staysup/agentbus/event"
)

const mailSchema = `
-- A mailbox's cursor (mail.go): how far its reader has acked, against the
-- store the ack came to. Monotonic (MAX), as consumer_cursors is. The
-- addressee is a participant's id or a session reference; one mailbox per
-- addressee, shared by every reader of it.
CREATE TABLE IF NOT EXISTS mail_cursors (
	participant TEXT PRIMARY KEY,
	store       TEXT    NOT NULL,
	seq         INTEGER NOT NULL,
	updated     INTEGER NOT NULL
);
`

const (
	// MaxMailBody bounds one message's body, in bytes (send_mail, the API).
	MaxMailBody = 64 << 10
)

var (
	// ErrMailFull: the addressee's mailbox holds its unread bound (the count
	// or the bytes), so the message would not be admitted.
	ErrMailFull = errors.New("store: the mailbox is full; read and ack its mail first")
	// ErrMailBody: a message's body is past MaxMailBody.
	ErrMailBody = errors.New("store: a mail body is over 65536 bytes")
	// ErrMailStoreMismatch: the mailbox's cursor is against another store
	// file, so its seq means nothing here (wrapped, with the store ids, in
	// the error's own text; errors.Is finds it).
	ErrMailStoreMismatch = errors.New("store: mail cursor against another store")
	// ErrMailCursorTooNew: an ack is past the newest message the mailbox
	// holds.
	ErrMailCursorTooNew = errors.New("store: ack past the newest mail")
)

// mailKeyHash is an idempotency key as the record keeps and looks it up:
// SHA-256, hex. The record's redaction hides credentials it knows by value,
// and a sender may use a credential it handled as its dedup key; hidden in
// the stored event, the raw key would never match its own retry. The hash
// passes redaction whole (a bare 64-hex run reads as a digest and is left
// alone, redact package doc), so dedup survives the record.
func mailKeyHash(key string) string {
	sum := sha256.Sum256([]byte(key))
	return hex.EncodeToString(sum[:])
}

// AppendMail appends e (a mail.sent, with e.Mail set) as one transaction:
// e's idempotency key checked against the sender's own sent mail (a key
// already sent from that sender returns the message it first sent -- its id,
// its seq and its request_hash -- and appends nothing), then the addressee's
// capacity checked past its cursor, then the event written. capCount and
// capBytes are the addressee's unread bounds; a message past either is
// refused with ErrMailFull and recorded nowhere.
//
// The check and the write are one step under the store's lock, so two
// senders at once cannot both pass a capacity check that only one room is
// left for. With an empty key it is a capacity-checked append.
func (s *Store) AppendMail(e event.Event, capCount int64, capBytes int64) (id string, seq int64, existingHash string, stored bool, err error) {
	if e.Mail == nil || e.Kind != event.MailSent {
		return "", 0, "", false, errors.New("store: a mail event carries its addressing")
	}
	if e.Mail.To == "" {
		return "", 0, "", false, errors.New("store: a mailbox needs an addressee")
	}
	bodyBytes := int64(len(e.Mail.Body))
	if bodyBytes > MaxMailBody {
		return "", 0, "", false, ErrMailBody
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return "", 0, "", false, ErrClosed
	}
	tx, terr := s.w.Begin()
	if terr != nil {
		return "", 0, "", false, fmt.Errorf("store: write %s: %w", e.Kind, terr)
	}
	if e.IdempotencyKey != "" {
		e.IdempotencyKey = mailKeyHash(e.IdempotencyKey)
		var gotSeq int64
		var gotID, gotHash sql.NullString
		err = tx.QueryRow(`SELECT seq, json_extract(data, '$.id'), json_extract(data, '$.request_hash')
			FROM events WHERE kind = ? AND json_extract(data, '$.mail.from') = ? AND json_extract(data, '$.idempotency_key') = ? ORDER BY seq LIMIT 1`,
			string(event.MailSent), e.Mail.From, e.IdempotencyKey).Scan(&gotSeq, &gotID, &gotHash)
		switch {
		case err == nil:
			_ = tx.Rollback()
			return gotID.String, gotSeq, gotHash.String, false, nil
		case errors.Is(err, sql.ErrNoRows):
		default:
			_ = tx.Rollback()
			return "", 0, "", false, fmt.Errorf("store: send mail by key: %w", err)
		}
	}
	unread, unreadBytes, err := s.mailUnread(tx, e.Mail.To)
	if err != nil {
		_ = tx.Rollback()
		return "", 0, "", false, err
	}
	if unread+1 > capCount || unreadBytes+bodyBytes > capBytes {
		_ = tx.Rollback()
		return "", 0, "", false, ErrMailFull
	}
	last := s.last
	out, stored, err := s.appendIn(tx, e)
	if err == nil {
		err = tx.Commit()
	}
	if err != nil {
		_ = tx.Rollback()
		s.last = last
		return "", 0, "", false, err
	}
	s.notify()
	return out.ID, out.Seq, "", true, nil
}

// mailUnread counts the mail addressed to to past its cursor: how many
// messages, and how many bytes their bodies hold. Runs inside the appending
// transaction, so the count and the write see one record.
func (s *Store) mailUnread(x execer, to string) (count, bytes int64, err error) {
	cursor, err := s.mailCursorIn(x, to)
	if err != nil {
		return 0, 0, err
	}
	var held sql.NullInt64
	err = x.QueryRow(`SELECT count(*), coalesce(sum(length(CAST(json_extract(data, '$.mail.body') AS BLOB))), 0)
		FROM events WHERE kind = ? AND json_extract(data, '$.mail.to') = ? AND seq > ?`,
		string(event.MailSent), to, cursor).Scan(&count, &held)
	if err != nil {
		return 0, 0, fmt.Errorf("store: read mailbox: %w", err)
	}
	return count, held.Int64, nil
}

// MailCursor is to's cursor: the last seq its reader acked, 0 when it never
// has. A cursor stored against another store file is an error wrapping
// ErrMailStoreMismatch: a seq from one file means nothing in another.
func (s *Store) MailCursor(to string) (int64, error) {
	if to == "" {
		return 0, errors.New("store: a mailbox needs an addressee")
	}
	return s.mailCursorIn(s.r, to)
}

func (s *Store) mailCursorIn(x execer, to string) (int64, error) {
	var seq int64
	var storeID string
	err := x.QueryRow(`SELECT seq, store FROM mail_cursors WHERE participant = ?`, to).Scan(&seq, &storeID)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("store: read mail cursor: %w", err)
	}
	if storeID != s.id {
		return 0, fmt.Errorf("store: mail cursor for %q is against store %s, not this store %s: %w", to, storeID, s.id, ErrMailStoreMismatch)
	}
	return seq, nil
}

// SetMailCursor acks to's mail up to seq: validate and advance, as one
// transaction under the store's lock, and answer the cursor stored after
// the ack. An ack past the newest message the mailbox holds is refused
// with ErrMailCursorTooNew: a cursor never walks past the newest message
// the mailbox holds. The move is forward only
// (MAX), as consumer cursors are, so a replay or a reordered ack cannot
// lose ground, and a repeated or stale ack moves nothing -- but it answers
// the stored cursor either way, the idempotent end of a read. A cursor
// stored against another store file is ErrMailStoreMismatch: a seq from
// one file means nothing in another, and an ack never adopts it. The stored
// row keeps the store id it was made against while its seq does not
// advance, so a stale ack cannot re-attribute a cursor to the store that
// acked it.
func (s *Store) SetMailCursor(to string, seq int64) (int64, error) {
	if to == "" {
		return 0, errors.New("store: a mailbox needs an addressee")
	}
	if seq < 0 {
		return 0, errors.New("store: a cursor is 0 or more")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return 0, ErrClosed
	}
	tx, terr := s.w.Begin()
	if terr != nil {
		return 0, fmt.Errorf("store: write %s: %w", event.MailSent, terr)
	}
	var curSeq int64
	var storeID string
	err := tx.QueryRow(`SELECT seq, store FROM mail_cursors WHERE participant = ?`, to).Scan(&curSeq, &storeID)
	switch {
	case err == nil:
		if storeID != s.id {
			_ = tx.Rollback()
			return 0, fmt.Errorf("store: mail cursor for %q is against store %s, not this store %s: %w", to, storeID, s.id, ErrMailStoreMismatch)
		}
	case errors.Is(err, sql.ErrNoRows):
	default:
		_ = tx.Rollback()
		return 0, fmt.Errorf("store: read mail cursor: %w", err)
	}
	var top sql.NullInt64
	err = tx.QueryRow(`SELECT max(seq) FROM events WHERE kind = ? AND json_extract(data, '$.mail.to') = ?`,
		string(event.MailSent), to).Scan(&top)
	if err != nil {
		_ = tx.Rollback()
		return 0, fmt.Errorf("store: read mailbox: %w", err)
	}
	if seq > top.Int64 {
		_ = tx.Rollback()
		return 0, ErrMailCursorTooNew
	}
	_, err = tx.Exec(`INSERT INTO mail_cursors(participant, store, seq, updated) VALUES(?,?,?,?)
		ON CONFLICT(participant) DO UPDATE SET seq = MAX(mail_cursors.seq, excluded.seq),
			store = CASE WHEN excluded.seq > mail_cursors.seq THEN excluded.store ELSE mail_cursors.store END,
			updated = excluded.updated`,
		to, s.id, seq, time.Now().UnixNano())
	if err != nil {
		_ = tx.Rollback()
		return 0, fmt.Errorf("store: ack mail: %w", err)
	}
	if err := tx.QueryRow(`SELECT seq FROM mail_cursors WHERE participant = ?`, to).Scan(&curSeq); err != nil {
		_ = tx.Rollback()
		return 0, fmt.Errorf("store: ack mail: %w", err)
	}
	if err := tx.Commit(); err != nil {
		_ = tx.Rollback()
		return 0, fmt.Errorf("store: ack mail: %w", err)
	}
	return curSeq, nil
}

// MailMessage is one mail as a reader gets it: the event's own fields,
// folded. Time is when it was sent.
type MailMessage struct {
	ID        string    `json:"id"`
	Seq       int64     `json:"seq"`
	From      string    `json:"from"`
	FromName  string    `json:"from_name,omitempty"`
	To        string    `json:"to"`
	Body      string    `json:"body"`
	InReplyTo string    `json:"in_reply_to,omitempty"`
	Time      time.Time `json:"time"`
}

// MailInbox is to's unread mail after the cursor, oldest first, at most
// limit messages and at most maxBytes of their serialized bytes (every
// message counted with its own overhead, so the sum the reader serves is
// bounded too). Reading moves nothing: the cursor is the reader's ack
// (SetMailCursor). The cursor returned is the last message's seq the batch
// reached -- after the budget cut it is the last message served, not the
// last held -- or after, when the batch is empty, so an ack of it never
// walks past the last message the batch served.
func (s *Store) MailInbox(to string, after int64, limit, maxBytes int) (msgs []MailMessage, cursor int64, err error) {
	if to == "" {
		return nil, 0, errors.New("store: a mailbox needs an addressee")
	}
	rows, err := s.r.Query(`SELECT seq, data, time FROM events WHERE kind = ? AND json_extract(data, '$.mail.to') = ? AND seq > ?
		ORDER BY seq LIMIT ?`, string(event.MailSent), to, after, limit)
	if err != nil {
		return nil, 0, fmt.Errorf("store: read mailbox: %w", err)
	}
	defer rows.Close()
	cursor = after
	var held int64
	for rows.Next() {
		var seq, when int64
		var data string
		if err := rows.Scan(&seq, &data, &when); err != nil {
			return nil, 0, fmt.Errorf("store: read mailbox: %w", err)
		}
		var e event.Event
		if err := json.Unmarshal([]byte(data), &e); err != nil {
			return nil, 0, fmt.Errorf("store: read mailbox: %w", err)
		}
		if e.Mail == nil {
			continue
		}
		size := mailSize(e.Mail)
		if len(msgs) > 0 && held+size > int64(maxBytes) {
			break
		}
		msgs = append(msgs, MailMessage{
			ID: e.ID, Seq: seq,
			From: e.Mail.From, FromName: e.Mail.FromName, To: e.Mail.To,
			Body: e.Mail.Body, InReplyTo: e.Mail.InReplyTo,
			Time: time.Unix(0, when).UTC(),
		})
		held += size
		cursor = seq
	}
	if err := rows.Err(); err != nil {
		return nil, 0, fmt.Errorf("store: read mailbox: %w", err)
	}
	return msgs, cursor, nil
}

// mailSize is the bytes one message counts at against a read budget: its
// body as JSON serializes it -- counted escaped, so a body full of quotes
// and control characters cannot slip a larger answer past the budget --
// plus a fixed overhead for its other fields, so the cut bounds what a
// reader is handed, not only what the bodies hold.
func mailSize(m *event.Mail) int64 {
	body, _ := json.Marshal(m.Body)
	return int64(len(body)) + 256 + int64(len(m.From)) + int64(len(m.FromName)) + int64(len(m.InReplyTo))
}
