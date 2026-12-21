package store

// Mail admission and reading. The caps are AppendMail's parameters, so
// these tests pass small ones and check the bounds themselves; the
// production bounds live in api/mail.go.

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/redact"
)

// mailEvent builds one mail.sent as the api's sendMail builds it: the
// addressing is the event's own, and no session or turn names a mailbox.
func mailEvent(id, from, to, body string) event.Event {
	return event.Event{
		ID:          id,
		Kind:        event.MailSent,
		Time:        t0,
		Mail:        &event.Mail{To: to, From: from, FromName: "name-of-" + from, Body: body},
		RequestHash: "hash-of-" + id,
	}
}

func TestAppendMailGuards(t *testing.T) {
	s := newStore(t)

	// Not a mail, or a mail without its addressing.
	id, seq, hash, stored, err := s.AppendMail(ev(event.TurnCompleted, "s1"), 10, 1<<20)
	if err == nil || !strings.Contains(err.Error(), "carries its addressing") || id != "" || seq != 0 || hash != "" || stored {
		t.Fatalf("append without addressing: %q %q %q %v %v; want a refusal", err, id, hash, stored, seq)
	}
	noMail := mailEvent("em_1", "pax_aaa", "pax_bbb", "hi")
	noMail.Kind = event.TurnCompleted
	_, _, _, _, err = s.AppendMail(noMail, 10, 1<<20)
	if err == nil || !strings.Contains(err.Error(), "carries its addressing") {
		t.Fatalf("append with a foreign kind: %v; want a refusal", err)
	}

	// A body past MaxMailBody is refused before anything is written.
	big := mailEvent("em_2", "pax_aaa", "pax_bbb", strings.Repeat("x", MaxMailBody+1))
	_, _, _, _, err = s.AppendMail(big, 10, 1<<20)
	if !errors.Is(err, ErrMailBody) {
		t.Fatalf("oversize body: %v; want ErrMailBody", err)
	}
	if got := s.Last(); got != 0 {
		t.Fatalf("store holds seq %d after refusals; want nothing recorded", got)
	}
}

func TestAppendMailIdempotencyIsTheSenders(t *testing.T) {
	s := newStore(t)
	const cap_ = 100

	e := mailEvent("em_1", "pax_aaa", "pax_bbb", "first")
	e.IdempotencyKey = "k1"
	id, seq, hash, stored, err := s.AppendMail(e, cap_, 1<<20)
	if err != nil || !stored || id != "em_1" || seq <= 0 || hash != "" {
		t.Fatalf("first send: %q %d %q stored=%v err=%v; want stored", id, seq, hash, stored, err)
	}
	firstSeq := seq
	atLast := s.Last()

	// The same sender sending its key again is answered with what it sent
	// first, whatever the new fields say, and records nothing.
	again := mailEvent("em_other", "pax_aaa", "pax_bbb", "a different body entirely")
	again.IdempotencyKey = "k1"
	id, seq, hash, stored, err = s.AppendMail(again, cap_, 1<<20)
	if err != nil || stored || id != "em_1" || seq != firstSeq || hash != "hash-of-em_1" {
		t.Fatalf("sender's key replay: %q %d %q stored=%v err=%v; want the first message", id, seq, hash, stored, err)
	}
	if s.Last() != atLast {
		t.Fatal("a key replay moved the record on")
	}

	// Another sender with the same key is a different send: keys are the
	// sender's (store/mail.go).
	other := mailEvent("em_2", "pax_ccc", "pax_bbb", "same key, other sender")
	other.IdempotencyKey = "k1"
	id, _, _, stored, err = s.AppendMail(other, cap_, 1<<20)
	if err != nil || !stored || id != "em_2" {
		t.Fatalf("other sender's same key: %q stored=%v err=%v; want a new message", id, stored, err)
	}
}

// A key the process also knows as a credential: the record's redaction
// hides known credentials in what it stores, so a raw key hidden at write
// time would never meet its own retry. Keys are stored hashed, and the
// dedup survives.
func TestAppendMailIdempotencySurvivesRedaction(t *testing.T) {
	s := newStore(t)
	const key = "sk-ant-a-key-this-process-handled"
	release := redact.Known.Hold(key)
	defer release()

	e := mailEvent("em_1", "pax_aaa", "pax_bbb", "first")
	e.IdempotencyKey = key
	id, _, _, stored, err := s.AppendMail(e, 100, 1<<20)
	if err != nil || !stored || id != "em_1" {
		t.Fatalf("first send: %q stored=%v err=%v; want stored", id, stored, err)
	}
	again := mailEvent("em_2", "pax_aaa", "pax_bbb", "a retry")
	again.IdempotencyKey = key
	id, _, _, stored, err = s.AppendMail(again, 100, 1<<20)
	if err != nil || stored || id != "em_1" {
		t.Fatalf("retry after redaction: %q stored=%v err=%v; want the first message", id, stored, err)
	}
}

// MailByKey is the lookup AppendMail makes first: the sender's own message
// under a key, with its request hash, and nothing for a key never sent or
// sent by another sender.
func TestMailByKeyIsTheSenders(t *testing.T) {
	s := newStore(t)

	e := mailEvent("em_1", "pax_aaa", "pax_bbb", "first")
	e.IdempotencyKey = "k1"
	_, seq, _, stored, err := s.AppendMail(e, 100, 1<<20)
	if err != nil || !stored {
		t.Fatalf("first send: stored=%v err=%v; want stored", stored, err)
	}
	atLast := s.Last()

	id, gotSeq, hash, found, err := s.MailByKey("pax_aaa", "k1")
	if err != nil || !found || id != "em_1" || gotSeq != seq || hash != "hash-of-em_1" {
		t.Fatalf("sender's key: %q %d %q found=%v err=%v; want the first message", id, gotSeq, hash, found, err)
	}
	if _, _, _, found, err = s.MailByKey("pax_aaa", "k2"); err != nil || found {
		t.Errorf("a key never sent: found=%v err=%v; want not found", found, err)
	}
	if _, _, _, found, err = s.MailByKey("pax_ccc", "k1"); err != nil || found {
		t.Errorf("another sender's same key: found=%v err=%v; want not found", found, err)
	}
	if s.Last() != atLast {
		t.Fatal("a lookup moved the record on")
	}
}

// A message is budgeted at its addressee's length too: to is part of what
// the batch serializes.
func TestMailSizeCountsTheAddressee(t *testing.T) {
	const extra = 128
	short := mailSize(&event.Mail{To: "a", From: "pax_aaa", Body: "hi"})
	long := mailSize(&event.Mail{To: strings.Repeat("a", 1+extra), From: "pax_aaa", Body: "hi"})
	if long-short != extra {
		t.Fatalf("a %d byte longer addressee changed the estimate by %d", extra, long-short)
	}
}

func TestAppendMailCapacityCount(t *testing.T) {
	s := newStore(t)
	const capCount int64 = 2
	const to = "pax_bbb"

	for i := 1; i <= 2; i++ {
		e := mailEvent(fmt.Sprintf("em_%d", i), "pax_aaa", to, "hi")
		if _, _, _, stored, err := s.AppendMail(e, capCount, 1<<20); err != nil || !stored {
			t.Fatalf("send %d: stored=%v err=%v; want admitted", i, stored, err)
		}
	}
	// The mailbox's top is its newest message's seq; ack it below.
	msgs, _, err := s.MailInbox(to, 0, 10, 1<<20)
	if err != nil || len(msgs) != 2 {
		t.Fatalf("inbox: %v %v; want 2 messages", msgs, err)
	}
	top := msgs[1].Seq
	atFull := s.Last()

	over := mailEvent("em_3", "pax_aaa", to, "one too many")
	_, _, _, stored, err := s.AppendMail(over, capCount, 1<<20)
	if !errors.Is(err, ErrMailFull) || stored {
		t.Fatalf("third send: stored=%v err=%v; want ErrMailFull", stored, err)
	}
	if s.Last() != atFull {
		t.Fatal("a refused send moved the record on")
	}
	// A different mailbox has its own capacity.
	other := mailEvent("em_4", "pax_aaa", "pax_ddd", "hi")
	if _, _, _, stored, err := s.AppendMail(other, capCount, 1<<20); err != nil || !stored {
		t.Fatalf("another mailbox: stored=%v err=%v; want admitted", stored, err)
	}

	// Acking to the top makes room again: unread is past the cursor.
	if _, err := s.SetMailCursor(to, top); err != nil {
		t.Fatal(err)
	}
	if _, _, _, stored, err := s.AppendMail(over, capCount, 1<<20); err != nil || !stored {
		t.Fatalf("send after ack: stored=%v err=%v; want admitted", stored, err)
	}
}

func TestAppendMailCapacityBytes(t *testing.T) {
	s := newStore(t)
	const capBytes int64 = 25
	const to = "pax_bbb"

	for i := 1; i <= 2; i++ {
		e := mailEvent(fmt.Sprintf("em_%d", i), "pax_aaa", to, strings.Repeat("x", 10))
		if _, _, _, stored, err := s.AppendMail(e, 100, capBytes); err != nil || !stored {
			t.Fatalf("send %d: stored=%v err=%v; want admitted", i, stored, err)
		}
	}
	// 20 bytes held; a third 10-byte body would pass 25.
	over := mailEvent("em_3", "pax_aaa", to, strings.Repeat("x", 10))
	if _, _, _, stored, err := s.AppendMail(over, 100, capBytes); !errors.Is(err, ErrMailFull) || stored {
		t.Fatalf("bytes over the bound: stored=%v err=%v; want ErrMailFull", stored, err)
	}
	// Reading and acking is what makes room: the count is past the cursor.
	msgs, _, err := s.MailInbox(to, 0, 10, 1<<20)
	if err != nil || len(msgs) != 2 {
		t.Fatalf("inbox: %v %v; want 2 messages", msgs, err)
	}
	if _, err := s.SetMailCursor(to, msgs[1].Seq); err != nil {
		t.Fatal(err)
	}
	if _, _, _, stored, err := s.AppendMail(over, 100, capBytes); err != nil || !stored {
		t.Fatalf("send after ack: stored=%v err=%v; want admitted", stored, err)
	}
}

func TestMailCursorMonotonicAndScoped(t *testing.T) {
	s := newStore(t)
	const to = "pax_bbb"

	got, err := s.MailCursor(to)
	if err != nil || got != 0 {
		t.Fatalf("empty cursor: %d %v; want 0, nil", got, err)
	}
	var seqs [2]int64
	for i := range seqs {
		e := mailEvent(fmt.Sprintf("em_%d", i+1), "pax_aaa", to, "hi")
		_, seq, _, stored, err := s.AppendMail(e, 100, 1<<20)
		if err != nil || !stored {
			t.Fatalf("send %d: stored=%v err=%v", i+1, stored, err)
		}
		seqs[i] = seq
	}
	if got, err = s.SetMailCursor(to, seqs[1]); err != nil || got != seqs[1] {
		t.Fatalf("ack: %d %v; want %d", got, err, seqs[1])
	}
	// A backward or repeated ack keeps ground (MAX), as consumer cursors,
	// and answers the stored cursor either way.
	if got, err = s.SetMailCursor(to, seqs[0]); err != nil || got != seqs[1] {
		t.Fatalf("backward ack: %d %v; want %d", got, err, seqs[1])
	}
	if got, err = s.SetMailCursor(to, seqs[1]); err != nil || got != seqs[1] {
		t.Fatalf("repeated ack: %d %v; want %d", got, err, seqs[1])
	}
	if got, err = s.MailCursor(to); err != nil || got != seqs[1] {
		t.Fatalf("after acks: %d %v; want %d", got, err, seqs[1])
	}

	// A mailbox needs an addressee everywhere.
	if _, err := s.MailCursor(""); err == nil || !strings.Contains(err.Error(), "needs an addressee") {
		t.Errorf("MailCursor without an addressee: %v", err)
	}
	if _, err := s.SetMailCursor("", 1); err == nil || !strings.Contains(err.Error(), "needs an addressee") {
		t.Errorf("SetMailCursor without an addressee: %v", err)
	}
	if _, _, err := s.MailInbox("", 0, 1, 1); err == nil || !strings.Contains(err.Error(), "needs an addressee") {
		t.Errorf("MailInbox without an addressee: %v", err)
	}
	if _, _, _, _, err := s.AppendMail(mailEvent("em_x", "a", "", "b"), 1, 1); err == nil || !strings.Contains(err.Error(), "needs an addressee") {
		t.Errorf("AppendMail without an addressee: %v", err)
	}
}

func TestMailCursorStoreMismatch(t *testing.T) {
	s := newStore(t)
	const to = "pax_bbb"
	e := mailEvent("em_1", "pax_aaa", to, "hi")
	if _, _, _, stored, err := s.AppendMail(e, 10, 1<<20); err != nil || !stored {
		t.Fatalf("send: stored=%v err=%v", stored, err)
	}
	if _, err := s.SetMailCursor(to, 1); err != nil {
		t.Fatal(err)
	}
	// A cursor written against another store file means nothing here: the
	// row says so, and a reader refuses it (a snapshot's seq is another
	// store's seq).
	if _, err := s.w.Exec(`UPDATE mail_cursors SET store = ? WHERE participant = ?`, "store-that-is-not-this", to); err != nil {
		t.Fatal(err)
	}
	if _, err := s.MailCursor(to); !errors.Is(err, ErrMailStoreMismatch) {
		t.Fatalf("foreign cursor: %v; want ErrMailStoreMismatch", err)
	}
	// An ack against the foreign row refuses the same way: it never
	// adopts a cursor it cannot read.
	if _, err := s.SetMailCursor(to, 1); !errors.Is(err, ErrMailStoreMismatch) {
		t.Fatalf("ack against a foreign cursor: %v; want ErrMailStoreMismatch", err)
	}
	// The capacity check reads the same row inside its transaction, so a
	// send against a foreign cursor refuses the same way rather than
	// counting or admitting on a seq it cannot read.
	if _, _, _, stored, err := s.AppendMail(mailEvent("em_2", "pax_aaa", to, "again"), 10, 1<<20); !errors.Is(err, ErrMailStoreMismatch) || stored {
		t.Fatalf("send against a foreign cursor: stored=%v err=%v; want ErrMailStoreMismatch", stored, err)
	}
}

func TestSetMailCursorRefusesTooNew(t *testing.T) {
	s := newStore(t)
	// An empty mailbox's top is 0: any positive ack is past the newest
	// message the mailbox holds.
	if _, err := s.SetMailCursor("pax_bbb", 1); !errors.Is(err, ErrMailCursorTooNew) {
		t.Fatalf("ack into an empty mailbox: %v; want ErrMailCursorTooNew", err)
	}
	// Only the addressee's own mail is its top: a seq belonging to another
	// mailbox's mail is past this one's top even though the record holds it.
	var seqs [4]int64
	for i, m := range []struct{ id, to string }{
		{"em_1", "pax_bbb"},
		{"em_2", "pax_ccc"},
		{"em_3", "pax_bbb"},
		{"em_4", "pax_ccc"},
	} {
		e := mailEvent(m.id, "pax_aaa", m.to, "hi")
		_, seq, _, stored, err := s.AppendMail(e, 100, 1<<20)
		if err != nil || !stored {
			t.Fatalf("send %s: stored=%v err=%v", m.id, stored, err)
		}
		seqs[i] = seq
	}
	if _, err := s.SetMailCursor("pax_bbb", seqs[2]); err != nil {
		t.Fatalf("ack to own top: %v", err)
	}
	if _, err := s.SetMailCursor("pax_bbb", seqs[3]); !errors.Is(err, ErrMailCursorTooNew) {
		t.Fatalf("ack past own top: %v; want ErrMailCursorTooNew", err)
	}
	if _, err := s.SetMailCursor("pax_ccc", seqs[3]); err != nil {
		t.Fatalf("ack to own top: %v", err)
	}
	// A refused ack moves nothing.
	if got, err := s.MailCursor("pax_bbb"); err != nil || got != seqs[2] {
		t.Fatalf("cursor: %d %v; want %d", got, err, seqs[2])
	}
}

func TestMailInbox(t *testing.T) {
	s := newStore(t)
	const to = "pax_bbb"

	// An empty inbox reads as empty, and its cursor is the after it asked
	// from, so an ack of it walks past nothing the batch did not serve.
	msgs, cursor, err := s.MailInbox(to, 7, 10, 1<<20)
	if err != nil || len(msgs) != 0 || cursor != 7 {
		t.Fatalf("empty inbox: %v cursor=%d; want none, 7", msgs, cursor)
	}

	var seqs []int64
	for i := 1; i <= 3; i++ {
		e := mailEvent(fmt.Sprintf("em_%d", i), "pax_aaa", to, fmt.Sprintf("body %d", i))
		if i == 2 {
			e.Mail.InReplyTo = "em_1"
			e.Mail.FromName = ""
		}
		_, seq, _, stored, err := s.AppendMail(e, 100, 1<<20)
		if err != nil || !stored {
			t.Fatalf("send %d: stored=%v err=%v", i, stored, err)
		}
		seqs = append(seqs, seq)
	}

	// The limit cuts the batch, and the returned cursor is the last
	// message served, never the last held.
	msgs, cursor, err = s.MailInbox(to, 0, 2, 1<<20)
	if err != nil || len(msgs) != 2 || cursor != seqs[1] {
		t.Fatalf("limited read: %v cursor=%d want %d", len(msgs), cursor, seqs[1])
	}
	if msgs[0].Seq != seqs[0] || msgs[1].Seq != seqs[1] {
		t.Fatalf("inbox not oldest first: %v", msgs)
	}
	m := msgs[1]
	if m.ID != "em_2" || m.From != "pax_aaa" || m.FromName != "" || m.To != to || m.Body != "body 2" || m.InReplyTo != "em_1" || !m.Time.Equal(t0) {
		t.Fatalf("message fields folded wrong: %+v", m)
	}
	if msgs[0].FromName != "name-of-pax_aaa" {
		t.Fatalf("from name lost: %+v", msgs[0])
	}

	// Reading moves nothing: the cursor is the reader's ack.
	if got, err := s.MailCursor(to); err != nil || got != 0 {
		t.Fatalf("read moved the cursor to %d (%v); want 0", got, err)
	}

	// The rest reads from where the batch ended.
	msgs, cursor, err = s.MailInbox(to, cursor, 10, 1<<20)
	if err != nil || len(msgs) != 1 || msgs[0].Seq != seqs[2] || cursor != seqs[2] {
		t.Fatalf("second read: %v cursor=%d want %d", len(msgs), cursor, seqs[2])
	}

	// The read budget cuts the batch too, but the first message is always
	// served: a reader never starves on one message it cannot fit.
	s2 := newStore(t)
	var s2seqs []int64
	for i := 1; i <= 3; i++ {
		e := mailEvent(fmt.Sprintf("em_%d", i), "pax_aaa", to, strings.Repeat("x", 200))
		_, seq, _, stored, err := s2.AppendMail(e, 100, 1<<20)
		if err != nil || !stored {
			t.Fatalf("send %d: stored=%v err=%v", i, stored, err)
		}
		s2seqs = append(s2seqs, seq)
	}
	// One message costs its body plus overhead, far past a 500-byte
	// budget: the first is served whole, the rest are cut.
	msgs, cursor, err = s2.MailInbox(to, 0, 10, 500)
	if err != nil || len(msgs) != 1 || cursor != s2seqs[0] {
		t.Fatalf("budget read: %v cursor=%d want %d", len(msgs), cursor, s2seqs[0])
	}
	// A budget under one message still serves it.
	msgs, _, err = s2.MailInbox(to, 0, 10, 1)
	if err != nil || len(msgs) != 1 {
		t.Fatalf("tiny budget: %v err=%v; want the first message anyway", len(msgs), err)
	}
}

// The mail reads go through their indexes: a mailbox read, the capacity
// count and the newest-seq check never scan the record, and the idempotency
// lookup finds a key through the sender's index. Each case is the SQL the
// store runs; SQLite's plan does not depend on the data here (the store runs
// no ANALYZE), so an empty store shows the plan a large one gets.
func TestMailReadsUseTheirIndexes(t *testing.T) {
	s := newStore(t)
	for _, c := range []struct {
		name string
		q    string
		args []any
		want []string
	}{
		{"idempotency lookup", `SELECT seq, json_extract(data, '$.id'), json_extract(data, '$.request_hash')
			FROM events WHERE kind = ? AND json_extract(data, '$.mail.from') = ? AND json_extract(data, '$.idempotency_key') = ? ORDER BY seq LIMIT 1`,
			[]any{"mail.sent", "pax_x", "k"}, []string{"USING INDEX mail_idempotency (<expr>=? AND <expr>=?)"}},
		{"unread count", `SELECT count(*), coalesce(sum(length(CAST(json_extract(data, '$.mail.body') AS BLOB))), 0)
		FROM events WHERE kind = ? AND json_extract(data, '$.mail.to') = ? AND seq > ?`,
			[]any{"mail.sent", "pax_x", 0}, []string{"USING INDEX mail_to"}},
		{"newest seq", `SELECT max(seq) FROM events WHERE kind = ? AND json_extract(data, '$.mail.to') = ?`,
			[]any{"mail.sent", "pax_x"}, []string{"USING COVERING INDEX mail_to"}},
		{"inbox page", `SELECT seq, data, time FROM events WHERE kind = ? AND json_extract(data, '$.mail.to') = ? AND seq > ?
		ORDER BY seq LIMIT ?`,
			[]any{"mail.sent", "pax_x", 0, 50}, []string{"USING INDEX mail_to"}},
	} {
		plan := strings.Join(planOf(t, s, c.q, c.args...), "\n")
		for _, w := range c.want {
			if !strings.Contains(plan, w) {
				t.Errorf("%s: plan %q lacks %q", c.name, plan, w)
			}
		}
		if m := tableScan.FindString(plan); m != "" {
			t.Errorf("%s: plan %q reads the record end to end (%q)", c.name, plan, m)
		}
	}
}
