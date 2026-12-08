package queue

import (
	"database/sql"
	"fmt"
	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/ids"
	"strconv"
	"strings"
	"testing"
)

// statusRig writes statuses to control's real record. The queue reads only
// the outbox entries that the append records in the same transaction.
func statusRig(t *testing.T, report string) (*reportRig, func(string)) {
	t.Helper()
	x := newReportRig(t, report)
	return x, func(status string) { x.statusOf(x.builder.Turn, status) }
}

// recordStart records j's turn.started in control's record, as a runner's
// push does, with origin kind when it is not "" (a result or retry turn).
func (x *reportRig) recordStart(j Job, kind string) {
	x.t.Helper()
	e := event.Event{ID: "ts_" + j.Turn, Kind: event.TurnStarted, Session: j.Session, Turn: j.Turn}
	if kind != "" {
		e.Origin = &event.Origin{Kind: kind, Session: "s_work", Turn: "t_work"}
	}
	if _, err := recordOf(x.q).AppendOnce(e); err != nil {
		x.t.Fatal(err)
	}
}

// statusOf sets status of the builder's session tied to turn, as POST
// /api/v0/sessions/{id}/status stores it: one an agent may set carries by
// (agent); waiting-for-approval and stopped are AgentBus's own.
func (x *reportRig) statusOf(turn, status string) {
	x.t.Helper()
	var by *By
	if SettableStatus(status) {
		by = &By{Kind: "agent", Session: x.builder.Session, Turn: turn}
	}
	x.setStatus(x.builder.Session, turn, status, by)
}

// setStatus writes session's status, tied to turn, straight into the queue's
// status, with no check of the turn.
func (x *reportRig) setStatus(session, turn, status string, by *By) {
	x.t.Helper()
	if err := x.q.tx(func(tx *sql.Tx) error {
		_, _, err := x.q.setStatusIn(tx, DefaultTeam, session, turn, status, by, false)
		return err
	}); err != nil {
		x.t.Fatal(err)
	}
}

// statusNow is session's status as the queue holds it.
func (x *reportRig) statusNow(session string) (event.SessionStatus, string, int64, error) {
	st, err := x.q.SessionStatus(DefaultTeam, session)
	return event.SessionStatus(st.Status), st.Turn, st.N, err
}

// toldStatus says one of notices tells status.
func toldStatus(notices []Job, status string) bool {
	for _, j := range notices {
		if strings.Contains(j.Spec.Prompt, "\nStatus: "+status+"\n") {
			return true
		}
	}
	return false
}

// lastChange is the queue's latest status change number.
func (x *reportRig) lastChange() int64 {
	var n int64
	if err := x.q.db.QueryRow(`SELECT COALESCE(MAX(n), 0) FROM status_changes`).Scan(&n); err != nil {
		x.t.Fatal(err)
	}
	return n
}

func TestDoneStatusWaitsForReplyButNotChildWork(t *testing.T) {
	x, status := statusRig(t, OnReportDone)
	b := x.start(x.builder)
	x.ask(x.builder, 2)
	status("answered")
	if got := x.fire(); got != 0 {
		t.Fatalf("answer before its reply delivered %d, want 0", got)
	}
	x.end(b, x.builder, Finished)
	x.fire()
	got := x.heard()
	if len(got) != 1 || !strings.Contains(got[0].Spec.Prompt, "Status: answered") || !strings.Contains(got[0].Spec.Prompt, "reply of "+x.builder.Turn) {
		t.Fatalf("answer notice: %+v", got)
	}
	x.fire()
	if got := x.heard(); len(got) != 1 {
		t.Fatalf("turn end added an extra notice: %+v", got)
	}
}

func TestAnswerRecordedBetweenStreamReads(t *testing.T) {
	x, status := statusRig(t, OnReportDone)
	b := x.start(x.builder)
	read := x.read
	recorded := false
	x.read = func(kind string, after int64, limit int) ([]RecordEvent, error) {
		if kind == "turn.ended" && !recorded {
			recorded = true
			status("answered")
			x.end(b, x.builder, Finished)
		}
		return read(kind, after, limit)
	}
	x.fire()
	if got := x.heard(); len(got) != 1 || !strings.Contains(got[0].Spec.Prompt, "Status: answered") {
		t.Fatalf("answer during read: %+v", got)
	}
}

func TestSubscriptionAfterAnswerDoesNotReportUnanswered(t *testing.T) {
	x, status := statusRig(t, OnReportDone)
	b := x.start(x.builder)
	if err := x.q.RemoveOn(DefaultTeam, x.on.ID); err != nil {
		t.Fatal(err)
	}
	status("answered")
	var err error
	x.on, err = x.q.RegisterWatchOn(DefaultTeam, OnTurnCompleted, OnFilter{Session: x.builder.Session}, x.coord.Session, OnReportDone, "late", Maker{Session: x.coord.Session, Turn: x.coord.Turn}, &testLimits, recordOf(x.q).Last())
	if err != nil {
		t.Fatal(err)
	}
	x.end(b, x.builder, Finished)
	x.fire()
	if got := x.heard(); len(got) != 0 {
		t.Fatalf("subscription after answer: %+v", got)
	}
}

// Review t_1eefeda96af22a71, item 1: an asker is told of a status once,
// when it is set. A result turn that carries the answer forward and ends
// quietly tells it nothing more; an answer the agent sets again in a later
// turn is a new change, and is told.
func TestCarriedAnswerIsToldOnce(t *testing.T) {
	x, status := statusRig(t, OnReportDone)
	b := x.start(x.builder)
	x.recordStart(x.builder, "")
	child := x.ask(x.builder, 2)
	status("answered")
	x.end(b, x.builder, Finished)
	x.fire()
	if got := x.heard(); len(got) != 1 {
		t.Fatalf("first answer: %+v", got)
	}
	a := x.start(child)
	x.end(a, child, Finished)
	x.fire()
	read := x.into(x.builder.Session, child)
	a = x.start(read)
	x.recordStart(read, event.OriginResult)
	x.end(a, read, Finished)
	x.fire()
	x.fire()
	if got := x.heard(); len(got) != 1 {
		t.Fatalf("a carried answer was told again: %d notices, want 1: %+v", len(got), got)
	}

	// The builder answers again in a later turn: a new change.
	child2 := x.ask(x.builder, 3)
	a = x.start(child2)
	x.end(a, child2, Finished)
	x.fire()
	read2 := x.into(x.builder.Session, child2)
	a = x.start(read2)
	x.recordStart(read2, event.OriginResult)
	x.statusOf(read2.Turn, "answered")
	x.end(a, read2, Finished)
	x.fire()
	x.fire()
	got := x.heard()
	if len(got) != 2 {
		t.Fatalf("a new answer in a later turn: %d notices, want 2: %+v", len(got), got)
	}
	later := x.into(x.coord.Session, read2)
	if !strings.Contains(later.Spec.Prompt, "Status: answered") || !strings.Contains(later.Spec.Prompt, "reply of "+read2.Turn) {
		t.Fatalf("the later answer's notice: %s", later.Spec.Prompt)
	}
}

func TestPendingStatusSurvivesRestart(t *testing.T) {
	x, status := statusRig(t, OnReportDone)
	b := x.start(x.builder)
	status("answered")
	x.fire()
	x.reopen()
	x.q.ReadReplyWith(func(session, turn string) (string, error) { return "final answer", nil })
	x.end(b, x.builder, Finished)
	x.fire()
	x.fire()
	got := x.heard()
	if len(got) != 1 || !strings.Contains(got[0].Spec.Prompt, "final answer") || !strings.Contains(got[0].Spec.Prompt, "Status: answered") {
		t.Fatalf("pending answer after restart: %+v", got)
	}
}

func TestPendingStatusesKeepDistinctChanges(t *testing.T) {
	x, status := statusRig(t, OnReportDone)
	b := x.start(x.builder)
	for _, value := range []string{"input-required", "working", "answered"} {
		status(value)
		x.fire()
	}
	if got := x.heard(); len(got) != 0 {
		t.Fatalf("status reached asker before reply: %+v", got)
	}
	x.end(b, x.builder, Finished)
	x.fire()
	x.fire()
	got := x.heard()
	if len(got) != 2 {
		t.Fatalf("distinct statuses delivered %d notices, want 2", len(got))
	}
	for _, value := range []string{"input-required", "answered"} {
		found := false
		for _, j := range got {
			found = found || strings.Contains(j.Spec.Prompt, "Status: "+value)
		}
		if !found {
			t.Fatalf("no notice of %s: %+v", value, got)
		}
	}
}

func TestDoneAttentionStatusesDeliverOnce(t *testing.T) {
	for _, value := range []string{"answered", "input-required", "failed", "rejected", "stopped"} {
		t.Run(value, func(t *testing.T) {
			x, status := statusRig(t, OnReportDone)
			b := x.start(x.builder)
			status(value)
			x.end(b, x.builder, Finished)
			x.fire()
			if got := x.heard(); len(got) != 1 {
				t.Fatalf("notices before the restart: %d, want 1", len(got))
			}
			x.reopen()
			// A stop between the delivery and its cursor's move: the on
			// reads its changes again, and its on_fires row keeps it to one.
			if _, err := x.q.db.Exec(`UPDATE ons SET status_cursor = 0 WHERE id = ?`, x.on.ID); err != nil {
				t.Fatal(err)
			}
			x.fire()
			if got := x.heard(); len(got) != 1 || !strings.Contains(got[0].Spec.Prompt, "Status: "+value) {
				t.Fatalf("notices after restart and replay: %+v", got)
			}
		})
	}
}

func TestDoneQuietIsAnUnansweredNotice(t *testing.T) {
	x, status := statusRig(t, OnReportDone)
	b := x.start(x.builder)
	status("working")
	x.end(b, x.builder, Finished)
	x.fire()
	if got := x.heard(); len(got) != 1 || !strings.Contains(got[0].Spec.Prompt, "went quiet unanswered") {
		t.Fatalf("quiet notice: %+v", got)
	}
	if got := x.fire(); got != 0 {
		t.Fatalf("quiet notice repeated %d times", got)
	}
}

// Under every a status set while the turn runs is told at once, and the
// turn's reply still reaches the asker as it ends.
func TestEveryKeepsTurnEndDelivery(t *testing.T) {
	x, status := statusRig(t, OnReportEvery)
	b := x.start(x.builder)
	status("input-required")
	x.fire()
	// working is the queue's, as the runner took the turn.
	if replies, statuses := x.noticesOf(); len(replies) != 0 || !sameSet(statuses, "working@"+x.builder.Turn, "input-required@"+x.builder.Turn) {
		t.Fatalf("every, before the turn ended: replies %v, statuses %v", replies, statuses)
	}
	x.end(b, x.builder, Finished)
	x.fire()
	x.fire()
	// The turn's own input-required stays: its end writes nothing new.
	if replies, statuses := x.noticesOf(); !sameSet(replies, x.builder.Turn) || !sameSet(statuses, "working@"+x.builder.Turn, "input-required@"+x.builder.Turn) {
		t.Fatalf("every, the turn ended: replies %v, statuses %v", replies, statuses)
	}
}

// Review t_1eefeda96af22a71, item 2: under done only a final status wakes
// the asker. A held call (waiting-for-approval) and its answer (working) are
// recorded, not told; the answer is told once.
func TestApprovalIsNotToldUnderDone(t *testing.T) {
	x, status := statusRig(t, OnReportDone)
	b := x.start(x.builder)
	for range 3 {
		for _, value := range []string{"waiting-for-approval", "working"} {
			status(value)
			if got := x.fire(); got != 0 {
				t.Fatalf("%s woke the asker under done", value)
			}
		}
	}
	status("answered")
	x.end(b, x.builder, Finished)
	x.fire()
	x.fire()
	got := x.heard()
	if len(got) != 1 || !strings.Contains(got[0].Spec.Prompt, "Status: answered") {
		t.Fatalf("approvals and an answer under done: %d notices, want only the answer: %+v", len(got), got)
	}
}

// Under every, each status change is told once, at once: a held call, its
// answer and a final status in the turn; each turn's reply still reaches the
// asker as it ends.
func TestEveryIsToldOfApprovals(t *testing.T) {
	x, status := statusRig(t, OnReportEvery)
	b := x.start(x.builder)
	status("waiting-for-approval")
	x.fire()
	if replies, statuses := x.noticesOf(); len(replies) != 0 || !sameSet(statuses, "working@"+x.builder.Turn, "waiting-for-approval@"+x.builder.Turn) {
		t.Fatalf("every, a held call: replies %v, statuses %v", replies, statuses)
	}
	status("working")
	x.fire()
	status("answered")
	x.end(b, x.builder, Finished)
	x.fire()
	x.fire()
	replies, statuses := x.noticesOf()
	if !sameSet(replies, x.builder.Turn) || !sameSet(statuses, "working@"+x.builder.Turn, "waiting-for-approval@"+x.builder.Turn, "working@"+x.builder.Turn, "answered@"+x.builder.Turn) {
		t.Fatalf("every: replies %v, statuses %v", replies, statuses)
	}
}

// P2 #3 (Codex review t_2bd9562200c6a6bd): under every, a second final
// status in the same turn and one the person sets after the turn ended are
// each told once. Under done the first is told with the turn's reply, and
// the person's later one too, once.
func TestEveryToldOfEveryFinalChange(t *testing.T) {
	for _, report := range []string{OnReportEvery, OnReportDone} {
		t.Run(report, func(t *testing.T) {
			x, status := statusRig(t, report)
			b := x.start(x.builder)
			status("answered")
			status("input-required")
			x.end(b, x.builder, Finished)
			x.fire()
			x.fire()
			// After the turn ended, the person sets one more.
			if _, _, err := x.q.SetStatus(DefaultTeam, x.builder.Session, "", "failed", &By{Kind: "person"}, AnyStatus); err != nil {
				t.Fatal(err)
			}
			x.fire()
			x.fire()
			_, statuses := x.noticesOf()
			// working is the queue's, as the runner took the turn; done
			// is told only the final ones.
			want := []string{"answered@" + x.builder.Turn, "input-required@" + x.builder.Turn, "failed@" + x.builder.Turn}
			if report == OnReportEvery {
				want = append(want, "working@"+x.builder.Turn)
			}
			if !sameSet(statuses, want...) {
				t.Fatalf("%s: statuses %v, want %v", report, statuses, want)
			}
		})
	}
}

func TestStatusBacklogPrecedesQuietChecks(t *testing.T) {
	x, status := statusRig(t, OnReportDone)
	b := x.start(x.builder)
	for i := range recordPage {
		status([]string{"waiting-for-approval", "working"}[i%2])
	}
	status("answered")
	x.end(b, x.builder, Finished)
	x.fire()
	if got := x.heard(); len(got) != 1 || !strings.Contains(got[0].Spec.Prompt, "Status: answered") {
		t.Fatalf("backlogged answer was treated as quiet: %+v", got)
	}
}

func TestStatusTickCostDoesNotFollowSettledOns(t *testing.T) {
	x, status := statusRig(t, OnReportDone)
	m := &measured{reportRig: x}
	m.standing(600)
	seen := map[string]bool{}
	x.q.watchSeen = func(id string) { seen[id] = true }
	b := x.start(x.builder)
	status("answered")
	x.end(b, x.builder, Finished)
	x.fire()
	if len(seen) != 1 || !seen[x.on.ID] {
		t.Fatalf("one status visited %+v ons, want only its own", seen)
	}
	seen = map[string]bool{}
	x.fire()
	if len(seen) != 0 {
		t.Fatalf("settled status visited %+v ons on an idle tick", seen)
	}
}

func TestStatusRestartBetweenDeliveryAndFire(t *testing.T) {
	x, status := statusRig(t, OnReportDone)
	b := x.start(x.builder)
	status("answered")
	x.end(b, x.builder, Finished)
	// The delivery was committed, but control stopped before it recorded the
	// on's fire or moved the shared position. Replaying the event must find
	// that delivery by its key rather than queue a second turn.
	if _, why, err := x.q.deliverNotice(DefaultTeam, x.on.ID, x.coord.Session, x.coord.Turn, x.builder,
		nil, nil, nil, &testLimits, nil, resultNotice{key: "status/" + strconv.FormatInt(x.lastChange(), 10), status: "answered"}); err != nil || why != "" {
		t.Fatalf("first delivery: %q, %v", why, err)
	}
	x.reopen()
	x.fire()
	if got := x.heard(); len(got) != 1 {
		t.Fatalf("replaying a delivery without its fire made %d notices", len(got))
	}
}

func TestStatusOutboxKeepsPendingAndNewNoticesInRecordOrder(t *testing.T) {
	x, status := statusRig(t, OnReportDone)
	b := x.start(x.builder)
	status("input-required")
	x.fire() // the earlier entry waits for its turn's reply
	x.end(b, x.builder, Finished)
	status("answered") // ready at insertion, but cannot pass the earlier entry
	x.fire()
	got := x.heard()
	if len(got) != 2 {
		t.Fatalf("heard %d notices, want 2", len(got))
	}
	// The queue list is newest first. These keys name the original status
	// events, so compare the jobs' insertion order, not the list's order.
	var prompts []string
	rows, err := x.q.db.Query(`SELECT json_extract(spec, '$.prompt') FROM jobs WHERE session = ? AND json_extract(links, '$.result_of') IS NOT NULL ORDER BY rowid`, x.coord.Session)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var p string
		if err := rows.Scan(&p); err != nil {
			t.Fatal(err)
		}
		prompts = append(prompts, p)
	}
	rows.Close()
	if len(prompts) != 2 || !strings.Contains(prompts[0], "\nStatus: input-required\n") || !strings.Contains(prompts[1], "\nStatus: answered\n") {
		t.Fatalf("delivery order: %+v", prompts)
	}
}

func TestStatusOutboxBacklogIsPerAskerAndEventuallyDrains(t *testing.T) {
	x, status := statusRig(t, OnReportDone)
	b := x.start(x.builder)
	// Changes, not repeats: the same status for the same turn is one.
	for i := range 3 * recordPage {
		status([]string{"waiting-for-approval", "working"}[i%2])
	}
	status("answered")
	x.end(b, x.builder, Finished)
	otherAsker := job(t, x.q, "")
	otherWork := job(t, x.q, "")
	if _, err := x.q.RegisterWatchOn(DefaultTeam, OnTurnCompleted, OnFilter{Session: otherWork.Session}, otherAsker.Session,
		OnReportDone, "", Maker{Session: x.coord.Session, Turn: x.coord.Turn}, nil, recordOf(x.q).Last()); err != nil {
		t.Fatal(err)
	}
	if _, err := x.q.Cancel(DefaultTeam, otherWork.ID); err != nil {
		t.Fatal(err)
	}
	x.setStatus(otherWork.Session, otherWork.Turn, "answered", nil)
	if _, err := x.q.FireWatchOns(DefaultTeam, x.read, nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	if !toldStatus(deliveriesOf(t, x.q, otherAsker.Session), "answered") {
		t.Fatalf("another asker's backlog held the ready answer")
	}
	if got := x.heard(); len(got) != 0 {
		t.Fatalf("backlogged consumer skipped its prefix: %+v", got)
	}
	for range 4 {
		if _, err := x.q.FireWatchOns(DefaultTeam, x.read, nil, nil, nil); err != nil {
			t.Fatal(err)
		}
	}
	if got := x.heard(); len(got) != 1 || !strings.Contains(got[0].Spec.Prompt, "\nStatus: answered\n") {
		t.Fatalf("same asker's later answer did not progress: %+v", got)
	}
}

func TestStatusOutboxBlockedHeadDoesNotBlockAnotherAsker(t *testing.T) {
	x, status := statusRig(t, OnReportDone)
	x.start(x.builder)
	status("input-required") // pending until this turn ends
	otherAsker := job(t, x.q, "")
	work := job(t, x.q, "")
	if _, err := x.q.RegisterWatchOn(DefaultTeam, OnTurnCompleted, OnFilter{Session: work.Session}, otherAsker.Session,
		OnReportDone, "", Maker{Session: x.coord.Session, Turn: x.coord.Turn}, nil, recordOf(x.q).Last()); err != nil {
		t.Fatal(err)
	}
	if _, err := x.q.Cancel(DefaultTeam, work.ID); err != nil {
		t.Fatal(err)
	}
	x.setStatus(work.Session, work.Turn, "answered", nil)
	x.fire()
	if got := x.heard(); len(got) != 0 {
		t.Fatalf("pending head delivered: %+v", got)
	}
	if !toldStatus(deliveriesOf(t, x.q, otherAsker.Session), "answered") {
		t.Fatalf("ready asker was blocked")
	}
}

// A held call under done tells nothing, and does not hide the turn's later
// settled status: the asker hears the quiet notice once.
func TestApprovalNoticeDoesNotConsumeItsTurnsLaterEnd(t *testing.T) {
	x, status := statusRig(t, OnReportDone)
	b := x.start(x.builder)
	status("waiting-for-approval")
	x.fire()
	status("working")
	x.end(b, x.builder, Finished)
	x.fire()
	got := x.heard()
	if len(got) != 1 || !strings.Contains(got[0].Spec.Prompt, "went quiet unanswered") {
		t.Fatalf("approval hid the later settled status: %+v", got)
	}
}

// Under every, a held call is told once even when its turn ended before
// the tick read it (decided 0.6.14: every tells each recorded change), and
// the turn's reply follows once the record holds its end.
func TestApprovalConsumedAfterJobEndBeforeRecordedEnd(t *testing.T) {
	x, status := statusRig(t, OnReportEvery)
	b := x.start(x.builder)
	status("waiting-for-approval")
	x.end(b, x.builder, Finished)
	// The queue has the outcome, but the finisher has not recorded the end.
	read := x.read
	x.read = func(kind string, after int64, limit int) ([]RecordEvent, error) {
		if kind == "turn.ended" {
			return nil, nil
		}
		return read(kind, after, limit)
	}
	x.fire()
	// The status is the queue's: the turn's end settled it before the record
	// held the end. The reply waits for the recorded end.
	if replies, statuses := x.noticesOf(); len(replies) != 0 ||
		!sameSet(statuses, "working@"+x.builder.Turn, "waiting-for-approval@"+x.builder.Turn, "input-required@"+x.builder.Turn) {
		t.Fatalf("before the end is recorded: replies %v, statuses %v", replies, statuses)
	}
	x.read = read
	x.fire()
	x.fire()
	replies, statuses := x.noticesOf()
	// The turn finished with its call still held: the wait ended with it,
	// and the session went quiet.
	if !sameSet(replies, x.builder.Turn) || !sameSet(statuses, "working@"+x.builder.Turn, "waiting-for-approval@"+x.builder.Turn, "input-required@"+x.builder.Turn) {
		t.Fatalf("after: replies %v, statuses %v", replies, statuses)
	}
}

// Review t_1eefeda96af22a71, item 6: a status entry whose turn has no job in
// the queue (a session from before the queue kept its jobs) is acknowledged
// and passed. It never stops this asker's later entries, or another's.
func TestStatusEntryWithNoJobIsPassed(t *testing.T) {
	x, status := statusRig(t, OnReportDone)
	b := x.start(x.builder)
	x.statusOf("t_nojob", "answered")
	status("answered")
	x.end(b, x.builder, Finished)
	if _, err := x.q.FireWatchOns(DefaultTeam, x.read, nil, nil, nil); err != nil {
		t.Fatalf("a status with no job stopped delivery: %v", err)
	}
	x.fire()
	got := x.heard()
	if len(got) != 1 || !strings.Contains(got[0].Spec.Prompt, "Status: answered") || got[0].Links.ResultOf.Turn != x.builder.Turn {
		t.Fatalf("the status after one with no job: %+v", got)
	}
}

// Decision 2 (0.6.14): the record settles a session's status in the
// transaction that stores its turn's end; the watcher only delivers. The
// status is there before any tick, and ticks write none.
func TestWatcherRecordsNoStatus(t *testing.T) {
	x, m := settleRig(t)
	a := x.start(x.builder)
	m.started(x.builder.Turn)
	x.end(a, x.builder, Finished)
	m.ended(x.builder.Turn, Finished)
	st, turn, seq, err := x.statusNow(x.builder.Session)
	if err != nil || st != event.StatusInputRequired || turn != x.builder.Turn {
		t.Fatalf("before any tick: %q of %q (%v), want input-required of %s", st, turn, err, x.builder.Turn)
	}
	x.fire()
	x.fire()
	if _, _, after, _ := x.statusNow(x.builder.Session); after != seq {
		t.Fatalf("a tick wrote a status: seq %d, was %d", after, seq)
	}
	x.heardQuiet(1, x.builder.Turn)
}

// P2 #2 (Codex review t_2bd9562200c6a6bd): a session no done on watches (its
// on reports every, or there is none) still settles as its turn ends. Before,
// only a held done watcher settled it, and it stayed working.
func TestSessionSettlesWithNoDoneWatcher(t *testing.T) {
	for _, report := range []string{OnReportEvery, "none"} {
		t.Run(report, func(t *testing.T) {
			x, m := manualRig(t)
			if report == OnReportEvery {
				if _, err := x.q.RegisterWatchOn(DefaultTeam, OnTurnCompleted, OnFilter{Session: string(x.builder.Session)}, x.coord.Session, OnReportEvery, "",
					Maker{Session: x.coord.Session, Turn: x.coord.Turn}, &testLimits, x.last()); err != nil {
					t.Fatal(err)
				}
			}
			a := x.start(x.builder)
			m.started(x.builder.Turn)
			x.end(a, x.builder, Failed)
			m.ended(x.builder.Turn, "failed")
			x.fire()
			st, turn, _, err := x.statusNow(x.builder.Session)
			if err != nil || st != event.StatusFailed || turn != x.builder.Turn {
				t.Fatalf("%s: %q of %q (%v), want failed of %s", report, st, turn, err, x.builder.Turn)
			}
		})
	}
}

// An awaited delivery refused, with no done on above: the session's status
// settles all the same (settleAwaited), not only for a watcher.
func TestAwaitedWorkGoneSettlesWithNoWatcher(t *testing.T) {
	x, m := manualRig(t)
	a := x.start(x.builder)
	m.started(x.builder.Turn)
	review, err := askTurn(x.q, asked(string(x.builder.Session), x.builder.Turn, x.coord.Session, 2), "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := x.q.RegisterWatchOn(DefaultTeam, OnTurnCompleted, OnFilter{Session: string(review.Session)}, string(x.builder.Session), "", "",
		Maker{Session: string(x.builder.Session), Turn: "t_not_in_the_queue"}, &testLimits, x.last()); err != nil {
		t.Fatal(err)
	}
	x.end(a, x.builder, Finished)
	m.ended(x.builder.Turn, Finished)
	if st, _, _, _ := x.statusNow(x.builder.Session); st != event.StatusWorking {
		t.Fatalf("with its review out: %q, want working", st)
	}
	x.fire()
	if st, _, _, _ := x.statusNow(x.builder.Session); st != event.StatusWorking {
		t.Fatalf("with its review still out after a tick: %q, want working", st)
	}
	ra := x.start(review)
	x.end(ra, review, Finished)
	if _, err := recordOf(x.q).AppendOnce(event.Event{ID: "sc_" + review.Session, Kind: event.SessionCreated, Session: review.Session}); err != nil {
		t.Fatal(err)
	}
	m.ended(review.Turn, Finished)
	x.fire()
	x.fire()
	st, turn, _, err := x.statusNow(x.builder.Session)
	if err != nil || st != event.StatusInputRequired || turn != x.builder.Turn {
		t.Fatalf("the review came back with no turn: %q of %q (%v), want input-required of %s", st, turn, err, x.builder.Turn)
	}
}

// settleRig is a manualRig whose record writes the automatic statuses, as
// control's does, with the coordinator's done on over the builder.
func settleRig(t *testing.T) (*reportRig, *manualRecord) {
	t.Helper()
	x, m := manualRig(t)
	x.watch()
	return x, m
}

// started records turn's turn.started in its job's session.
func (m *manualRecord) started(turn string) {
	m.t.Helper()
	j, err := m.q.JobByTurn(DefaultTeam, turn)
	if err != nil {
		m.t.Fatal(err)
	}
	if _, err := recordOf(m.q).AppendOnce(event.Event{ID: "ts_" + turn, Kind: event.TurnStarted, Session: j.Session, Turn: turn}); err != nil {
		m.t.Fatal(err)
	}
}

// ended records turn's turn.ended as control writes it: with its state and
// its job's session.
func (m *manualRecord) ended(turn, state string) {
	m.t.Helper()
	j, err := m.q.JobByTurn(DefaultTeam, turn)
	if err != nil {
		m.t.Fatal(err)
	}
	e := turnEnded(m.t, m.q, j, "te_"+turn)
	e.State = state
	if _, err := recordOf(m.q).AppendOnce(e); err != nil {
		m.t.Fatal(err)
	}
}

// again queues another request in the builder's session for the coordinator.
func (x *reportRig) again() Job {
	x.t.Helper()
	j, _, err := x.q.CreateTurnLinked(DefaultTeam, "", Spec{Harness: "claude", Folder: "/x", Session: ids.SessionID(x.builder.Session), Prompt: "again"},
		asked(x.coord.Session, x.coord.Turn, x.coord.Session, 1), testLimits, nil)
	if err != nil {
		x.t.Fatal(err)
	}
	return j
}

// heardOf says the coordinator heard exactly n notices, one of them of turn,
// saying want, and returns it.
func (x *reportRig) heardOf(n int, turn, want string) Job {
	x.t.Helper()
	got := x.heard()
	for _, j := range got {
		if len(got) == n && j.Links.ResultOf.Turn == turn && strings.Contains(j.Spec.Prompt, want) {
			return j
		}
	}
	x.t.Fatalf("the coordinator heard %d notices (%+v), want %d, one of %s saying %q", len(got), got, n, turn, want)
	return Job{}
}

// heardQuiet says the coordinator heard exactly n notices, one of them the
// unanswered notice of turn.
func (x *reportRig) heardQuiet(n int, turn string) {
	x.t.Helper()
	x.heardOf(n, turn, "went quiet unanswered")
}

// Codex review t_e44bc0d85b07717f, P1, scenario A: the builder's turn runs, a
// newer request is queued and stopped while queued, and the running turn
// ends quietly. The asker hears the turn that ran, whichever end the record
// holds first; never the stopped request.
func TestSettlementHearsTheRunningTurnOverANewerStoppedRequest(t *testing.T) {
	for _, stopFirst := range []bool{true, false} {
		t.Run(fmt.Sprintf("stop recorded first %v", stopFirst), func(t *testing.T) {
			x, m := settleRig(t)
			a := x.start(x.builder)
			m.started(x.builder.Turn)
			newer := x.again()
			if _, err := x.q.Cancel(DefaultTeam, newer.ID); err != nil {
				t.Fatal(err)
			}
			if stopFirst {
				m.ended(newer.Turn, "stopped")
				x.fire()
			}
			x.end(a, x.builder, Finished)
			m.ended(x.builder.Turn, Finished)
			x.fire()
			if !stopFirst {
				m.ended(newer.Turn, "stopped")
				x.fire()
			}
			x.heardQuiet(1, x.builder.Turn)
		})
	}
}

// Codex review t_e44bc0d85b07717f, P1, scenario B: the builder answered an
// earlier request; two more are queued, the newer is stopped while both
// wait, then the older runs and ends quietly. Its turn.started comes after
// the stop's end. The asker hears the turn that ran, not nothing.
func TestSettlementHearsATurnStartedAfterANewerStop(t *testing.T) {
	x, m := settleRig(t)
	a := x.start(x.builder)
	m.started(x.builder.Turn)
	x.end(a, x.builder, Finished)
	m.ended(x.builder.Turn, Finished)
	x.fire()
	x.heardQuiet(1, x.builder.Turn)

	older := x.again()
	newer := x.again()
	if _, err := x.q.Cancel(DefaultTeam, newer.ID); err != nil {
		t.Fatal(err)
	}
	m.ended(newer.Turn, "stopped")
	x.fire()
	b := x.start(older)
	m.started(older.Turn)
	x.end(b, older, Finished)
	m.ended(older.Turn, Finished)
	x.fire()
	// The newer request, stopped before it started, is a change of its own
	// (0.6.14: a new request gets its own status), told once; then the
	// older turn that ran.
	x.heardOf(3, newer.Turn, "Status: stopped")
	x.heardQuiet(3, older.Turn)
}

// Codex review t_924bacbfe6696a82, P1, with control's statuses: the older
// request is stopped while queued, the newer runs and ends quietly, and the
// stop's end is recorded late. The queue's order is the one order: the asker
// hears the stop when it ends (its end number counts like any other), then
// the newer turn, each once.
func TestSettlementHearsTheRunningTurnOverALateOlderStop(t *testing.T) {
	x, m := settleRig(t)
	next := x.again()
	if _, err := x.q.Cancel(DefaultTeam, x.builder.ID); err != nil {
		t.Fatal(err)
	}
	a := x.start(next)
	m.started(next.Turn)
	x.end(a, next, Finished)
	m.ended(next.Turn, Finished)
	x.fire()
	m.ended(x.builder.Turn, "stopped")
	x.fire()
	x.heardOf(2, x.builder.Turn, "Status: stopped")
	x.heardQuiet(2, next.Turn)
}

// A request that fails before it starts, after an earlier turn settled, is
// still reported: no turn of its window started, so it is the one settled.
func TestSettlementReportsAFailureBeforeStart(t *testing.T) {
	x, m := settleRig(t)
	a := x.start(x.builder)
	m.started(x.builder.Turn)
	x.end(a, x.builder, Finished)
	m.ended(x.builder.Turn, Finished)
	x.fire()
	x.heardQuiet(1, x.builder.Turn)

	next := x.again()
	_, na := take(t, x.q, x.r)
	if _, err := x.q.End(x.r.ID, na.ID, na.Number, Finish{Status: Failed}); err != nil {
		t.Fatal(err)
	}
	m.ended(next.Turn, Failed)
	x.fire()
	x.heardOf(2, next.Turn, "Turn: "+next.Turn+", failed")
}

// Codex review t_2bd9562200c6a6bd, P1: the builder answers a first request,
// and a new request of its session fails before it starts. The answer is not
// carried by a turn that never started: the asker hears the answer, then the
// failure.
func TestFailureBeforeStartAfterAnAnswerIsTold(t *testing.T) {
	x, m := settleRig(t)
	a := x.start(x.builder)
	m.started(x.builder.Turn)
	x.statusOf(x.builder.Turn, "answered")
	x.end(a, x.builder, Finished)
	m.ended(x.builder.Turn, Finished)
	x.fire()
	x.heardOf(1, x.builder.Turn, "Status: answered")

	next := x.again()
	_, na := take(t, x.q, x.r)
	if _, err := x.q.End(x.r.ID, na.ID, na.Number, Finish{Status: Failed}); err != nil {
		t.Fatal(err)
	}
	m.ended(next.Turn, Failed)
	x.fire()
	x.fire()
	x.heardOf(2, next.Turn, "Status: failed")
}

// noticesOf splits the notices delivered to the coordinator into turn
// replies (by turn) and status notices (the status each says, in order).
func (x *reportRig) noticesOf() (replies []string, statuses []string) {
	x.t.Helper()
	for _, j := range x.heard() {
		if strings.Contains(j.IdempotencyKey, "/status/") {
			p := j.Spec.Prompt
			i := strings.Index(p, "Status: ")
			if i < 0 {
				x.t.Fatalf("a status notice that names no status: %s", p)
			}
			w := p[i+len("Status: "):]
			if k := strings.IndexAny(w, " \n.,"); k >= 0 {
				w = w[:k]
			}
			statuses = append(statuses, w+"@"+j.Links.ResultOf.Turn)
			continue
		}
		replies = append(replies, j.Links.ResultOf.Turn)
	}
	return replies, statuses
}

// Codex review t_2bd9562200c6a6bd, P1, second form: the builder answers and
// its turn ends; before any tick, a new request fails before it starts. The
// watcher reads both ends in one pass, and the record holds them in either
// order: the new request's end first (control writes it at once), or the
// answered turn's first. The asker hears the answer and the failure, each
// once.
func TestBothEndsInOnePassTellAnswerAndFailure(t *testing.T) {
	for _, order := range []string{"answered end first", "failed end first"} {
		t.Run(order, func(t *testing.T) {
			x, m := settleRig(t)
			a := x.start(x.builder)
			m.started(x.builder.Turn)
			x.statusOf(x.builder.Turn, "answered")
			x.end(a, x.builder, Finished)
			next := x.again()
			_, na := take(t, x.q, x.r)
			if _, err := x.q.End(x.r.ID, na.ID, na.Number, Finish{Status: Failed}); err != nil {
				t.Fatal(err)
			}
			if order == "answered end first" {
				m.ended(x.builder.Turn, Finished)
				m.ended(next.Turn, Failed)
			} else {
				m.ended(next.Turn, Failed)
				m.ended(x.builder.Turn, Finished)
			}
			x.fire() // one pass reads both ends
			x.fire()
			x.heardOf(2, x.builder.Turn, "Status: answered")
			x.heardOf(2, next.Turn, "Status: failed")
		})
	}
}

// CodeRabbit on 0.6.14 part B: a turn with two final statuses whose first
// notice takes the queue's last slot keeps its done on's hold while the
// second is still owed, so the asker cannot settle before it is told.
func TestHoldStaysWhileALaterFinalIsOwed(t *testing.T) {
	x, status := statusRig(t, OnReportDone)
	b := x.start(x.builder)
	status("answered")
	status("input-required")
	x.end(b, x.builder, Finished)
	var open int
	if err := x.q.db.QueryRow(`SELECT COUNT(*) FROM jobs WHERE team = ? AND state IN ('queued','taken','running')`, DefaultTeam).Scan(&open); err != nil {
		t.Fatal(err)
	}
	var filler []Job
	for range MaxQueued - open - 1 {
		filler = append(filler, job(t, x.q, ""))
	}
	held := func() string {
		var h sql.NullString
		if err := x.q.db.QueryRow(`SELECT held FROM ons WHERE id = ?`, x.on.ID).Scan(&h); err != nil {
			t.Fatal(err)
		}
		return h.String
	}
	x.fire()
	if got := x.heard(); len(got) != 1 || !toldStatus(got, "answered") {
		t.Fatalf("with one slot: heard %d notices, want the answered one", len(got))
	}
	if h := held(); h != x.builder.Turn {
		t.Fatalf("hold %q with input-required still owed, want %s", h, x.builder.Turn)
	}
	if _, err := x.q.Cancel(DefaultTeam, filler[0].ID); err != nil {
		t.Fatal(err)
	}
	x.fire()
	if got := x.heard(); len(got) != 2 || !toldStatus(got, "input-required") {
		t.Fatalf("after a slot freed: heard %d notices, want input-required too", len(got))
	}
	if h := held(); h != "" {
		t.Fatalf("hold %q after every notice went out, want none", h)
	}
}
