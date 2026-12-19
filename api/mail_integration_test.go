//go:build integration

package api

// The mail acceptance tests: two plain HTTP
// clients exchange mail, a managed session participates through its turn
// token alone, mail survives a restart of the service, credentials rotate and
// revoke mid-flight, capacity refuses without deleting, and the byte budget
// pages a backlog without skipping. Every assertion here is a status, a
// fixed string, or a count read from the record; no test waits on the clock.

import (
	"database/sql"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	_ "modernc.org/sqlite"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/ids"
	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/run"
	"github.com/staysup/agentbus/settings"
	"github.com/staysup/agentbus/store"
)

// mailXEnv is a control service for the mail acceptance tests: the record,
// the queue (the participants table) and the settings in ONE folder, so a
// test can stop the service and open it again on the same folder, which is
// what a restart of control is. The grants map, when set, stands in for the
// turn tokens control's runners hold.
type mailXEnv struct {
	dir    string
	grants map[string]run.Grant
	e      *env
	q      *queue.Queue
	st     *store.Store
	db     *settings.DB
	once   sync.Once
}

func openMailX(t *testing.T, dir string, grants map[string]run.Grant) *mailXEnv {
	t.Helper()
	db, err := settings.OpenDB(filepath.Join(dir, settings.DBFile), nil)
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(filepath.Join(dir, "events.db"))
	if err != nil {
		t.Fatal(err)
	}
	q, err := queue.Open(filepath.Join(dir, "jobs.db"), nil, ids.OwnerID(st.Owner()))
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewUnstartedServer(nil)
	_, port, _ := net.SplitHostPort(srv.Listener.Addr().String())
	cfg := Config{Store: st, Keys: keysOf(token), Participants: q, Queue: q, Port: port,
		BaseURL: "http://127.0.0.1:" + port, Settings: db}
	if grants != nil {
		cfg.RunnerTokens = fakeTurns(st, grants)
	}
	a, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	x := &mailXEnv{dir: dir, grants: grants,
		e: &env{srv: srv, api: a, store: st, port: port, q: q}, q: q, st: st, db: db}
	srv.Config.Handler = a
	srv.Start()
	t.Cleanup(x.stop)
	return x
}

func (x *mailXEnv) stop() {
	x.once.Do(func() {
		x.e.srv.Close()
		x.q.Close()
		x.st.Close()
		x.db.Close()
	})
}

// restart stops the service and opens it again on the same folder: the record,
// the participants table and the cursors are the service's durable state, and
// nothing else may be lost by a restart.
func (x *mailXEnv) restart(t *testing.T) *mailXEnv {
	t.Helper()
	x.stop()
	return openMailX(t, x.dir, x.grants)
}

// mailXSession makes a session reference known to the record: the way a real
// session comes to exist is an event naming it, and the mail route admits a
// session-address only a session the record knows.
func mailXSession(t *testing.T, st *store.Store, id string) {
	t.Helper()
	if _, _, err := st.Append(event.Event{ID: "e-mailx-" + id, Kind: event.TurnCompleted, Session: id, Time: time.Now().UTC()}); err != nil {
		t.Fatal(err)
	}
}

// mailXKinds is every record event's kind, oldest first.
func mailXKinds(t *testing.T, st *store.Store) []event.Kind {
	t.Helper()
	recs, err := st.After(0, store.Filter{}, 10000)
	if err != nil {
		t.Fatal(err)
	}
	out := []event.Kind{}
	for _, r := range recs {
		out = append(out, r.Kind)
	}
	return out
}

// mailXCount is how many of the record's events are of one kind.
func mailXCount(t *testing.T, st *store.Store, kind event.Kind) int {
	t.Helper()
	n := 0
	for _, k := range mailXKinds(t, st) {
		if k == kind {
			n++
		}
	}
	return n
}

// mailXNoJobs says the queue holds no job and no on: mail is a capability
// independent of execution, so nothing a mail does may queue work or arm a
// continuation.
func mailXNoJobs(t *testing.T, q *queue.Queue) {
	t.Helper()
	jobs, err := q.List(queue.DefaultTeam, queue.Filter{}, 1000)
	if err != nil {
		t.Fatal(err)
	}
	if len(jobs) != 0 {
		t.Errorf("the queue holds %d jobs; mail must start none", len(jobs))
	}
	ons, err := q.ListOns(queue.DefaultTeam)
	if err != nil {
		t.Fatal(err)
	}
	if len(ons) != 0 {
		t.Errorf("the queue holds %d ons; mail arms none", len(ons))
	}
}

// Two plain HTTP clients: each holds a participant
// credential, they exchange mail, correlate a reply with in_reply_to, and a
// retried send is one message, never two.
func TestMailXPlainClientsExchange(t *testing.T) {
	t.Parallel()
	x := openMailX(t, t.TempDir(), nil)
	credA, a := makePart(t, x.q, "carrie")
	credB, b := makePart(t, x.q, "bruno")

	code, raw := postMail(t, x.e, credA, `{"to":"`+b.ID+`","body":"first","idempotency_key":"x1"}`)
	if code != http.StatusCreated {
		t.Fatalf("send: %d %s", code, raw)
	}
	var first MailReceipt
	decodeMail(t, raw, &first)

	// The response is lost and the client retries the very send: the record
	// answers the retry with the first receipt, and the inbox holds one.
	code, raw = postMail(t, x.e, credA, `{"to":"`+b.ID+`","body":"first","idempotency_key":"x1"}`)
	if code != http.StatusCreated {
		t.Fatalf("retry: %d %s", code, raw)
	}
	var again MailReceipt
	decodeMail(t, raw, &again)
	if again.ID != first.ID || again.Seq != first.Seq {
		t.Errorf("the retry answered %s, want the first receipt %s", again.ID, first.ID)
	}
	code, raw = postMail(t, x.e, credA, `{"to":"`+b.ID+`","body":"different","idempotency_key":"x1"}`)
	if code != http.StatusConflict {
		t.Errorf("the same key with another body: %d %s, want 409", code, raw)
	}

	code, raw = callAs(t, x.e, credB, "GET", "/api/v0/mail", "")
	if code != http.StatusOK {
		t.Fatalf("read: %d %s", code, raw)
	}
	var inbox MailBatch
	decodeMail(t, raw, &inbox)
	if len(inbox.Messages) != 1 || inbox.Messages[0].ID != first.ID {
		t.Fatalf("bruno's inbox: %v, want exactly the first message", inbox.Messages)
	}

	// The reply names the message it answers, and the answerer sees the link.
	code, raw = postMail(t, x.e, credB, `{"to":"`+a.ID+`","body":"back","in_reply_to":"`+first.ID+`"}`)
	if code != http.StatusCreated {
		t.Fatalf("reply: %d %s", code, raw)
	}
	var reply MailReceipt
	decodeMail(t, raw, &reply)
	if reply.Seq <= first.Seq {
		t.Errorf("the reply's seq %d is not after %d", reply.Seq, first.Seq)
	}
	code, raw = callAs(t, x.e, credA, "GET", "/api/v0/mail", "")
	if code != http.StatusOK {
		t.Fatalf("read: %d %s", code, raw)
	}
	inbox = MailBatch{}
	decodeMail(t, raw, &inbox)
	if len(inbox.Messages) != 1 || inbox.Messages[0].InReplyTo != first.ID {
		t.Fatalf("carrie's inbox: %v, want the reply linked to %s", inbox.Messages, first.ID)
	}

	if n := mailXCount(t, x.st, event.MailSent); n != 2 {
		t.Errorf("the record holds %d mail.sent events; want 2", n)
	}
	mailXNoJobs(t, x.q)
}

// The idempotency key is the sender's: the same key from another participant
// is another message, not a replay of the first.
func TestMailXIdempotencyIsSenderScoped(t *testing.T) {
	t.Parallel()
	x := openMailX(t, t.TempDir(), nil)
	credA, a := makePart(t, x.q, "carrie")
	credB, b := makePart(t, x.q, "bruno")

	code, raw := postMail(t, x.e, credA, `{"to":"`+b.ID+`","body":"from a","idempotency_key":"shared"}`)
	if code != http.StatusCreated {
		t.Fatalf("send: %d %s", code, raw)
	}
	var ra MailReceipt
	decodeMail(t, raw, &ra)
	code, raw = postMail(t, x.e, credB, `{"to":"`+a.ID+`","body":"from b","idempotency_key":"shared"}`)
	if code != http.StatusCreated {
		t.Fatalf("send: %d %s", code, raw)
	}
	var rb MailReceipt
	decodeMail(t, raw, &rb)
	if rb.ID == ra.ID {
		t.Errorf("the same key from two senders answered one message id %s", rb.ID)
	}
	for _, tc := range []struct {
		cred string
		want string
	}{
		{credA, rb.ID},
		{credB, ra.ID},
	} {
		code, raw := callAs(t, x.e, tc.cred, "GET", "/api/v0/mail", "")
		if code != http.StatusOK {
			t.Fatalf("read: %d %s", code, raw)
		}
		var inbox MailBatch
		decodeMail(t, raw, &inbox)
		if len(inbox.Messages) != 1 || inbox.Messages[0].ID != tc.want {
			t.Errorf("an inbox holds %v; want exactly %s", inbox.Messages, tc.want)
		}
	}
}

// A managed session participates through configuration alone: its turn
// token, the one control
// mints for a running turn, lists the mail tools with no MCP change, reads
// and answers mail addressed to its session, and every one of those steps
// creates no job and arms no on. An unsolicited message to the session
// starts no turn.
func TestMailXManagedSession(t *testing.T) {
	t.Parallel()
	const sess = "s-mailx"
	x := openMailX(t, t.TempDir(), map[string]run.Grant{
		"tok-mailx": {Session: sess, Turn: "t-mailx", Root: sess},
	})
	mailXSession(t, x.st, sess)
	credB, b := makePart(t, x.q, "bruno")

	// The turn token's discovery lists the four mail tools; nothing else of
	// the mail surface changes, and the token holds no other mail tool.
	code, raw := mcpCall(t, x.e, "tok-mailx", "tools/list", "")
	if code != http.StatusOK {
		t.Fatalf("tools/list: %d %s", code, raw)
	}
	var listed struct {
		Result struct {
			Tools []struct {
				Name string `json:"name"`
			} `json:"tools"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(raw), &listed); err != nil {
		t.Fatal(err)
	}
	names := []string{}
	for _, tool := range listed.Result.Tools {
		names = append(names, tool.Name)
	}
	for _, want := range []string{"list_participants", "send_mail", "read_mail", "set_mail_cursor"} {
		if !slices.Contains(names, want) {
			t.Errorf("a turn token's tools list lacks %s: %v", want, names)
		}
	}

	// A person's message to the session lands in its mailbox with no job, no
	// on and no turn of its own: mail to a session is a letter, never a run.
	code, raw = callAs(t, x.e, token, "POST", "/api/v0/mail", `{"to":"`+sess+`","body":"hello session"}`)
	if code != http.StatusCreated {
		t.Fatalf("send to the session: %d %s", code, raw)
	}
	mailXNoJobs(t, x.q)
	// The record holds the session event, the discovery note and the one
	// mail: a turn.started among them would mean mail started a turn.
	kinds := mailXKinds(t, x.st)
	slices.Sort(kinds)
	if want := []event.Kind{event.MailSent, event.ToolsListed, event.TurnCompleted}; !slices.Equal(kinds, want) {
		t.Errorf("the record holds %v; want exactly %v, and no turn among them", kinds, want)
	}

	// The session reads its own mail with its turn token, and answers a
	// participant; the answer names the session as its sender.
	code, raw = callAs(t, x.e, "tok-mailx", "GET", "/api/v0/mail", "")
	if code != http.StatusOK {
		t.Fatalf("the session's read: %d %s", code, raw)
	}
	var inbox MailBatch
	decodeMail(t, raw, &inbox)
	if len(inbox.Messages) != 1 || inbox.Messages[0].Body != "hello session" {
		t.Fatalf("the session's inbox: %v", inbox.Messages)
	}
	code, raw = callAs(t, x.e, "tok-mailx", "POST", "/api/v0/mail", `{"to":"`+b.ID+`","body":"hi bruno"}`)
	if code != http.StatusCreated {
		t.Fatalf("the session's answer: %d %s", code, raw)
	}
	code, raw = callAs(t, x.e, credB, "GET", "/api/v0/mail", "")
	if code != http.StatusOK {
		t.Fatalf("read: %d %s", code, raw)
	}
	inbox = MailBatch{}
	decodeMail(t, raw, &inbox)
	if len(inbox.Messages) != 1 || inbox.Messages[0].From != sess || inbox.Messages[0].FromName != "" {
		t.Fatalf("bruno's inbox: %v; want one message from %s", inbox.Messages, sess)
	}

	// Still no job and no on after the whole exchange.
	mailXNoJobs(t, x.q)
}

// A participant that was away keeps its mail: everything sent while it was
// offline is waiting, in order, when it comes back.
func TestMailXOfflineAccumulation(t *testing.T) {
	t.Parallel()
	x := openMailX(t, t.TempDir(), nil)
	credA, a := makePart(t, x.q, "carrie")
	credB, _ := makePart(t, x.q, "bruno")

	for i, body := range []string{"one", "two", "three"} {
		code, raw := postMail(t, x.e, credB, `{"to":"`+a.ID+`","body":"`+body+`","idempotency_key":"off-`+itoa(int64(i))+`"}`)
		if code != http.StatusCreated {
			t.Fatalf("send %d: %d %s", i, code, raw)
		}
	}
	code, raw := callAs(t, x.e, credA, "GET", "/api/v0/mail", "")
	if code != http.StatusOK {
		t.Fatalf("read: %d %s", code, raw)
	}
	var inbox MailBatch
	decodeMail(t, raw, &inbox)
	if len(inbox.Messages) != 3 {
		t.Fatalf("the mailbox holds %d messages; want the 3 sent while it was away", len(inbox.Messages))
	}
	for i, m := range inbox.Messages {
		want := []string{"one", "two", "three"}[i]
		if m.Body != want {
			t.Errorf("message %d is %q; want %q, in order", i, m.Body, want)
		}
	}
}

// The record is the durable state: a restart of the service loses neither the
// mail nor the cursors nor the credentials.
func TestMailXRestartDurability(t *testing.T) {
	t.Parallel()
	x := openMailX(t, t.TempDir(), nil)
	cred, p := makePart(t, x.q, "carrie")

	code, raw := postMail(t, x.e, cred, `{"to":"`+p.ID+`","body":"durable"}`)
	if code != http.StatusCreated {
		t.Fatalf("send: %d %s", code, raw)
	}
	var first MailReceipt
	decodeMail(t, raw, &first)
	for i := 0; i < 2; i++ {
		if code, raw := postMail(t, x.e, cred, `{"to":"`+p.ID+`","body":"later"}`); code != http.StatusCreated {
			t.Fatalf("send: %d %s", code, raw)
		}
	}

	// Ack the first message, so the cursor is part of what must survive.
	if code, raw := callAs(t, x.e, cred, "POST", "/api/v0/mail/cursor", `{"cursor":`+itoa(first.Seq)+`}`); code != http.StatusOK {
		t.Fatalf("ack: %d %s", code, raw)
	}

	x = x.restart(t)
	code, raw = callAs(t, x.e, cred, "GET", "/api/v0/mail", "")
	if code != http.StatusOK {
		t.Fatalf("read after the restart: %d %s", code, raw)
	}
	var inbox MailBatch
	decodeMail(t, raw, &inbox)
	if len(inbox.Messages) != 2 || inbox.Messages[0].Body != "later" || inbox.Messages[1].Body != "later" {
		t.Fatalf("after the restart the mailbox holds %v; want the 2 unacked", inbox.Messages)
	}
	if inbox.Cursor <= first.Seq {
		t.Errorf("the read answered the cursor %d; want the seq of its last message, past the ack %d", inbox.Cursor, first.Seq)
	}
	// The ack itself survived the restart: the stored cursor is where it was.
	if got, err := x.st.MailCursor(p.ID); err != nil || got != first.Seq {
		t.Fatalf("the stored cursor after the restart is %d (err %v); want %d", got, err, first.Seq)
	}
	// The roster still names the participant: the credentials table survived.
	code, raw = callAs(t, x.e, cred, "GET", "/api/v0/participants", "")
	if code != http.StatusOK {
		t.Fatalf("list after the restart: %d %s", code, raw)
	}
	var roster ParticipantList
	decodeMail(t, raw, &roster)
	if !slices.ContainsFunc(roster.Participants, func(q ParticipantPeer) bool { return q.ID == p.ID }) {
		t.Errorf("the roster after the restart lacks %s: %v", p.ID, roster.Participants)
	}
}

// A credential revoked mid-session: a request already past the door finishes
// and leaves no partial state, and the next call is 401 with the one wording.
func TestMailXCredentialRevokedMidSession(t *testing.T) {
	t.Parallel()
	x := openMailX(t, t.TempDir(), nil)
	credA, a := makePart(t, x.q, "carrie")
	credB, b := makePart(t, x.q, "bruno")

	// The send passes the door, and its participant is revoked in the gap
	// before its handler runs: a participant's write is not gated on liveness
	// (its callerRef is empty), so the request completes as it started.
	rec := serveHooked(t, x.e, credA, "POST", "/api/v0/mail",
		`{"to":"`+b.ID+`","body":"in flight","idempotency_key":"race"}`, nil,
		func() {
			if _, err := x.q.RevokeParticipant(queue.DefaultTeam, a.ID, time.Now()); err != nil {
				t.Fatal(err)
			}
		})
	if rec.Code != http.StatusCreated {
		t.Fatalf("the in-flight send: %d %s, want 201", rec.Code, rec.Body.String())
	}
	var sent MailReceipt
	if err := json.Unmarshal(rec.Body.Bytes(), &sent); err != nil {
		t.Fatal(err)
	}

	// The revoked credential answers nothing, with the one 401 wording.
	for method, path := range map[string]string{
		"POST": "/api/v0/mail",
		"GET":  "/api/v0/mail",
	} {
		code, raw := callAs(t, x.e, credA, method, path, `{"to":"`+b.ID+`","body":"x"}`)
		if code != http.StatusUnauthorized || !strings.Contains(raw, "a valid bearer token is required") {
			t.Errorf("%s %s after the revoke: %d %s, want 401 with the one wording", method, path, code, raw)
		}
	}

	// No partial state: the record holds the one mail.sent the in-flight send
	// committed, and it arrived whole in the addressee's mailbox.
	if n := mailXCount(t, x.st, event.MailSent); n != 1 {
		t.Errorf("the record holds %d mail.sent events; want the 1 the in-flight send committed", n)
	}
	code, raw := callAs(t, x.e, credB, "GET", "/api/v0/mail", "")
	if code != http.StatusOK {
		t.Fatalf("read: %d %s", code, raw)
	}
	var inbox MailBatch
	decodeMail(t, raw, &inbox)
	if len(inbox.Messages) != 1 || inbox.Messages[0].ID != sent.ID || inbox.Messages[0].From != a.ID {
		t.Errorf("bruno's inbox: %v; want exactly the in-flight message %v from %s", inbox.Messages, sent, a.ID)
	}
}

// A full mailbox refuses new mail and deletes nothing unread; reading and
// acking frees space again, so the unread backlog never bricks the mailbox
// and the unread backlog never lets a send through.
func TestMailXCapacityRefusesAndDeletesNothing(t *testing.T) {
	t.Parallel()
	x := openMailX(t, t.TempDir(), nil)
	cred, p := makePart(t, x.q, "carrie")

	accepted := 0
	full := false
	for i := 0; i < mailUnreadCap+10 && !full; i++ {
		code, raw := postMail(t, x.e, cred, `{"to":"`+p.ID+`","body":"fill"}`)
		switch code {
		case http.StatusCreated:
			accepted++
		case http.StatusServiceUnavailable:
			if !strings.Contains(raw, mailFull) {
				t.Fatalf("the refusal: %d %s, want 503 with %q", code, raw, mailFull)
			}
			full = true
		default:
			t.Fatalf("send %d: %d %s", i, code, raw)
		}
	}
	if !full || accepted != mailUnreadCap {
		t.Fatalf("accepted %d messages and full=%v; want %d accepted and the next refused", accepted, full, mailUnreadCap)
	}

	// The unread backlog is all still there: nothing was deleted to make room.
	code, raw := callAs(t, x.e, cred, "GET", "/api/v0/mail?limit=100", "")
	if code != http.StatusOK {
		t.Fatalf("read: %d %s", code, raw)
	}
	var page MailBatch
	decodeMail(t, raw, &page)
	if len(page.Messages) != 100 {
		t.Fatalf("the first page holds %d messages; want 100 of the backlog", len(page.Messages))
	}
	last := page.Cursor
	total := len(page.Messages)
	for {
		code, raw := callAs(t, x.e, cred, "GET", "/api/v0/mail?after="+itoa(last), "")
		if code != http.StatusOK {
			t.Fatalf("read: %d %s", code, raw)
		}
		page = MailBatch{}
		decodeMail(t, raw, &page)
		if len(page.Messages) == 0 {
			break
		}
		total += len(page.Messages)
		last = page.Cursor
	}
	if total != accepted {
		t.Fatalf("the record holds %d unread messages; want the %d admitted", total, accepted)
	}

	// Acking the whole backlog frees space: the next send is admitted, and
	// the acked mail is gone from the unread only.
	if code, raw := callAs(t, x.e, cred, "POST", "/api/v0/mail/cursor", `{"cursor":`+itoa(last)+`}`); code != http.StatusOK {
		t.Fatalf("ack: %d %s", code, raw)
	}
	if code, raw := postMail(t, x.e, cred, `{"to":"`+p.ID+`","body":"after the ack"}`); code != http.StatusCreated {
		t.Fatalf("the send after the ack: %d %s", code, raw)
	}
}

// The read budget pages a big backlog without skipping or repeating a
// message: what a page stops at, the next page's after continues from, and
// the record holds every message throughout.
func TestMailXBudgetPagesWithoutSkipping(t *testing.T) {
	t.Parallel()
	x := openMailX(t, t.TempDir(), nil)
	cred, p := makePart(t, x.q, "carrie")

	const count = 20
	body := strings.Repeat("b", store.MaxMailBody)
	for i := 0; i < count; i++ {
		if code, raw := postMail(t, x.e, cred, `{"to":"`+p.ID+`","body":"`+body+`"}`); code != http.StatusCreated {
			t.Fatalf("send %d: %d %s", i, code, raw)
		}
	}
	after := int64(0)
	got := []string{}
	pages := 0
	for {
		code, raw := callAs(t, x.e, cred, "GET", "/api/v0/mail?after="+itoa(after), "")
		if code != http.StatusOK {
			t.Fatalf("read: %d %s", code, raw)
		}
		var batch MailBatch
		decodeMail(t, raw, &batch)
		if len(batch.Messages) == 0 {
			break
		}
		pages++
		for _, m := range batch.Messages {
			got = append(got, m.Body)
		}
		if batch.Cursor <= after {
			t.Fatalf("the cursor %d did not move past %d", batch.Cursor, after)
		}
		after = batch.Cursor
		if pages > count {
			t.Fatalf("more pages than messages; the budget never completes")
		}
	}
	if pages < 2 {
		t.Errorf("the %d messages of %d bytes came in %d page(s); the budget must stop a page short", count, store.MaxMailBody, pages)
	}
	if len(got) != count {
		t.Fatalf("paging gathered %d messages; want all %d, in order, none skipped", len(got), count)
	}
	for i, b := range got {
		if b != body {
			t.Fatalf("message %d is not the one sent", i)
		}
	}
}

// The MCP transport grants nothing itself: a participant's discovery lists
// exactly the four mail tools, and a call of a registry tool it was never
// shown is refused by the route it names, with the error that route answers
// over HTTP. The person route sweep says the same of the HTTP door.
func TestMailXParticipantTransportSweep(t *testing.T) {
	t.Parallel()
	x := openMailX(t, t.TempDir(), nil)
	cred, _ := makePart(t, x.q, "carrie")

	// Compared as a set: the registry's order is its own, and the
	// assertion is about membership, never about a listing order.
	names := toolNames(t, x.e, cred)
	want := []string{"list_participants", "read_mail", "send_mail", "set_mail_cursor"}
	got := slices.Clone(names)
	slices.Sort(want)
	slices.Sort(got)
	if !slices.Equal(got, want) {
		t.Errorf("a participant's tools list is %v; want exactly the mail tools, as a set", names)
	}
	isErr, text := callText(t, x.e, cred, "call_api", `{"method":"GET","path":"/api/v0/keys"}`)
	if !isErr || !strings.Contains(text, "HTTP 403") || !strings.Contains(text, turnWriteRefused) {
		t.Errorf("a participant called call_api on a person route: isErr=%v text=%q; want the route's own refusal", isErr, text)
	}

	// The HTTP door refuses the same calls in the same wording: the person's
	// routes and the turn's, both past a participant's ActMail alone.
	for method, path := range map[string]string{
		"GET":  "/api/v0/keys",
		"POST": "/api/v0/turns",
	} {
		b := ""
		if method == "POST" {
			b = `{"session":"s-mailx","prompt":"x"}`
		}
		code, raw := callAs(t, x.e, cred, method, path, b)
		if code != http.StatusForbidden || !strings.Contains(raw, turnWriteRefused) {
			t.Errorf("%s %s as a participant: %d %s; want 403 with the refusal", method, path, code, raw)
		}
	}
}

// A participant drives the whole mail flow over MCP alone: send_mail, the
// addressee's read_mail and its set_mail_cursor, each answered with the
// route's own reply -- and none of them starts a turn, queues a job or arms
// an on: mail stays a capability independent of execution over this door
// too.
func TestMailXMCPFlow(t *testing.T) {
	t.Parallel()
	x := openMailX(t, t.TempDir(), nil)
	credA, a := makePart(t, x.q, "carrie")
	credB, b := makePart(t, x.q, "bruno")

	if code, raw := mcpCall(t, x.e, credA, "tools/list", ""); code != http.StatusOK {
		t.Fatalf("tools/list: %d %s", code, raw)
	}
	isErr, text := callText(t, x.e, credA, "send_mail", `{"to":"`+b.ID+`","body":"hello over mcp","idempotency_key":"mcp-1"}`)
	if isErr {
		t.Fatalf("send_mail: %s", text)
	}
	var receipt MailReceipt
	decodeMail(t, text, &receipt)
	if !strings.HasPrefix(receipt.ID, "em_") || receipt.Seq == 0 {
		t.Fatalf("the receipt: %s", text)
	}

	isErr, text = callText(t, x.e, credB, "read_mail", `{}`)
	if isErr {
		t.Fatalf("read_mail: %s", text)
	}
	var batch MailBatch
	decodeMail(t, text, &batch)
	if len(batch.Messages) != 1 || batch.Messages[0].Body != "hello over mcp" || batch.Messages[0].From != a.ID {
		t.Fatalf("the inbox: %s", text)
	}

	isErr, text = callText(t, x.e, credB, "set_mail_cursor", `{"cursor":`+itoa(batch.Cursor)+`}`)
	if isErr {
		t.Fatalf("set_mail_cursor: %s", text)
	}
	var ack MailCursorReply
	decodeMail(t, text, &ack)
	if ack.Cursor != batch.Cursor {
		t.Fatalf("the ack: %s; want cursor %d", text, batch.Cursor)
	}

	mailXNoJobs(t, x.q)
	kinds := mailXKinds(t, x.st)
	slices.Sort(kinds)
	if want := []event.Kind{event.MailSent}; !slices.Equal(kinds, want) {
		t.Errorf("the record holds %v; want exactly %v, and no turn among them", kinds, want)
	}
}

// The MCP door refuses exactly what HTTP refuses, in the same fixed wording:
// a participant cannot start a managed run through call_api, cannot address a
// session its scope does not authorize, and a turn token cannot address a
// session outside its own authority.
func TestMailXMCPRefusals(t *testing.T) {
	t.Parallel()
	const sess, other = "s-mailx", "s-mailx-other"
	x := openMailX(t, t.TempDir(), map[string]run.Grant{
		"tok-mailx": {Session: sess, Turn: "t-mailx", Root: sess},
	})
	mailXSession(t, x.st, sess)
	mailXSession(t, x.st, other)
	credA, _ := makePart(t, x.q, "carrie")

	isErr, text := callText(t, x.e, credA, "call_api", `{"method":"POST","path":"/api/v0/turns","body":{"session":"`+other+`","prompt":"x"}}`)
	if !isErr || !strings.Contains(text, "403") || !strings.Contains(text, turnWriteRefused) {
		t.Errorf("a participant started a run through call_api: isErr=%v text=%q", isErr, text)
	}

	isErr, text = callText(t, x.e, credA, "send_mail", `{"to":"`+sess+`","body":"out of scope"}`)
	if !isErr || !strings.Contains(text, "403") || !strings.Contains(text, participantScope) {
		t.Errorf("a participant mailed an unscoped session: isErr=%v text=%q", isErr, text)
	}

	isErr, text = callText(t, x.e, "tok-mailx", "send_mail", `{"to":"`+other+`","body":"out of the tree"}`)
	if !isErr || !strings.Contains(text, "403") || !strings.Contains(text, turnSessionRefused) {
		t.Errorf("a turn token mailed outside its authority: isErr=%v text=%q", isErr, text)
	}

	mailXNoJobs(t, x.q)
	if n := mailXCount(t, x.st, event.MailSent); n != 0 {
		t.Errorf("the record holds %d mail; every refusal must store none", n)
	}
}

// The encoded boundary, over HTTP: a body at exactly the limit whose bytes
// JSON must escape (control characters and quotes) is admitted and comes back
// byte for byte -- its escaped form is up to six times its size on the wire,
// and the request limit allows for that -- while one byte past the limit is
// refused in the fixed wording, never cut or rejected as too large.
func TestMailXBoundaryBody(t *testing.T) {
	t.Parallel()
	x := openMailX(t, t.TempDir(), nil)
	credA, a := makePart(t, x.q, "carrie")
	credB, b := makePart(t, x.q, "bruno")

	body := strings.Repeat(string(rune(1)), store.MaxMailBody/2) + strings.Repeat(`"`, store.MaxMailBody/2)
	if len(body) != store.MaxMailBody {
		t.Fatalf("the test body is %d bytes; want %d", len(body), store.MaxMailBody)
	}
	req, err := json.Marshal(map[string]string{"to": b.ID, "body": body})
	if err != nil {
		t.Fatal(err)
	}
	code, raw := postMail(t, x.e, credA, string(req))
	if code != http.StatusCreated {
		t.Fatalf("the limit body: %d %s; want 201", code, raw)
	}
	code, raw = callAs(t, x.e, credB, "GET", "/api/v0/mail", "")
	if code != http.StatusOK {
		t.Fatalf("read: %d %s", code, raw)
	}
	var batch MailBatch
	decodeMail(t, raw, &batch)
	if len(batch.Messages) != 1 || batch.Messages[0].Body != body {
		t.Fatalf("the round trip changed the body: %v", batch.Messages)
	}
	if batch.Messages[0].From != a.ID {
		t.Fatalf("the provenance: %v", batch.Messages[0])
	}

	req, _ = json.Marshal(map[string]string{"to": b.ID, "body": body + "x"})
	code, raw = postMail(t, x.e, credA, string(req))
	if code != http.StatusBadRequest || !strings.Contains(raw, mailBodyShape) {
		t.Fatalf("the body one byte past the limit: %d %s; want 400 %q", code, raw, mailBodyShape)
	}
}

// The read budget over MCP with escape-heavy bodies: a body whose bytes JSON
// must escape serializes at up to six times its size, and the budget counts
// those serialized bytes -- the batch as the API answers it, before the MCP
// transport encodes that answer as text. Paging the mailbox through the MCP
// door returns every message intact, none skipped and none served twice,
// each page's cursor at its last message's seq, and the budget cuts the
// pages short rather than answering one oversized batch.
func TestMailXMCPBudgetPagesEscapeHeavy(t *testing.T) {
	t.Parallel()
	x := openMailX(t, t.TempDir(), nil)
	credA, _ := makePart(t, x.q, "carrie")
	credB, b := makePart(t, x.q, "bruno")

	const count = 6
	body := strings.Repeat(string(rune(1)), store.MaxMailBody/2) + strings.Repeat(`"`, store.MaxMailBody/2)
	for i := 0; i < count; i++ {
		req, err := json.Marshal(map[string]string{"to": b.ID, "body": body,
			"idempotency_key": "esc-" + itoa(int64(i))})
		if err != nil {
			t.Fatal(err)
		}
		if isErr, text := callText(t, x.e, credA, "send_mail", string(req)); isErr {
			t.Fatalf("send %d: %s", i, text)
		}
	}

	after := int64(0)
	seqs := []int64{}
	pages := 0
	for {
		isErr, text := callText(t, x.e, credB, "read_mail", `{"after":`+itoa(after)+`}`)
		if isErr {
			t.Fatalf("read after %d: %s", after, text)
		}
		var batch MailBatch
		decodeMail(t, text, &batch)
		if len(batch.Messages) == 0 {
			break
		}
		pages++
		last := batch.Messages[len(batch.Messages)-1]
		if batch.Cursor != last.Seq {
			t.Fatalf("the page's cursor %d is not its last message's seq %d", batch.Cursor, last.Seq)
		}
		for _, m := range batch.Messages {
			if m.Body != body {
				t.Fatalf("message %d came back changed: %d bytes", m.Seq, len(m.Body))
			}
			seqs = append(seqs, m.Seq)
		}
		after = batch.Cursor
		if pages > count {
			t.Fatalf("more pages than messages; the budget never completes")
		}
	}
	if pages < 2 {
		t.Errorf("the %d escape-heavy messages came in %d page(s); the budget must stop a page short", count, pages)
	}
	if len(seqs) != count {
		t.Fatalf("paging gathered %d messages; want all %d", len(seqs), count)
	}
	for i := 1; i < len(seqs); i++ {
		if seqs[i] <= seqs[i-1] {
			t.Fatalf("the seqs %v do not increase: a message was skipped or served twice", seqs)
		}
	}
	mailXNoJobs(t, x.q)
}

// Admission at the mailbox capacity, concurrently: senders racing for the
// last places are admitted exactly to the bound, the refusals are all the
// fixed 503, and the record holds exactly the admitted messages -- no
// over-admission past the bound, none lost to a race.
func TestMailXConcurrentAdmission(t *testing.T) {
	t.Parallel()
	x := openMailX(t, t.TempDir(), nil)
	credA, _ := makePart(t, x.q, "carrie")
	_, b := makePart(t, x.q, "bruno")

	const workers, per = 4, mailUnreadCap/4 + 10
	var wg sync.WaitGroup
	var mu sync.Mutex
	accepted, refused := 0, 0
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			for i := 0; i < per; i++ {
				req, _ := json.Marshal(map[string]string{"to": b.ID, "body": "fill",
					"idempotency_key": "k-" + itoa(int64(w)) + "-" + itoa(int64(i))})
				code, raw := postMail(t, x.e, credA, string(req))
				mu.Lock()
				switch code {
				case http.StatusCreated:
					accepted++
				case http.StatusServiceUnavailable:
					if !strings.Contains(raw, mailFull) {
						t.Errorf("the refusal: %d %s, want 503 with %q", code, raw, mailFull)
					}
					refused++
				default:
					t.Errorf("send %d/%d: %d %s", w, i, code, raw)
				}
				mu.Unlock()
			}
		}(w)
	}
	wg.Wait()
	if accepted != mailUnreadCap {
		t.Fatalf("accepted %d under the race; want exactly %d", accepted, mailUnreadCap)
	}
	if refused != workers*per-mailUnreadCap {
		t.Fatalf("refused %d; want %d", refused, workers*per-mailUnreadCap)
	}
	if n := mailXCount(t, x.st, event.MailSent); n != mailUnreadCap {
		t.Fatalf("the record holds %d mail; want the %d admitted", n, mailUnreadCap)
	}
	mailXNoJobs(t, x.q)
}

// A cursor stored against another store file refuses every read and every
// ack of that mailbox, over HTTP and with an explicit after included: a
// snapshot's seq is another store's seq, so the store is refused fail closed
// and never silently restarted from zero.
func TestMailXForeignCursorRefusesReadsAndAcks(t *testing.T) {
	t.Parallel()
	x := openMailX(t, t.TempDir(), nil)
	credA, _ := makePart(t, x.q, "carrie")
	credB, b := makePart(t, x.q, "bruno")

	if code, raw := postMail(t, x.e, credA, `{"to":"`+b.ID+`","body":"hello"}`); code != http.StatusCreated {
		t.Fatalf("send: %d %s", code, raw)
	}
	code, raw := callAs(t, x.e, credB, "POST", "/api/v0/mail/cursor", `{"cursor":1}`)
	if code != http.StatusOK {
		t.Fatalf("ack: %d %s", code, raw)
	}

	// The row now says this store; make it say another one's, the way a
	// cursor carried over from a different record file would.
	x.stop()
	rawDB, err := sql.Open("sqlite", filepath.Join(x.dir, "events.db"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := rawDB.Exec(`UPDATE mail_cursors SET store = ? WHERE participant = ?`, "a-store-that-is-not-this", b.ID); err != nil {
		t.Fatal(err)
	}
	rawDB.Close()
	x = openMailX(t, x.dir, nil)

	for _, tc := range []struct{ method, path, body string }{
		{"GET", "/api/v0/mail", ""},
		{"GET", "/api/v0/mail?after=0", ""},
		{"POST", "/api/v0/mail/cursor", `{"cursor":0}`},
		{"POST", "/api/v0/mail/cursor", `{"cursor":1}`},
	} {
		code, raw := callAs(t, x.e, credB, tc.method, tc.path, tc.body)
		if code != http.StatusConflict || !strings.Contains(raw, "the cursor belongs to another store") {
			t.Errorf("%s %s: %d %s; want 409 with the mismatch wording", tc.method, tc.path, code, raw)
		}
	}

	// A send into that mailbox reads its cursor in the appending
	// transaction too: the same 409, and nothing appended -- the record
	// still holds the one message sent before the cursor went foreign.
	if code, raw := postMail(t, x.e, credA, `{"to":"`+b.ID+`","body":"again"}`); code != http.StatusConflict || !strings.Contains(raw, "the cursor belongs to another store") {
		t.Errorf("send into a foreign-cursor mailbox: %d %s; want 409 with the mismatch wording", code, raw)
	}
	if n := mailXCount(t, x.st, event.MailSent); n != 1 {
		t.Errorf("record holds %d mail.sent; want 1: a refused send appended nothing", n)
	}
}
