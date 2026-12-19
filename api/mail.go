package api

// Mail: the record's own mailbox. A message is a mail.sent
// event on control's record, addressed in its data (event.Mail); there is no
// delivery daemon and no wake-up -- a session reads its mail on its next
// turn, a participant whenever it reads. A mailbox is an addressee's identity
// in the record: a participant's own id, a session's reference, or, for an
// API key, its key id (a mailbox no send names, so it reads empty).
//
// Admission, not delivery: send_mail answers once the message is durable,
// and the addressee's unread bounds (a count and a byte total past its
// cursor) are checked in the same store transaction as the append
// (store.AppendMail), so a send race cannot exceed them and a slow reader's
// own past never bricks its mailbox. Reading moves nothing: the cursor is
// the reader's own ack (POST /api/v0/mail/cursor), monotonic, and an ack
// past the newest message the mailbox holds is refused.
//
// The sender is the record's, never the request's: from and from_name are
// read from the caller's own grant (its participant row, its session, its
// key), so a message cannot name another sender. Addressing a session goes
// through the same machinery as every other session route: a participant
// only the sessions its scope authorizes, a turn token only its own
// session's branch (c.May with run.InSession, the tree rule), a key
// anywhere -- no side door around session visibility.

import (
	"errors"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/run"
	"github.com/staysup/agentbus/store"
)

// The mail bounds: one message's body, one read
// batch's response bytes, and one mailbox's unread mail (a count and a byte
// total). store.MaxMailBody bounds the body; the rest is decided here and
// handed to the store, which enforces them in the appending transaction.
// The read budget counts the batch's own serialized bytes: what the API
// answers, before an MCP transport encodes that answer as text.
const (
	mailUnreadCap    = 1000
	mailBytesCap     = 8 << 20
	mailReadBudget   = 1 << 20
	mailMaxLimit     = 100
	mailDefaultLimit = 50
)

// The shapes a mail field takes. A participant id is pax_ and 16 hex digits
// (queue/participants.go); a message id is the mail.sent event's id, em_
// and 16 hex digits (queue.NewID); a session reference is whatever
// queue.ValidSessionRef admits, and its existence is the record's to say
// (store.Known). The shapes decide the addressing: to with a participant
// id's shape is a participant and never falls through to a session.
var (
	participantIDShape = regexp.MustCompile(`^pax_[0-9a-f]{16}$`)
	mailIDShape        = regexp.MustCompile(`^em_[0-9a-f]{16}$`)
)

// Fixed wording, never a Go error's text.
const (
	badMailJSON      = "The body is not a JSON object with the fields this route reads."
	mailToShape      = "to is a participant's id (pax_ and 16 hex digits) or a session reference."
	mailBodyShape    = "body is required: 1 to 65536 bytes."
	badMailKey       = "idempotency_key needs 1 to 128 characters of A-Z, a-z, 0-9 and . _ : -"
	badReplyShape    = "in_reply_to is a message id (em_ and 16 hex digits)."
	noParticipant    = "no such participant"
	noSessionMsg     = "no such session"
	noMailMessage    = "no such message"
	invisibleReply   = "in_reply_to names a message the sender cannot see"
	participantScope = "a participant may address only the sessions its scope authorizes; the operator allows one with agentbus participant allow"
	mailFull         = "the addressee's mailbox is full; read and ack its mail first"
	badMailCursor    = "cursor is required: a whole number, 0 or more."
	cursorTooNew     = "a cursor past the newest message this mailbox holds is refused; acknowledge one it answered."
)

// MailRequest is send_mail's body.
type MailRequest struct {
	// To is the addressee: a participant's id (pax_ and 16 hex digits, from
	// GET /api/v0/participants) or a session reference. A session must exist
	// and be one the caller may address: a participant only one its scope
	// authorizes, a turn token only its own session's branch, a key anywhere.
	To string `json:"to" doc:"The addressee: a participant's id (pax_ and 16 hex digits) or a session reference. A session must exist and be one the caller may address."`
	// Body is the message, 1 to 65536 bytes.
	Body string `json:"body" doc:"The message: 1 to 65536 bytes."`
	// InReplyTo names a message the sender can see -- one it sent or one
	// addressed to it -- to correlate a reply. Checked at admission.
	InReplyTo string `json:"in_reply_to,omitempty" doc:"Optional. The id of a message the sender can see (one it sent or one addressed to it), to correlate a reply. Checked at admission: another message is 404 or 403."`
	// IdempotencyKey is the sender's own: a retry with the same key and the
	// same fields returns the message the key first sent. Another sender's
	// use of the same key is a different message (the key is scoped to the
	// sender, store/mail.go).
	IdempotencyKey string `json:"idempotency_key,omitempty" doc:"Optional, 1 to 128 characters of A-Z, a-z, 0-9 and . _ : -. The key is the sender's own: a retry with it returns the message it first sent; another sender's use of the same key is a different message."`
}

// MailReceipt is send_mail's answer: the durable admission, not a delivery.
type MailReceipt struct {
	// ID is the message's id (em_ and 16 hex digits), the mail.sent event's.
	ID string `json:"id" doc:"The message's id (em_ and 16 hex digits)."`
	// Seq is the seq the message was recorded at: the record's own order,
	// and the cursor space read_mail and set_mail_cursor use.
	Seq int64 `json:"seq" doc:"The seq it was recorded at, in the record's order."`
}

// MailMessage is one message as read_mail serves it.
type MailMessage struct {
	ID        string    `json:"id" doc:"The message's id (em_ and 16 hex digits)."`
	Seq       int64     `json:"seq" doc:"The seq it was recorded at."`
	From      string    `json:"from" doc:"Who sent it, from the record: a participant's id, a session's reference or an API key's id. Never taken from the message."`
	FromName  string    `json:"from_name,omitempty" doc:"The sender's name, when it has one: an external participant's. Absent for a session and an API key."`
	To        string    `json:"to" doc:"The addressee it was sent to."`
	Body      string    `json:"body" doc:"The message."`
	InReplyTo string    `json:"in_reply_to,omitempty" doc:"The message this replies to, when it was sent with one."`
	Time      time.Time `json:"time" doc:"When it was recorded."`
}

// MailBatch is read_mail's answer.
type MailBatch struct {
	// Messages is the batch, oldest first: at most limit of them, and at
	// most 1 MiB of their serialized bytes -- the batch as the API
	// serializes it, before an MCP transport encodes the answer as text --
	// and a budget cut ends the batch early.
	Messages []MailMessage `json:"messages" doc:"The batch, oldest first: at most limit messages and at most 1 MiB of their serialized bytes, before an MCP transport encodes the answer as text."`
	// Cursor is the seq of the last message served, or the cursor the batch
	// read from when the batch is empty. Acknowledge it with set_mail_cursor
	// once the mail is dealt with; a cut remainder stays readable at it.
	Cursor int64 `json:"cursor" doc:"The seq of the last message served, or the cursor the batch read from when it is empty. Acknowledge it with set_mail_cursor once the mail is dealt with."`
}

// MailCursorRequest is set_mail_cursor's body.
type MailCursorRequest struct {
	// Cursor is a seq at or below the newest message the mailbox holds:
	// what read_mail answered, or any earlier seq of the mailbox's own
	// mail. Acking moves the mailbox's cursor forward only: a lower one
	// answers the stored cursor and moves nothing, and one past the newest
	// message the mailbox holds is refused.
	Cursor int64 `json:"cursor" doc:"A seq at or below the newest message the mailbox holds. The ack moves the mailbox's cursor forward only: a lower one answers the stored cursor and moves nothing."`
}

// MailCursorReply is set_mail_cursor's answer: the stored cursor after the
// ack, which a stale one leaves where it was.
type MailCursorReply struct {
	Cursor int64 `json:"cursor" doc:"The mailbox's cursor after the ack: the ack when it moved forward, the stored cursor when it did not."`
}

// ParticipantPeer is one row of GET /api/v0/participants: a peer mail may
// be addressed to, as far as the caller's scope reaches.
type ParticipantPeer struct {
	// ID is what send_mail's to names: a participant's id, or, for kind
	// session, the session's reference.
	ID string `json:"id" doc:"What send_mail's to names: a participant's id, or, for kind session, the session's reference."`
	// Name is the participant's name; a session's is its reference until it
	// is named, and mail addresses a session by its reference either way.
	Name string `json:"name" doc:"The participant's name. A session's is its reference; mail addresses a session by its reference either way."`
	// Kind is external or session.
	Kind string `json:"kind" doc:"external or session."`
}

// ParticipantList is GET /api/v0/participants' answer.
type ParticipantList struct {
	// Participants is the roster, oldest first: every participant of the
	// team, then the sessions the caller may address.
	Participants []ParticipantPeer `json:"participants" doc:"The roster, oldest first: the team's participants, then the sessions the caller may address."`
}

// mailIdentity is who a request sends and reads as, from its grant alone:
// from names the sender in the record, mailbox is the addressee its own mail
// arrives at. A participant is its id and name; a turn token is its session
// (no name); a key is its key id -- a mailbox no send names, so it reads
// empty. The values come from the server's own state, never from the request.
type mailIdentity struct {
	from     string
	fromName string
	mailbox  string
}

func mailIdentityOf(c *caller) mailIdentity {
	switch {
	case c.ParticipantID != "":
		return mailIdentity{from: c.ParticipantID, fromName: c.ParticipantName, mailbox: c.ParticipantID}
	case c.Turn != "":
		return mailIdentity{from: c.Session, mailbox: c.Session}
	default:
		return mailIdentity{from: c.KeyID, mailbox: c.KeyID}
	}
}

// participantRoster is the team's participants not revoked, oldest first:
// empty when the service keeps no queue. A store that cannot be read is an
// error, never an apparently empty roster: a send against a roster that
// failed to read would refuse a real participant as unknown.
func (a *API) participantRoster() ([]queue.Participant, error) {
	if a.cfg.Participants == nil {
		return nil, nil
	}
	return a.cfg.Participants.Participants(queue.DefaultTeam)
}

// GET /api/v0/participants: the peers mail may be addressed to, as far as
// the caller's scope reaches. atList: the handler leaves out what scope
// refuses -- a participant's sessions are its scope rows, a turn token's list
// adds its own session, a key sees every participant and no session (it
// knows its sessions from the record already).
func (a *API) listParticipants(w http.ResponseWriter, r *http.Request) {
	if !noBody(w, r) {
		return
	}
	c := callerOf(r)
	roster, err := a.participantRoster()
	if err != nil {
		a.internal(w)
		return
	}
	out := ParticipantList{Participants: []ParticipantPeer{}}
	for _, p := range roster {
		out.Participants = append(out.Participants, ParticipantPeer{ID: p.ID, Name: p.Name, Kind: "external"})
	}
	switch {
	case c.ParticipantID != "":
		// A participant's sessions are exactly its scope rows: what the
		// operator allowed with agentbus participant allow.
		for _, p := range roster {
			if p.ID != c.ParticipantID {
				continue
			}
			for _, s := range p.Scope {
				out.Participants = append(out.Participants, ParticipantPeer{ID: s, Name: s, Kind: "session"})
			}
		}
	case c.Turn != "":
		// A turn token's own session is the mailbox it reads and the peer it
		// may address without leaving its branch. Its branch's other
		// sessions it knows from the record, and a send asks the tree rule
		// at its own door.
		if c.Session != "" {
			out.Participants = append(out.Participants, ParticipantPeer{ID: c.Session, Name: c.Session, Kind: "session"})
		}
	}
	writeJSON(w, http.StatusOK, out)
}

// POST /api/v0/mail: send one message. atBody: the handler finds the place
// in the body (the addressee) and asks the caller's grant about it, the same
// machinery every session route uses.
func (a *API) sendMail(w http.ResponseWriter, r *http.Request) {
	var req MailRequest
	if !decodeObject(r, &req) {
		writeError(w, http.StatusBadRequest, badMailJSON)
		return
	}
	if !participantIDShape.MatchString(req.To) && !queue.ValidSessionRef(req.To) {
		writeError(w, http.StatusBadRequest, mailToShape)
		return
	}
	if req.Body == "" || len(req.Body) > store.MaxMailBody {
		writeError(w, http.StatusBadRequest, mailBodyShape)
		return
	}
	if k := req.IdempotencyKey; k != "" && (len(k) > 128 || strings.ContainsFunc(k, func(rn rune) bool {
		return !validIdempotencyRune(rn)
	})) {
		writeError(w, http.StatusBadRequest, badMailKey)
		return
	}
	if ref := req.InReplyTo; ref != "" && !mailIDShape.MatchString(ref) {
		writeError(w, http.StatusBadRequest, badReplyShape)
		return
	}
	c := callerOf(r)
	idn := mailIdentityOf(c)
	roster, err := a.participantRoster()
	if err != nil {
		a.internal(w)
		return
	}

	toIsParticipant := participantIDShape.MatchString(req.To)
	if toIsParticipant {
		found := false
		for _, p := range roster {
			if p.ID == req.To {
				found = true
				break
			}
		}
		if !found {
			writeError(w, http.StatusNotFound, noParticipant)
			return
		}
	}

	// The addressee, at the caller's own reach: a participant only its scope
	// rows; everyone else through May with run.InSession, the tree rule, so
	// a Copy or Sandbox agent sees session-addressed mail only for sessions
	// its grant can see at all. No side door.
	if !toIsParticipant && c.ParticipantID == "" {
		every, err := c.May(run.ActMail, run.Everywhere)
		if err != nil {
			a.internal(w)
			return
		}
		if !every {
			ok, err := c.May(run.ActMail, run.InSession(req.To))
			if err != nil {
				var why *refusal
				if errors.As(err, &why) {
					writeError(w, http.StatusForbidden, why.msg)
					return
				}
				a.internal(w)
				return
			}
			if !ok {
				writeError(w, http.StatusForbidden, turnSessionRefused)
				return
			}
		}
	} else if !toIsParticipant {
		scoped := false
		for _, p := range roster {
			if p.ID == c.ParticipantID && slices.Contains(p.Scope, req.To) {
				scoped = true
				break
			}
		}
		if !scoped {
			writeError(w, http.StatusForbidden, participantScope)
			return
		}
	}

	// A session addressee must exist, but only once the caller may reach
	// it: asked after the authorization above, so a caller without reach
	// learns 403 only, never whether a session it cannot address exists.
	// (A participant addressee keeps the roster check first: the roster is
	// public to every caller, so its 404 leaks nothing.)
	if !toIsParticipant {
		known, err := a.cfg.Store.Known(req.To)
		if err != nil {
			a.internal(w)
			return
		}
		if !known {
			writeError(w, http.StatusNotFound, noSessionMsg)
			return
		}
	}

	// in_reply_to: a message the record holds and the sender can see -- one
	// it sent or one addressed to it. Checked at admission, in fixed wording.
	if ref := req.InReplyTo; ref != "" {
		e, found, err := a.cfg.Store.EventByID("", "", ref)
		if err != nil {
			a.internal(w)
			return
		}
		if !found || e.Mail == nil {
			writeError(w, http.StatusNotFound, noMailMessage)
			return
		}
		if e.Mail.From != idn.from && e.Mail.To != idn.mailbox {
			writeError(w, http.StatusForbidden, invisibleReply)
			return
		}
	}

	e := event.Event{
		ID:   "em_" + queue.NewID(""),
		Kind: event.MailSent,
		Time: a.cfg.Now().UTC(),
		Mail: &event.Mail{To: req.To, From: idn.from, FromName: idn.fromName, Body: req.Body, InReplyTo: req.InReplyTo},
		// The provenance of the send is the event's own Mail: from and
		// from_name are read from the caller's grant above, never from the
		// request (c.actor needs no participant branch for it).
		IdempotencyKey: req.IdempotencyKey,
		RequestHash:    requestHash(req.To, req.Body, req.InReplyTo),
	}
	var id string
	var seq int64
	var existingHash string
	var stored bool
	err = a.withLive(r, func() error {
		var err error
		id, seq, existingHash, stored, err = a.cfg.Store.AppendMail(e, mailUnreadCap, mailBytesCap)
		return err
	})
	switch {
	case writeRevoked(w, err):
	case errors.Is(err, store.ErrMailFull):
		writeError(w, http.StatusServiceUnavailable, mailFull)
	case errors.Is(err, store.ErrMailBody):
		writeError(w, http.StatusBadRequest, mailBodyShape)
	case errors.Is(err, store.ErrMailStoreMismatch):
		a.storeMismatch(w)
	case err != nil:
		a.internal(w)
	case !stored:
		// The sender already sent these fields under this key: the message
		// it first sent, replayed (the shared 409 wording for other fields).
		if existingHash != e.RequestHash {
			writeError(w, http.StatusConflict, idempotentConflictReply.doc)
			return
		}
		writeJSON(w, http.StatusCreated, MailReceipt{ID: id, Seq: seq})
	default:
		writeJSON(w, http.StatusCreated, MailReceipt{ID: id, Seq: seq})
	}
}

// validIdempotencyRune says whether rn is one an idempotency_key may hold:
// A-Z, a-z, 0-9 and . _ : -, as every other key's doc says.
func validIdempotencyRune(rn rune) bool {
	switch {
	case rn >= 'A' && rn <= 'Z', rn >= 'a' && rn <= 'z', rn >= '0' && rn <= '9':
		return true
	}
	return strings.ContainsRune("._:-", rn)
}

// GET /api/v0/mail: the caller's own mailbox, unread mail after a cursor.
// atList: the handler leaves out what the caller's reach does not hold --
// here there is nothing to leave out, the mailbox is the caller's own
// identity, and the place check is the identity itself.
func (a *API) readMail(w http.ResponseWriter, r *http.Request) {
	if !noBody(w, r) {
		return
	}
	idn := mailIdentityOf(callerOf(r))
	// The mailbox's stored cursor is read first either way: a cursor
	// against another store means nothing here -- the existing 409 --
	// whether the caller reads from its own ack or names `after`, so an
	// explicit cursor never walks past a store this one is not.
	cur, err := a.cfg.Store.MailCursor(idn.mailbox)
	switch {
	case errors.Is(err, store.ErrMailStoreMismatch):
		a.storeMismatch(w)
		return
	case err != nil:
		a.internal(w)
		return
	}
	after := cur
	q := r.URL.Query()
	if vs := q["after"]; len(vs) > 0 {
		if len(vs) != 1 {
			writeError(w, http.StatusBadRequest, "after is sent twice")
			return
		}
		n, err := strconv.ParseInt(vs[0], 10, 64)
		if err != nil || n < 0 {
			writeError(w, http.StatusBadRequest, "after must be a whole number, 0 or more")
			return
		}
		after = n
	}
	limit := mailDefaultLimit
	if vs := q["limit"]; len(vs) > 0 {
		if len(vs) != 1 {
			writeError(w, http.StatusBadRequest, "limit is sent twice")
			return
		}
		n, err := strconv.Atoi(vs[0])
		if err != nil || n < 1 || n > mailMaxLimit {
			writeError(w, http.StatusBadRequest, "limit must be a whole number, 1 to 100")
			return
		}
		limit = n
	}
	msgs, cursor, err := a.cfg.Store.MailInbox(idn.mailbox, after, limit, mailReadBudget)
	if err != nil {
		a.internal(w)
		return
	}
	batch := MailBatch{Messages: []MailMessage{}, Cursor: cursor}
	for _, m := range msgs {
		batch.Messages = append(batch.Messages, MailMessage{
			ID: m.ID, Seq: m.Seq, From: m.From, FromName: m.FromName,
			To: m.To, Body: m.Body, InReplyTo: m.InReplyTo, Time: m.Time,
		})
	}
	writeJSON(w, http.StatusOK, batch)
}

// POST /api/v0/mail/cursor: acknowledge mail. The ack is the reader's own,
// against its own mailbox; it moves the stored cursor forward only (the
// store's MAX upsert), and an ack past the newest message the mailbox holds
// is refused, in fixed wording: a cursor never walks past the newest message
// the mailbox holds. Idempotent: a repeated or stale ack answers the stored
// cursor and moves nothing.
func (a *API) setMailCursor(w http.ResponseWriter, r *http.Request) {
	var req MailCursorRequest
	if !decodeObject(r, &req) {
		writeError(w, http.StatusBadRequest, badMailJSON)
		return
	}
	if req.Cursor < 0 {
		writeError(w, http.StatusBadRequest, badMailCursor)
		return
	}
	idn := mailIdentityOf(callerOf(r))
	var cur int64
	var err error
	// The write goes through WithLive like every other write, so a key
	// revoked between auth and here is refused at the handler entry with no
	// cursor moved. The store validates and advances in one transaction
	// (past-the-top and foreign-store refusals included) and answers the
	// stored cursor, so no read-back can land between the two.
	err = a.withLive(r, func() error {
		var err error
		cur, err = a.cfg.Store.SetMailCursor(idn.mailbox, req.Cursor)
		return err
	})
	switch {
	case writeRevoked(w, err):
		return
	case errors.Is(err, store.ErrMailCursorTooNew):
		writeError(w, http.StatusBadRequest, cursorTooNew)
		return
	case errors.Is(err, store.ErrMailStoreMismatch):
		a.storeMismatch(w)
		return
	case err != nil:
		a.internal(w)
		return
	}
	writeJSON(w, http.StatusOK, MailCursorReply{Cursor: cur})
}
