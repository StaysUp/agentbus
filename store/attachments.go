package store

// Attachment metadata: each uploaded image gets an id (att_ and 16 hex digits)
// mapped to its blob's SHA-256, verified media type, sanitized filename and
// byte size. The image bytes themselves live in the control plane's blob store
// (package blobs); attachment_sessions records which sessions hold each
// attachment so a turn token reads only attachments of sessions in its reach.

import (
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/staysup/agentbus/event"
)

const attachmentsSchema = `
CREATE TABLE IF NOT EXISTS attachments (
	id         TEXT    PRIMARY KEY,
	sha256     TEXT    NOT NULL,
	media_type TEXT    NOT NULL,
	name       TEXT    NOT NULL,
	size       INTEGER NOT NULL,
	created    INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS attachments_sha256 ON attachments(sha256);
CREATE TABLE IF NOT EXISTS attachment_sessions (
	attachment TEXT NOT NULL,
	session    TEXT NOT NULL,
	PRIMARY KEY (attachment, session)
);
`

// ErrAttachmentNotFound means no stored attachment has that id.
var ErrAttachmentNotFound = errors.New("store: no attachment of that id")

// bindsAttachments says e records turn attachments in a session.
func bindsAttachments(e event.Event) bool {
	return e.Kind == event.TurnStarted && e.Session != "" && len(e.Attachments) > 0
}

// SaveAttachment records an uploaded attachment's metadata. When session is
// non-empty (an upload made by a turn token), it binds the attachment to that
// session in the same transaction.
func (s *Store) SaveAttachment(a event.Attachment, session string, now time.Time) error {
	if a.ID == "" || a.SHA256 == "" || a.MediaType == "" || a.Size <= 0 {
		return errors.New("store: attachment requires id, sha256, media_type and positive size")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return ErrClosed
	}
	tx, err := s.w.Begin()
	if err != nil {
		return fmt.Errorf("store: save attachment: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.Exec(`INSERT INTO attachments(id, sha256, media_type, name, size, created) VALUES(?, ?, ?, ?, ?, ?)`,
		a.ID, a.SHA256, a.MediaType, a.Name, a.Size, now.UTC().UnixNano()); err != nil {
		return fmt.Errorf("store: save attachment: %w", err)
	}
	if session != "" {
		if _, err := tx.Exec(`INSERT INTO attachment_sessions(attachment, session) VALUES(?, ?) ON CONFLICT(attachment, session) DO NOTHING`,
			a.ID, session); err != nil {
			return fmt.Errorf("store: bind attachment: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("store: save attachment: %w", err)
	}
	return nil
}

// BindAttachments associates each attachment id with session so turns in that
// session's authority can read them even while a turn is still queued.
func (s *Store) BindAttachments(ids []string, session string) error {
	if len(ids) == 0 || session == "" {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return ErrClosed
	}
	tx, err := s.w.Begin()
	if err != nil {
		return fmt.Errorf("store: bind attachments: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	for _, id := range ids {
		if id == "" {
			continue
		}
		if _, err := tx.Exec(`INSERT INTO attachment_sessions(attachment, session) VALUES(?, ?) ON CONFLICT(attachment, session) DO NOTHING`,
			id, session); err != nil {
			return fmt.Errorf("store: bind attachments: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("store: bind attachments: %w", err)
	}
	return nil
}

// Attachment reads one stored attachment by id.
func (s *Store) Attachment(id string) (event.Attachment, bool, error) {
	if id == "" {
		return event.Attachment{}, false, nil
	}
	var a event.Attachment
	err := s.r.QueryRow(`SELECT id, sha256, media_type, name, size FROM attachments WHERE id = ?`, id).
		Scan(&a.ID, &a.SHA256, &a.MediaType, &a.Name, &a.Size)
	if errors.Is(err, sql.ErrNoRows) {
		return event.Attachment{}, false, nil
	}
	if err != nil {
		return event.Attachment{}, false, fmt.Errorf("store: read attachment: %w", err)
	}
	return a, true, nil
}

// Attachments reads every id in order. It fails with ErrAttachmentNotFound if
// any id is missing.
func (s *Store) Attachments(ids []string) ([]event.Attachment, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	out := make([]event.Attachment, 0, len(ids))
	for _, id := range ids {
		a, ok, err := s.Attachment(id)
		if err != nil {
			return nil, err
		}
		if !ok {
			return nil, ErrAttachmentNotFound
		}
		out = append(out, a)
	}
	return out, nil
}

// AttachmentSessions returns the sessions associated with attachment id.
func (s *Store) AttachmentSessions(id string) ([]string, error) {
	if id == "" {
		return nil, nil
	}
	rows, err := s.r.Query(`SELECT session FROM attachment_sessions WHERE attachment = ? ORDER BY session`, id)
	if err != nil {
		return nil, fmt.Errorf("store: read attachment sessions: %w", err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var sess string
		if err := rows.Scan(&sess); err != nil {
			return nil, fmt.Errorf("store: read attachment sessions: %w", err)
		}
		out = append(out, sess)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: read attachment sessions: %w", err)
	}
	return out, nil
}

// AttachmentHashes returns every distinct blob SHA-256 referenced by stored
// attachments so blob sweeps keep them for conversation history.
func (s *Store) AttachmentHashes() ([]string, error) {
	rows, err := s.r.Query(`SELECT DISTINCT sha256 FROM attachments`)
	if err != nil {
		return nil, fmt.Errorf("store: read attachment hashes: %w", err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var h string
		if err := rows.Scan(&h); err != nil {
			return nil, fmt.Errorf("store: read attachment hashes: %w", err)
		}
		out = append(out, h)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: read attachment hashes: %w", err)
	}
	return out, nil
}
