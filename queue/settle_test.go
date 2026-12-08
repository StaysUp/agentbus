package queue

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"testing"

	"github.com/staysup/agentbus/ids"
)

// sessionRig is one session of control's queue, its status worked out by the
// queue's own start and end numbers (watchstatus.go settle).
type sessionRig struct {
	t       *testing.T
	q       *Queue
	r       Runner
	session string
	first   Job
	floor   int64 // the highest end number the status has stood on
}

func newSessionRig(t *testing.T) *sessionRig {
	t.Helper()
	q, _ := open(t)
	s := &sessionRig{t: t, q: q, r: runner(t, q, 5)}
	first, _, err := q.Create(DefaultTeam, KindTurn, "", Spec{Harness: "claude", Folder: "/x", Isolate: true, Prompt: "hi"}, Links{})
	if err != nil {
		t.Fatal(err)
	}
	s.first, s.session = first, first.Session
	// The session's copy is kept, so it takes more turns (reportRig.keep).
	if _, err := q.db.Exec(`INSERT INTO copies(id, team, runner, kind, folder, created) VALUES(?,?,?,?,?,0)`,
		s.session, DefaultTeam, s.r.ID, "overlay", "/x"); err != nil {
		t.Fatal(err)
	}
	return s
}

// ask queues another request of the session, with links.
func (s *sessionRig) ask(links Links) Job {
	s.t.Helper()
	j, _, err := s.q.Create(DefaultTeam, KindTurn, "", Spec{Harness: "claude", Folder: "/x", Isolate: true, Session: ids.SessionID(s.session), Prompt: "again"}, links)
	if err != nil {
		s.t.Fatal(err)
	}
	return j
}

// run has the runner take j and start it.
func (s *sessionRig) run(j Job) Attempt {
	s.t.Helper()
	got, a := take(s.t, s.q, s.r)
	if got.ID != j.ID {
		s.t.Fatalf("took %s, want %s", got.ID, j.ID)
	}
	if _, _, err := s.q.Start(s.r.ID, a.ID, a.Number, lease); err != nil {
		s.t.Fatal(err)
	}
	return a
}

// end ends attempt a with status.
func (s *sessionRig) end(a Attempt, status string) {
	s.t.Helper()
	if _, err := s.q.End(s.r.ID, a.ID, a.Number, Finish{Status: status,
		Result: json.RawMessage(`{"session":"` + s.session + `","state":"` + status + `"}`)}); err != nil {
		s.t.Fatal(err)
	}
}

// stop stops j while it is queued.
func (s *sessionRig) stop(j Job) {
	s.t.Helper()
	if _, err := s.q.Cancel(DefaultTeam, j.ID); err != nil {
		s.t.Fatal(err)
	}
}

// answer has j's agent say answered.
func (s *sessionRig) answer(j Job) {
	s.t.Helper()
	if _, _, err := s.q.SetStatus(DefaultTeam, s.session, j.Turn, statusAnswered, &By{Kind: "agent", Session: s.session, Turn: j.Turn}, AnyStatus); err != nil {
		s.t.Fatal(err)
	}
}

// approval records a call of j held (decided false) or answered.
func (s *sessionRig) approval(j Job, id string, decided bool) {
	s.t.Helper()
	if err := s.q.tx(func(tx *sql.Tx) error { return s.q.approval(tx, DefaultTeam, j.Turn, id, decided) }); err != nil {
		s.t.Fatal(err)
	}
}

// want checks the session's status and the turn it is tied to.
func (s *sessionRig) want(status string, turn string) {
	s.t.Helper()
	got, err := s.q.SessionStatus(DefaultTeam, s.session)
	if err != nil {
		s.t.Fatal(err)
	}
	if got.Status != status || got.Turn != turn {
		s.t.Fatalf("status %q of %q, want %q of %q", got.Status, got.Turn, status, turn)
	}
	s.forward(got)
}

// forward checks the status only moves forward: the end number of the turn it
// stands on, once that turn has ended, is never below one it stood on before.
func (s *sessionRig) forward(got SessionStatus) {
	s.t.Helper()
	var n sql.NullInt64
	if err := s.q.db.QueryRow(`SELECT end_seq FROM jobs WHERE session = ? AND turn = ?`, s.session, got.Turn).Scan(&n); err != nil && err != sql.ErrNoRows {
		s.t.Fatal(err)
	}
	if !n.Valid {
		return
	}
	if n.Int64 < s.floor {
		s.t.Fatalf("status moved back: it stands on end %d, after %d", n.Int64, s.floor)
	}
	s.floor = n.Int64
}

// changes is how many status changes the session has.
func (s *sessionRig) changes() int {
	s.t.Helper()
	var n int
	if err := s.q.db.QueryRow(`SELECT COUNT(*) FROM status_changes WHERE session = ?`, s.session).Scan(&n); err != nil {
		s.t.Fatal(err)
	}
	return n
}

var resultLinks = Links{ResultOf: &ResultOf{Job: "job_work", Session: "s_work", Turn: "t_work"}}

// Each earlier finding on which turn a session's status is settled by, held
// against the queue's numbers. A finding the record's order made possible is
// tested by the order of queue operations that produced it.
func TestSettleEarlierFindings(t *testing.T) {
	for _, tc := range []struct {
		name string
		run  func(s *sessionRig) (status, turn string)
	}{
		// Codex review t_e44bc0d85b07717f, P1, scenario A: a newer request
		// is stopped while queued, then the running turn ends quietly.
		{"newer request stopped before the running turn ends", func(s *sessionRig) (string, string) {
			a := s.run(s.first)
			newer := s.ask(Links{})
			s.stop(newer)
			s.want(statusWorking, s.first.Turn) // the running turn still holds it
			s.end(a, Finished)
			return statusInputRequired, s.first.Turn
		}},
		// The same review, scenario B: the newer of two queued requests is
		// stopped, then the older runs and ends quietly.
		{"older request starts after a newer stop", func(s *sessionRig) (string, string) {
			a := s.run(s.first)
			s.end(a, Finished)
			older, newer := s.ask(Links{}), s.ask(Links{})
			s.stop(newer)
			s.want(statusStopped, newer.Turn)
			b := s.run(older)
			s.end(b, Finished)
			return statusInputRequired, older.Turn
		}},
		// The same review, scenario C, and Codex review t_924bacbfe6696a82,
		// P1: the older request is stopped, the newer runs and ends.
		{"older request stopped, newer runs", func(s *sessionRig) (string, string) {
			newer := s.ask(Links{})
			s.stop(s.first)
			s.want(statusStopped, s.first.Turn) // its end counts like any other
			a := s.run(newer)
			s.end(a, Finished)
			return statusInputRequired, newer.Turn
		}},
		// TestStatusLateQueuedStopKeepsNewerRequest: an older queued
		// request's stop does not overwrite the running turn's working.
		{"older queued stop keeps the running turn", func(s *sessionRig) (string, string) {
			a := s.run(s.first)
			older, newest := s.ask(Links{}), s.ask(Links{})
			s.stop(older)
			s.want(statusWorking, s.first.Turn)
			s.end(a, Finished) // the newest request still waits: nothing yet
			s.want(statusWorking, s.first.Turn)
			s.stop(newest)
			return statusStopped, newest.Turn
		}},
		// Review t_1eefeda96af22a71, item 1: an answer a result turn carried
		// was told when set; the result turn's end changes nothing.
		{"answer carried by a result turn", func(s *sessionRig) (string, string) {
			a := s.run(s.first)
			s.answer(s.first)
			s.end(a, Finished)
			res := s.ask(resultLinks)
			b := s.run(res)
			s.want(statusAnswered, s.first.Turn)
			s.end(b, Finished)
			return statusAnswered, s.first.Turn
		}},
		// Codex review t_2bd9562200c6a6bd, P1, first form: an earlier answer
		// does not hide a new request that fails as it starts.
		{"earlier answer, new request fails", func(s *sessionRig) (string, string) {
			a := s.run(s.first)
			s.answer(s.first)
			s.end(a, Finished)
			next := s.ask(Links{})
			b := s.run(next)
			s.end(b, Failed)
			return statusFailed, next.Turn
		}},
		{"earlier answer, new request stopped before start", func(s *sessionRig) (string, string) {
			a := s.run(s.first)
			s.answer(s.first)
			s.end(a, Finished)
			next := s.ask(Links{})
			s.stop(next)
			return statusStopped, next.Turn
		}},
		// Codex review t_2bd9562200c6a6bd, P1, second form: the answered
		// turn's end and the new request's failure, whatever order the record
		// gets them in; the queue's order is the one order.
		{"answered turn ends, then a new request fails", func(s *sessionRig) (string, string) {
			a := s.run(s.first)
			s.answer(s.first)
			next := s.ask(Links{})
			s.end(a, Finished)
			s.want(statusAnswered, s.first.Turn) // the next request waits
			b := s.run(next)
			s.end(b, Failed)
			return statusFailed, next.Turn
		}},
		// Rule 4: a turn that fails without an answer is failed.
		{"failed without an answer", func(s *sessionRig) (string, string) {
			a := s.run(s.first)
			s.end(a, Failed)
			return statusFailed, s.first.Turn
		}},
		// AgentBus's own failed of an earlier turn is not carried: a retry
		// turn's quiet end is told.
		{"AgentBus's failure not carried", func(s *sessionRig) (string, string) {
			a := s.run(s.first)
			s.end(a, Failed)
			retry := s.ask(Links{Retry: &Retry{Of: s.first.Turn, First: s.first.Turn, Try: 1}})
			b := s.run(retry)
			s.want(statusWorking, retry.Turn)
			s.end(b, Finished)
			return statusInputRequired, retry.Turn
		}},
		// TestStatusResultAndRetryKeepFinal: a retry keeps the person's
		// final status of the request it goes on with.
		{"a retry keeps a set final status", func(s *sessionRig) (string, string) {
			a := s.run(s.first)
			if _, _, err := s.q.SetStatus(DefaultTeam, s.session, "", statusRejected, &By{Kind: "person"}, AnyStatus); err != nil {
				s.t.Fatal(err)
			}
			s.end(a, Failed)
			retry := s.ask(Links{Retry: &Retry{Of: s.first.Turn, First: s.first.Turn, Try: 1}})
			b := s.run(retry)
			s.end(b, Finished)
			return statusRejected, s.first.Turn
		}},
		// TestStatusFailedWhileWaitingForApproval: a turn that fails while a
		// call waits for a person ends that wait failed.
		{"failed while waiting for approval", func(s *sessionRig) (string, string) {
			a := s.run(s.first)
			s.approval(s.first, "ap1", false)
			s.want(statusWaitingForApproval, s.first.Turn)
			s.end(a, Failed)
			return statusFailed, s.first.Turn
		}},
		// TestStatusApprovals: working again once every held call is
		// answered; an answer before its request leaves no wait.
		{"approvals", func(s *sessionRig) (string, string) {
			s.run(s.first)
			s.approval(s.first, "ap1", false)
			s.approval(s.first, "ap2", false)
			s.approval(s.first, "ap1", true)
			s.want(statusWaitingForApproval, s.first.Turn)
			s.approval(s.first, "ap2", true)
			s.want(statusWorking, s.first.Turn)
			s.approval(s.first, "ap3", true)
			s.approval(s.first, "ap3", false)
			return statusWorking, s.first.Turn
		}},
		// TestStatusApprovalCannotReopenFinalAnswer.
		{"an approval cannot reopen an answer", func(s *sessionRig) (string, string) {
			s.run(s.first)
			s.answer(s.first)
			s.approval(s.first, "ap1", false)
			return statusAnswered, s.first.Turn
		}},
		// TestStatusApprovalInResultTurnKeepsFinal: a result turn's held call,
		// its answer, and the turn failing leave the carried answer.
		{"an approval in a result turn keeps the answer", func(s *sessionRig) (string, string) {
			a := s.run(s.first)
			s.answer(s.first)
			s.end(a, Finished)
			res := s.ask(resultLinks)
			b := s.run(res)
			s.approval(res, "ap1", false)
			s.approval(res, "ap1", true)
			s.end(b, Failed)
			return statusAnswered, s.first.Turn
		}},
		// TestStatusQueuedFirstTurnStopped: the first request stopped while
		// queued is stopped, tied to its turn.
		{"first request stopped while queued", func(s *sessionRig) (string, string) {
			s.stop(s.first)
			return statusStopped, s.first.Turn
		}},
		// The api hang of 0.6.14 part B: a session whose status was tied to
		// a turn the queue has no job of (one from a terminal) never settled.
		// The queue counts only its own jobs.
		{"a turn with no job counts for nothing", func(s *sessionRig) (string, string) {
			if err := s.q.tx(func(tx *sql.Tx) error {
				_, _, err := s.q.setStatusIn(tx, DefaultTeam, s.session, "t_terminal", statusWorking, nil, false)
				return err
			}); err != nil {
				s.t.Fatal(err)
			}
			a := s.run(s.first)
			s.end(a, Failed)
			return statusFailed, s.first.Turn
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newSessionRig(t)
			status, turn := tc.run(s)
			s.want(status, turn)
		})
	}
}

// The same status for the same turn is one change; the next turn may say it
// again.
func TestStatusSetIsOncePerTurn(t *testing.T) {
	s := newSessionRig(t)
	a := s.run(s.first)
	s.answer(s.first)
	n := s.changes()
	s.answer(s.first)
	if s.changes() != n {
		t.Fatal("the same answer for the same turn was logged twice")
	}
	s.end(a, Finished)
	next := s.ask(Links{})
	b := s.run(next)
	s.answer(next)
	if s.changes() != n+2 { // working, then answered, of the next turn
		t.Fatalf("%d changes, want %d", s.changes(), n+2)
	}
	s.end(b, Finished)
}

// CodeRabbit on 0.6.14 part B: an explicit input-required replaces AgentBus's
// quiet one of the same turn, and the same author's repeat stays one change.
func TestExplicitStatusReplacesTheQuietOne(t *testing.T) {
	s := newSessionRig(t)
	a := s.run(s.first)
	s.end(a, Finished)
	quiet, err := s.q.SessionStatus(DefaultTeam, s.session)
	if err != nil || quiet.Status != statusInputRequired || !quiet.Unanswered {
		t.Fatalf("quiet status %+v, %v", quiet, err)
	}
	set := func() (SessionStatus, bool) {
		out, changed, err := s.q.SetStatus(DefaultTeam, s.session, "", statusInputRequired, &By{Kind: "person"}, AnyStatus)
		if err != nil {
			t.Fatal(err)
		}
		return out, changed
	}
	if out, changed := set(); !changed || out.By == nil || out.Unanswered {
		t.Fatalf("the person's input-required: %+v changed %v, want stored as theirs", out, changed)
	}
	if _, changed := set(); changed {
		t.Fatal("the same author's repeat was stored again")
	}
}

// CodeRabbit on 0.6.14 part B: a session whose end awaited work leaves the
// awaiting list once a final status settles it, whoever set it.
func TestFinalStatusEndsTheWait(t *testing.T) {
	s := newSessionRig(t)
	a := s.run(s.first)
	s.answer(s.first)
	if _, err := s.q.db.Exec(`INSERT INTO status_awaiting(team, session) VALUES(?,?)`, DefaultTeam, s.session); err != nil {
		t.Fatal(err)
	}
	s.end(a, Finished)
	var n int
	if err := s.q.db.QueryRow(`SELECT COUNT(*) FROM status_awaiting WHERE session = ?`, s.session).Scan(&n); err != nil || n != 0 {
		t.Fatalf("awaiting rows %d (%v), want none once answered", n, err)
	}
}

// CodeRabbit on 0.6.14 part B: a full page of sessions whose work is still
// out does not keep a later session from settling: the page rotates.
func TestAwaitingPageRotates(t *testing.T) {
	s := newSessionRig(t)
	a := s.run(s.first)
	s.end(a, Finished)
	// A page of sessions that sort first and never settle (no jobs).
	for i := range recordPage {
		if _, err := s.q.db.Exec(`INSERT INTO status_awaiting(team, session) VALUES(?,?)`, DefaultTeam, fmt.Sprintf("!%04d", i)); err != nil {
			t.Fatal(err)
		}
	}
	// The real session's status is gone and it waits again, its work now over.
	if _, err := s.q.db.Exec(`DELETE FROM session_status WHERE session = ?`, s.session); err != nil {
		t.Fatal(err)
	}
	if _, err := s.q.db.Exec(`INSERT INTO status_awaiting(team, session) VALUES(?,?)`, DefaultTeam, s.session); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := s.q.settleAwaited(DefaultTeam); err != nil {
			t.Fatal(err)
		}
	}
	s.want(statusInputRequired, s.first.Turn)
}

// CodeRabbit t_beaf9e807dd82e1d, queue/watchstatus.go:510: a request stopped
// while queued, behind a newer one, counted for nothing, so the status fell
// back to an older stop and its asker heard that stop again. Its end counts
// by its number like any other, so the status moves on to it.
func TestOlderQueuedStopMovesTheStatusOn(t *testing.T) {
	s := newSessionRig(t)
	a := s.run(s.first)
	if _, err := s.q.Cancel(DefaultTeam, s.first.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.q.End(s.r.ID, a.ID, a.Number, Finish{Status: Cancelled}); err != nil {
		t.Fatal(err)
	}
	s.want(statusStopped, s.first.Turn)
	b := s.ask(Links{})
	s.stop(b)
	s.want(statusStopped, b.Turn)
	n := s.changes()
	c := s.ask(Links{})
	d := s.ask(Links{})
	s.stop(c)
	s.want(statusStopped, c.Turn)
	if got := s.changes(); got != n+1 {
		t.Errorf("status changes %d, want %d", got, n+1)
	}
	e := s.run(d)
	s.end(e, Finished)
	s.want(statusInputRequired, d.Turn)
}

// settle refuses an end older than the one the status stands on.
func TestSettleNeverMovesBack(t *testing.T) {
	s := newSessionRig(t)
	a := s.run(s.first)
	s.end(a, Finished)
	cur, err := s.q.SessionStatus(DefaultTeam, s.session)
	if err != nil {
		t.Fatal(err)
	}
	err = s.q.tx(func(tx *sql.Tx) error {
		return forward(tx, DefaultTeam, s.session, cur, statusJob{turn: "t_older", endSeq: 0})
	})
	if err != errBackward {
		t.Fatalf("an older end: %v, want errBackward", err)
	}
	if err := s.q.tx(func(tx *sql.Tx) error {
		return forward(tx, DefaultTeam, s.session, cur, statusJob{turn: "t_newer", endSeq: 1 << 40})
	}); err != nil {
		t.Fatalf("a newer end: %v", err)
	}
}
