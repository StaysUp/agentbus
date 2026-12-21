package store

// Mail is projected from mail.sent events on the record rather than stored in
// a separate table. A message is an event (appended via AppendMail), an inbox
// is a query over the mail_to index, and the only additional state is each
// mailbox's ack cursor in mail_cursors (alongside consumer_cursors in this
// database so capacity checks and appends share a single SQLite transaction).
//
// A mailbox is identified by addressee: a participant ID (pax_ + 16 hex
// chars) or a session reference. "Unread" means seq > cursor—there are no
// per-message read flags, and multiple readers of a session share one cursor.
//
// Admission is atomic under the store's write lock: it checks sender-scoped
// idempotency, enforces the recipient's unread message/byte caps and body size
// limit, and appends the event. A full mailbox returns ErrMailFull without
// recording anything.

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

// mailKeyHash hashes an idempotency key with SHA-256 before storing or
// querying it. Redaction replaces known credentials in stored events; if a
// caller used a credential-shaped string as its idempotency key, storing the
// raw value would be redacted and break retries, whereas a 64-hex digest is
// left intact by redaction.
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
		gotID, gotSeq, gotHash, found, kerr := mailByKeyIn(tx, e.Mail.From, e.IdempotencyKey)
		if kerr != nil || found {
			_ = tx.Rollback()
			return gotID, gotSeq, gotHash, false, kerr
		}
		e.IdempotencyKey = mailKeyHash(e.IdempotencyKey)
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

// MailByKey is the message the sender from sent under key: its id, its seq
// and its request_hash, with found false when it sent none under that key. It
// is the check AppendMail makes first, for a caller that needs the answer
// before any other check of a send.
func (s *Store) MailByKey(from, key string) (id string, seq int64, requestHash string, found bool, err error) {
	return mailByKeyIn(s.r, from, key)
}

// mailByKeyIn is the first message the sender from sent under key (the
// sender's own, not yet hashed), read through x. An error is the read's alone.
func mailByKeyIn(x execer, from, key string) (id string, seq int64, requestHash string, found bool, err error) {
	var gotID, gotHash sql.NullString
	err = x.QueryRow(`SELECT seq, json_extract(data, '$.id'), json_extract(data, '$.request_hash')
		FROM events WHERE kind = ? AND json_extract(data, '$.mail.from') = ? AND json_extract(data, '$.idempotency_key') = ? ORDER BY seq LIMIT 1`,
		string(event.MailSent), from, mailKeyHash(key)).Scan(&seq, &gotID, &gotHash)
	switch {
	case err == nil:
		return gotID.String, seq, gotHash.String, true, nil
	case errors.Is(err, sql.ErrNoRows):
		return "", 0, "", false, nil
	}
	return "", 0, "", false, fmt.Errorf("store: send mail by key: %w", err)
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

// SetMailCursor validates and advances to's ack cursor up to seq in a single
// transaction, returning the resulting stored cursor.
//
// Returns ErrMailCursorTooNew if seq exceeds the highest message seq in the
// mailbox. Advances are monotonic (MAX), so stale or replayed acks are
// idempotent no-ops that return the current cursor. Returns ErrMailStoreMismatch
// if the stored cursor belongs to a different store ID; stale acks never
// overwrite the store ID.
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

// MailInbox returns unread mail for to with seq > after, ordered oldest first,
// bounded by both limit messages and maxBytes of serialized size. Reading does
// not advance the cursor. The returned cursor is the seq of the last message
// included (or after if empty), so batches truncated by maxBytes do not skip
// unread messages.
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

// mailSize returns the estimated JSON response size of a message for read
// budgeting, using the JSON-escaped body length plus a fixed per-message
// overhead for metadata fields.
func mailSize(m *event.Mail) int64 {
	body, _ := json.Marshal(m.Body)
	return int64(len(body)) + 256 + int64(len(m.To)) + int64(len(m.From)) + int64(len(m.FromName)) + int64(len(m.InReplyTo))
}
