package api

// The mail routes: what send_mail, read_mail,
// set_mail_cursor and list_participants answer, in the wording api/mail.go
// fixes. Every assertion here is a status or a fixed string, never a Go
// error's.

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/store"
)

func postMail(t *testing.T, e *env, cred, body string) (int, string) {
	t.Helper()
	return callAs(t, e, cred, "POST", "/api/v0/mail", body)
}

func decodeMail(t *testing.T, raw string, v any) {
	t.Helper()
	if err := json.Unmarshal([]byte(raw), v); err != nil {
		t.Fatalf("decode %q: %v", raw, err)
	}
}

func TestMailParticipantExchange(t *testing.T) {
	t.Parallel()
	e, q := partEnv(t)
	carrie, cp := makePart(t, q, "carrie")
	bruno, bp := makePart(t, q, "bruno")
	dave, _ := makePart(t, q, "dave")

	// The person's key lists the roster: every participant, no sessions.
	code, raw := callAs(t, e, token, "GET", "/api/v0/participants", "")
	if code != http.StatusOK {
		t.Fatalf("list: %d %s", code, raw)
	}
	var list ParticipantList
	decodeMail(t, raw, &list)
	seen := map[string]string{}
	for _, p := range list.Participants {
		seen[p.ID] = p.Kind
	}
	if seen[cp.ID] != "external" || seen[bp.ID] != "external" {
		t.Fatalf("roster without both participants: %v", list.Participants)
	}
	for id, kind := range seen {
		if kind != "external" {
			t.Errorf("a key's list holds a session row (%s: %s); a key knows its sessions from the record", id, kind)
		}
	}

	// carrie sends to bruno by an idempotency key.
	code, raw = postMail(t, e, carrie, `{"to":"`+bp.ID+`","body":"hi bruno","idempotency_key":"k1"}`)
	if code != http.StatusCreated {
		t.Fatalf("send: %d %s", code, raw)
	}
	var first MailReceipt
	decodeMail(t, raw, &first)
	if !strings.HasPrefix(first.ID, "em_") || first.Seq <= 0 {
		t.Fatalf("receipt %+v; want an em_ id and a seq", first)
	}

	// The same send by the same key is answered with the message it sent.
	code, raw = postMail(t, e, carrie, `{"to":"`+bp.ID+`","body":"hi bruno","idempotency_key":"k1"}`)
	if code != http.StatusCreated {
		t.Fatalf("key replay: %d %s", code, raw)
	}
	var again MailReceipt
	decodeMail(t, raw, &again)
	if again.ID != first.ID || again.Seq != first.Seq {
		t.Fatalf("key replay answered %+v; want %+v", again, first)
	}

	// The same key with different send fields is a conflict.
	code, _ = postMail(t, e, carrie, `{"to":"`+bp.ID+`","body":"a different body","idempotency_key":"k1"}`)
	if code != http.StatusConflict {
		t.Fatalf("key conflict: %d; want 409", code)
	}

	// bruno reads it: the sender is the record's, with its name.
	code, raw = callAs(t, e, bruno, "GET", "/api/v0/mail", "")
	if code != http.StatusOK {
		t.Fatalf("read: %d %s", code, raw)
	}
	var batch MailBatch
	decodeMail(t, raw, &batch)
	if len(batch.Messages) != 1 || batch.Cursor != first.Seq {
		t.Fatalf("inbox: %v cursor=%d; want one message at seq %d", batch.Messages, batch.Cursor, first.Seq)
	}
	m := batch.Messages[0]
	if m.ID != first.ID || m.From != cp.ID || m.FromName != "carrie" || m.To != bp.ID || m.Body != "hi bruno" {
		t.Fatalf("message folded wrong: %+v", m)
	}

	// Reading moves nothing: the cursor is the reader's own ack.
	code, raw = callAs(t, e, bruno, "GET", "/api/v0/mail", "")
	if code != http.StatusOK {
		t.Fatalf("second read: %d %s", code, raw)
	}
	decodeMail(t, raw, &batch)
	if len(batch.Messages) != 1 {
		t.Fatalf("a read acked the mail: %v; want it still held", batch.Messages)
	}

	// bruno replies to it: one it can see, it may reply to.
	code, raw = postMail(t, e, bruno, `{"to":"`+cp.ID+`","body":"hello carrie","in_reply_to":"`+first.ID+`"}`)
	if code != http.StatusCreated {
		t.Fatalf("reply: %d %s", code, raw)
	}
	var second MailReceipt
	decodeMail(t, raw, &second)
	if second.Seq <= first.Seq {
		t.Fatalf("reply seq %d not after %d", second.Seq, first.Seq)
	}

	// dave cannot reply to a message he cannot see, nor name one that is
	// not there.
	code, raw = postMail(t, e, dave, `{"to":"`+cp.ID+`","body":"x","in_reply_to":"`+first.ID+`"}`)
	if code != http.StatusForbidden || !strings.Contains(raw, invisibleReply) {
		t.Fatalf("invisible reply: %d %s; want 403 %q", code, raw, invisibleReply)
	}
	code, raw = postMail(t, e, dave, `{"to":"`+cp.ID+`","body":"x","in_reply_to":"em_0000000000000000"}`)
	if code != http.StatusNotFound || !strings.Contains(raw, noMailMessage) {
		t.Fatalf("absent reply: %d %s; want 404 %q", code, raw, noMailMessage)
	}

	// carrie reads the reply, acks it, and it is gone from her unread.
	code, raw = callAs(t, e, carrie, "GET", "/api/v0/mail", "")
	if code != http.StatusOK {
		t.Fatalf("carrie read: %d %s", code, raw)
	}
	decodeMail(t, raw, &batch)
	if len(batch.Messages) != 1 || batch.Messages[0].InReplyTo != first.ID || batch.Cursor != second.Seq {
		t.Fatalf("carrie inbox: %v cursor=%d; want the reply at %d", batch.Messages, batch.Cursor, second.Seq)
	}
	code, raw = callAs(t, e, carrie, "POST", "/api/v0/mail/cursor", `{"cursor":`+itoa(second.Seq)+`}`)
	if code != http.StatusOK {
		t.Fatalf("ack: %d %s", code, raw)
	}
	var acked MailCursorReply
	decodeMail(t, raw, &acked)
	if acked.Cursor != second.Seq {
		t.Fatalf("ack answered %d; want %d", acked.Cursor, second.Seq)
	}
	code, raw = callAs(t, e, carrie, "GET", "/api/v0/mail", "")
	if code != http.StatusOK {
		t.Fatalf("read after ack: %d %s", code, raw)
	}
	decodeMail(t, raw, &batch)
	if len(batch.Messages) != 0 || batch.Cursor != second.Seq {
		t.Fatalf("after ack: %v cursor=%d; want none at %d", batch.Messages, batch.Cursor, second.Seq)
	}

	// A lower ack answers the stored cursor and moves nothing (MAX).
	code, raw = callAs(t, e, carrie, "POST", "/api/v0/mail/cursor", `{"cursor":0}`)
	if code != http.StatusOK {
		t.Fatalf("backward ack: %d %s", code, raw)
	}
	decodeMail(t, raw, &acked)
	if acked.Cursor != second.Seq {
		t.Fatalf("backward ack answered %d; want the stored %d", acked.Cursor, second.Seq)
	}
}

func TestMailValidation(t *testing.T) {
	t.Parallel()
	e, q := partEnv(t)
	carrie, _ := makePart(t, q, "carrie")
	_, bp := makePart(t, q, "bruno")

	for _, tc := range []struct {
		name, body, want string
		status           int
	}{
		{"not json", `nope`, badMailJSON, http.StatusBadRequest},
		{"to not a shape", `{"to":"","body":"x"}`, mailToShape, http.StatusBadRequest},
		{"no body", `{"to":"` + bp.ID + `"}`, mailBodyShape, http.StatusBadRequest},
		{"body too long", `{"to":"` + bp.ID + `","body":"` + strings.Repeat("x", store.MaxMailBody+1) + `"}`, mailBodyShape, http.StatusBadRequest},
		{"reply not a shape", `{"to":"` + bp.ID + `","body":"x","in_reply_to":"em_zzz"}`, badReplyShape, http.StatusBadRequest},
		{"key not allowed", `{"to":"` + bp.ID + `","body":"x","idempotency_key":"bad key"}`, checkIdempotencyKey("bad key"), http.StatusBadRequest},
		{"unknown participant", `{"to":"pax_0000000000000000","body":"x"}`, noParticipant, http.StatusNotFound},
		{"session without its scope", `{"to":"s-nope","body":"x"}`, participantScope, http.StatusForbidden},
	} {
		code, raw := postMail(t, e, carrie, tc.body)
		if code != tc.status || !strings.Contains(raw, tc.want) {
			t.Errorf("%s: %d %s; want %d %q", tc.name, code, raw, tc.status, tc.want)
		}
	}

	// Authorization precedes existence: the unscoped participant above is
	// told 403 without learning whether s-nope exists, and a caller whose
	// reach covers it is told the session is not there.
	code, raw := postMail(t, e, token, `{"to":"s-nope","body":"x"}`)
	if code != http.StatusNotFound || !strings.Contains(raw, noSessionMsg) {
		t.Errorf("authorized unknown session: %d %s; want 404 %q", code, raw, noSessionMsg)
	}
}

func TestMailSessionAddressingNeedsScope(t *testing.T) {
	t.Parallel()
	e, q := partEnv(t)
	carrie, cp := makePart(t, q, "carrie")

	// A session the record knows.
	if _, _, err := e.store.Append(event.Event{ID: "e-mail-s1", Kind: event.TurnCompleted, Session: "s-mail", Time: time.Now().UTC()}); err != nil {
		t.Fatal(err)
	}

	// Without a scope row the session is not hers to address.
	code, raw := postMail(t, e, carrie, `{"to":"s-mail","body":"hello session"}`)
	if code != http.StatusForbidden || !strings.Contains(raw, participantScope) {
		t.Fatalf("unscoped send: %d %s; want 403 %q", code, raw, participantScope)
	}

	// The operator allows it, and the send goes through.
	if _, err := q.AllowParticipantSession(queue.DefaultTeam, cp.ID, "s-mail"); err != nil {
		t.Fatal(err)
	}
	code, raw = postMail(t, e, carrie, `{"to":"s-mail","body":"hello session"}`)
	if code != http.StatusCreated {
		t.Fatalf("scoped send: %d %s", code, raw)
	}

	// Her list now holds the session as a peer of kind session.
	code, raw = callAs(t, e, carrie, "GET", "/api/v0/participants", "")
	if code != http.StatusOK {
		t.Fatalf("list: %d %s", code, raw)
	}
	var list ParticipantList
	decodeMail(t, raw, &list)
	found := false
	for _, p := range list.Participants {
		if p.ID == "s-mail" && p.Kind == "session" {
			found = true
		}
	}
	if !found {
		t.Fatalf("list without the scoped session: %v", list.Participants)
	}

	// The person's key addresses the session through its own reach: a key
	// of the person reaches every workspace, mail included.
	code, raw = postMail(t, e, token, `{"to":"s-mail","body":"from the person"}`)
	if code != http.StatusCreated {
		t.Fatalf("key send: %d %s", code, raw)
	}

	// Withdrawn, it is refused again.
	if _, err := q.WithdrawParticipantSession(queue.DefaultTeam, cp.ID, "s-mail"); err != nil {
		t.Fatal(err)
	}
	code, raw = postMail(t, e, carrie, `{"to":"s-mail","body":"hello again"}`)
	if code != http.StatusForbidden || !strings.Contains(raw, participantScope) {
		t.Fatalf("withdrawn send: %d %s; want 403 %q", code, raw, participantScope)
	}
}

func TestMailReadQueryValidation(t *testing.T) {
	t.Parallel()
	e, _ := partEnv(t)

	for _, tc := range []struct{ path, want string }{
		{"/api/v0/mail?after=x", "after must be a whole number, 0 or more"},
		{"/api/v0/mail?after=-1", "after must be a whole number, 0 or more"},
		{"/api/v0/mail?after=1&after=2", "after is sent twice"},
		{"/api/v0/mail?limit=0", "limit must be a whole number, 1 to 100"},
		{"/api/v0/mail?limit=101", "limit must be a whole number, 1 to 100"},
		{"/api/v0/mail?limit=1&limit=2", "limit is sent twice"},
	} {
		code, raw := callAs(t, e, token, "GET", tc.path, "")
		if code != http.StatusBadRequest || !strings.Contains(raw, tc.want) {
			t.Errorf("%s: %d %s; want 400 %q", tc.path, code, raw, tc.want)
		}
	}

	// An empty mailbox reads as an empty batch, with a cursor to ack.
	code, raw := callAs(t, e, token, "GET", "/api/v0/mail", "")
	if code != http.StatusOK {
		t.Fatalf("empty read: %d %s", code, raw)
	}
	var batch MailBatch
	decodeMail(t, raw, &batch)
	if batch.Messages == nil || len(batch.Messages) != 0 || batch.Cursor != 0 {
		t.Fatalf("empty read: %+v; want an empty batch at 0", batch)
	}
}

func TestMailCursorValidation(t *testing.T) {
	t.Parallel()
	e, q := partEnv(t)

	// A mailbox with no mail refuses any ack past its top, and a body that
	// is not an object is refused as always.
	code, raw := callAs(t, e, token, "POST", "/api/v0/mail/cursor", `nope`)
	if code != http.StatusBadRequest || !strings.Contains(raw, badMailJSON) {
		t.Fatalf("cursor not json: %d %s", code, raw)
	}
	code, raw = callAs(t, e, token, "POST", "/api/v0/mail/cursor", `{"cursor":-1}`)
	if code != http.StatusBadRequest || !strings.Contains(raw, badMailCursor) {
		t.Fatalf("negative cursor: %d %s", code, raw)
	}
	code, raw = callAs(t, e, token, "POST", "/api/v0/mail/cursor", `{"cursor":1}`)
	if code != http.StatusBadRequest || !strings.Contains(raw, cursorTooNew) {
		t.Fatalf("cursor past top: %d %s", code, raw)
	}
	// Acking 0 on an empty mailbox is admitted and answers 0.
	code, raw = callAs(t, e, token, "POST", "/api/v0/mail/cursor", `{"cursor":0}`)
	if code != http.StatusOK {
		t.Fatalf("zero cursor: %d %s", code, raw)
	}
	var acked MailCursorReply
	decodeMail(t, raw, &acked)
	if acked.Cursor != 0 {
		t.Fatalf("zero cursor answered %d; want 0", acked.Cursor)
	}

	// A participant acks its own mail: send, read, ack, and a lower ack
	// answers the stored cursor.
	carrie, cp := makePart(t, q, "carrie")
	code, raw = postMail(t, e, carrie, `{"to":"`+cp.ID+`","body":"note to self"}`)
	if code != http.StatusCreated {
		t.Fatalf("self send: %d %s", code, raw)
	}
	code, raw = callAs(t, e, carrie, "GET", "/api/v0/mail", "")
	if code != http.StatusOK {
		t.Fatalf("self read: %d %s", code, raw)
	}
	var batch MailBatch
	decodeMail(t, raw, &batch)
	if len(batch.Messages) != 1 {
		t.Fatalf("self inbox: %v; want one message", batch.Messages)
	}
	code, raw = callAs(t, e, carrie, "POST", "/api/v0/mail/cursor", `{"cursor":`+itoa(batch.Cursor)+`}`)
	if code != http.StatusOK {
		t.Fatalf("self ack: %d %s", code, raw)
	}
}

// A cursor is required: a body that leaves it out or sends null is refused,
// while an explicit 0 is a valid ack.
func TestMailCursorIsRequired(t *testing.T) {
	t.Parallel()
	e, _ := partEnv(t)

	for _, body := range []string{`{}`, `{"cursor":null}`} {
		code, raw := callAs(t, e, token, "POST", "/api/v0/mail/cursor", body)
		if code != http.StatusBadRequest || !strings.Contains(raw, badMailCursor) {
			t.Errorf("%s: %d %s; want 400 %q", body, code, raw, badMailCursor)
		}
	}
	if code, raw := callAs(t, e, token, "POST", "/api/v0/mail/cursor", `{"cursor":0}`); code != http.StatusOK {
		t.Errorf("an explicit 0: %d %s; want 200", code, raw)
	}
}

// A retry of a send already admitted answers the message the key first sent,
// even once its addressee is revoked; the same key with other fields is a
// conflict; a new send to the revoked addressee is refused.
func TestMailRetryAfterAddresseeRevoked(t *testing.T) {
	t.Parallel()
	e, q := partEnv(t)
	carrie, _ := makePart(t, q, "carrie")
	_, bp := makePart(t, q, "bruno")

	send := `{"to":"` + bp.ID + `","body":"hi bruno","idempotency_key":"k1"}`
	code, raw := postMail(t, e, carrie, send)
	if code != http.StatusCreated {
		t.Fatalf("send: %d %s", code, raw)
	}
	var first MailReceipt
	decodeMail(t, raw, &first)
	if _, err := q.RevokeParticipant(queue.DefaultTeam, bp.ID, time.Now()); err != nil {
		t.Fatal(err)
	}
	atLast := e.store.Last()

	code, raw = postMail(t, e, carrie, send)
	if code != http.StatusCreated {
		t.Fatalf("retry after the revoke: %d %s; want 201", code, raw)
	}
	var again MailReceipt
	decodeMail(t, raw, &again)
	if again != first {
		t.Fatalf("retry answered %+v; want %+v", again, first)
	}
	code, _ = postMail(t, e, carrie, `{"to":"`+bp.ID+`","body":"another body","idempotency_key":"k1"}`)
	if code != http.StatusConflict {
		t.Fatalf("the key with other fields: %d; want 409", code)
	}
	code, raw = postMail(t, e, carrie, `{"to":"`+bp.ID+`","body":"hi bruno","idempotency_key":"k2"}`)
	if code != http.StatusNotFound || !strings.Contains(raw, noParticipant) {
		t.Fatalf("a new send to the revoked participant: %d %s; want 404 %q", code, raw, noParticipant)
	}
	if e.store.Last() != atLast {
		t.Fatal("a retry or a refusal appended to the record")
	}
}

func itoa(n int64) string {
	return strconv.FormatInt(n, 10)
}
