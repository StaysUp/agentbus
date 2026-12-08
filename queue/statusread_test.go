package queue

import (
	"strings"
	"testing"

	"github.com/staysup/agentbus/event"
)

// The status reads its inputs from saved positions (watchstatus.go): the
// jobs' numbers, and the record's approvals. A fact it was never told, at an
// upgrade or across a stop, is read all the same.

// as0613 makes x's queue file what 0.6.13 left: no status of any session, no
// read positions, ons with no status position, and jobs with no start or end
// numbers. Then it opens it again, as the upgrade does.
func (x *reportRig) as0613() {
	x.t.Helper()
	for _, s := range []string{
		`DELETE FROM status_changes`, `DELETE FROM session_status`, `DELETE FROM status_awaiting`,
		`DELETE FROM approval_waits`, `DROP TABLE status_read`, `UPDATE ons SET status_cursor = NULL`,
		`DROP TRIGGER jobs_end_n_on_update`, `DROP TRIGGER jobs_end_n_on_insert`, `DROP TRIGGER jobs_start_n`,
		`DROP INDEX jobs_end_seq`, `DROP INDEX jobs_start_seq`, `DROP INDEX jobs_session_start`, `DROP INDEX jobs_session_end`,
		`ALTER TABLE jobs DROP COLUMN end_seq`, `ALTER TABLE jobs DROP COLUMN start_seq`,
	} {
		if _, err := x.q.db.Exec(s); err != nil {
			x.t.Fatalf("%s: %v", s, err)
		}
	}
	x.reopen()
}

// oldHold is what 0.6.13's tick left once it read the builder's turn.ended:
// the on holds the turn, and the shared position is past it.
func (x *reportRig) oldHold(turn string) {
	x.t.Helper()
	seq := x.last()
	for _, s := range []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO on_fires(on_id, key, job, error, created) VALUES(?,?,'','',0)`, []any{x.on.ID, turn}},
		{`UPDATE ons SET held = ?, cursor = ? WHERE id = ?`, []any{turn, seq, x.on.ID}},
		{`UPDATE watch_cursors SET seq = ? WHERE kind = 'turn.ended'`, []any{seq}},
	} {
		if _, err := x.q.db.Exec(s.sql, s.args...); err != nil {
			x.t.Fatal(err)
		}
	}
}

// A turn that finished on 0.6.13, its result held for the asker when the
// upgrade came: the asker still hears it, once (Codex review
// t_078486265064c3c3, P1).
func TestUpgradeDeliversAHeldResult(t *testing.T) {
	x := newReportRig(t, OnReportDone)
	b := x.start(x.builder)
	x.end(b, x.builder, Finished)
	x.oldHold(x.builder.Turn)
	x.as0613()
	if st, turn, _, err := x.statusNow(x.builder.Session); err != nil || st != event.StatusInputRequired || turn != x.builder.Turn {
		t.Fatalf("the builder's session after the upgrade: %q of %q, %v; want input-required of its turn", st, turn, err)
	}
	x.fire()
	x.fire()
	got := x.heard()
	if len(got) != 1 || !strings.Contains(got[0].Spec.Prompt, "reply of "+x.builder.Turn) {
		t.Fatalf("the held result after the upgrade: %+v, want it once", got)
	}
}

// A turn that finished on 0.6.13 before its asker's on read it: the asker
// hears it after the upgrade, once.
func TestUpgradeDeliversAnUnreadResult(t *testing.T) {
	x := newReportRig(t, OnReportDone)
	b := x.start(x.builder)
	x.end(b, x.builder, Finished)
	x.as0613()
	x.fire()
	x.fire()
	got := x.heard()
	if len(got) != 1 || !strings.Contains(got[0].Spec.Prompt, "reply of "+x.builder.Turn) {
		t.Fatalf("the unread result after the upgrade: %+v, want it once", got)
	}
}

// A result 0.6.13 delivered already is not told again after the upgrade.
func TestUpgradeDoesNotRetellADeliveredResult(t *testing.T) {
	x := newReportRig(t, OnReportDone)
	b := x.start(x.builder)
	x.end(b, x.builder, Finished)
	x.oldHold(x.builder.Turn)
	// 0.6.13's release: the result's job in the fire row, the hold cleared.
	if _, err := x.q.db.Exec(`UPDATE on_fires SET job = 'j_old' WHERE on_id = ?`, x.on.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := x.q.db.Exec(`UPDATE ons SET held = NULL WHERE id = ?`, x.on.ID); err != nil {
		t.Fatal(err)
	}
	x.as0613()
	x.fire()
	x.fire()
	if got := x.heard(); len(got) != 0 {
		t.Fatalf("a result delivered before the upgrade was told again: %+v", got)
	}
	// The next turn's result is told.
	again := x.again()
	a := x.start(again)
	x.end(a, again, Finished)
	x.fire()
	x.fire()
	if got := x.heard(); len(got) != 1 || !strings.Contains(got[0].Spec.Prompt, "reply of "+again.Turn) {
		t.Fatalf("the first result after the upgrade: %+v", got)
	}
}

// A turn running when the upgrade came shows working at once, and its end
// is told as any other.
func TestUpgradeSettlesARunningTurn(t *testing.T) {
	x := newReportRig(t, OnReportDone)
	b := x.start(x.builder)
	x.as0613()
	if st, turn, _, err := x.statusNow(x.builder.Session); err != nil || st != event.StatusWorking || turn != x.builder.Turn {
		t.Fatalf("a running turn after the upgrade: %q of %q, %v; want working", st, turn, err)
	}
	x.end(b, x.builder, Finished)
	x.fire()
	x.fire()
	if got := x.heard(); len(got) != 1 || !strings.Contains(got[0].Spec.Prompt, "reply of "+x.builder.Turn) {
		t.Fatalf("the turn's end after the upgrade: %+v", got)
	}
}

// stopped stores e in the record as a stop between the record's commit and
// the queue's read leaves it: the record holds it, the queue was never
// signalled. Then control starts again.
func (x *reportRig) stopped(e event.Event) {
	x.t.Helper()
	st := recordOf(x.q)
	st.OnStored(nil)
	if _, _, err := st.Append(e); err != nil {
		x.t.Fatal(err)
	}
	x.reopen()
}

// A stop between the record storing approval.requested and the queue
// applying it: after the restart the session waits for approval all the
// same (Codex review t_078486265064c3c3, P2).
func TestApprovalRequestedSurvivesAStop(t *testing.T) {
	x := newReportRig(t, OnReportDone)
	x.start(x.builder)
	x.stopped(event.Event{ID: "ar1", Kind: event.ApprovalRequested, Session: x.builder.Session, Turn: x.builder.Turn, Approval: "ap1"})
	x.fire()
	if st, _, _, err := x.statusNow(x.builder.Session); err != nil || st != event.StatusWaitingForApproval {
		t.Fatalf("after the restart: %q, %v; want waiting-for-approval", st, err)
	}
}

// The same for approval.decided: the wait it ends does not outlive the stop.
func TestApprovalDecidedSurvivesAStop(t *testing.T) {
	x := newReportRig(t, OnReportDone)
	x.start(x.builder)
	if _, _, err := recordOf(x.q).Append(event.Event{ID: "ar1", Kind: event.ApprovalRequested, Session: x.builder.Session, Turn: x.builder.Turn, Approval: "ap1"}); err != nil {
		t.Fatal(err)
	}
	if st, _, _, err := x.statusNow(x.builder.Session); err != nil || st != event.StatusWaitingForApproval {
		t.Fatalf("a held call: %q, %v; want waiting-for-approval", st, err)
	}
	x.stopped(event.Event{ID: "ad1", Kind: event.ApprovalDecided, Session: x.builder.Session, Turn: x.builder.Turn, Approval: "ap1"})
	x.fire()
	if st, _, _, err := x.statusNow(x.builder.Session); err != nil || st != event.StatusWorking {
		t.Fatalf("after the restart: %q, %v; want working", st, err)
	}
}

// A queue reads each approval past its position once: a page read again
// (a stop after the read, before the commit) changes nothing.
func TestApprovalReadAgainChangesNothing(t *testing.T) {
	x := newReportRig(t, OnReportDone)
	x.start(x.builder)
	if _, _, err := recordOf(x.q).Append(event.Event{ID: "ar1", Kind: event.ApprovalRequested, Session: x.builder.Session, Turn: x.builder.Turn, Approval: "ap1"}); err != nil {
		t.Fatal(err)
	}
	_, _, n, err := x.statusNow(x.builder.Session)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := x.q.db.Exec(`UPDATE status_read SET pos = 0 WHERE source = ?`, readApprovals); err != nil {
		t.Fatal(err)
	}
	if err := x.q.ReadApprovals(); err != nil {
		t.Fatal(err)
	}
	if st, _, again, err := x.statusNow(x.builder.Session); err != nil || st != event.StatusWaitingForApproval || again != n {
		t.Fatalf("read again: %q change %d, %v; want waiting-for-approval, change %d", st, again, err, n)
	}
}

// Two turns that ended on 0.6.13, each owed to the same asker: the upgrade
// settles them in end order, whatever the order of their sessions, so the
// asker hears the earlier end first (CodeRabbit on 0.6.14 part B).
func TestUpgradeSettlesInEndOrder(t *testing.T) {
	x := newReportRig(t, OnReportDone)
	other, err := askTurn(x.q, asked(x.coord.Session, x.coord.Turn, x.coord.Session, 1), "")
	if err != nil {
		t.Fatal(err)
	}
	x.keep(string(other.Session))
	if _, err := x.q.RegisterWatchOn(DefaultTeam, OnTurnCompleted, OnFilter{Session: string(other.Session)}, x.coord.Session, OnReportDone, "",
		Maker{Session: x.coord.Session, Turn: x.coord.Turn}, &testLimits, x.last()); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		j, a := take(t, x.q, x.r)
		if _, _, err := x.q.Start(x.r.ID, a.ID, a.Number, lease); err != nil {
			t.Fatal(err)
		}
		x.end(a, j, Finished)
	}
	// The session that sorts last ended first.
	first, second := x.builder, other
	if string(first.Session) < string(second.Session) {
		first, second = second, first
	}
	for i, j := range []Job{first, second} {
		if _, err := x.q.db.Exec(`UPDATE jobs SET ended = ? WHERE id = ?`, int64(1000+i), j.ID); err != nil {
			t.Fatal(err)
		}
	}
	x.as0613()
	changeOf := func(j Job) int64 {
		var n int64
		if err := x.q.db.QueryRow(`SELECT n FROM status_changes WHERE session = ? AND turn = ?`, j.Session, j.Turn).Scan(&n); err != nil {
			t.Fatalf("the status change of %s: %v", j.Session, err)
		}
		return n
	}
	if a, b := changeOf(first), changeOf(second); a >= b {
		t.Fatalf("the earlier end settled as change %d, the later as %d; want end order", a, b)
	}
	x.fire()
	x.fire()
	if got := x.heard(); len(got) != 2 {
		t.Fatalf("after the upgrade: heard %d results, want both", len(got))
	}
}
