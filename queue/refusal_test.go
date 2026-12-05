package queue

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/staysup/agentbus/ids"
)

func refusalRig(t *testing.T, mode string) (*reportRig, func(AgentOf) (int, error)) {
	t.Helper()
	report := mode
	if mode == "once" {
		report = OnReportDone
	}
	x := newReportRig(t, report)
	if mode == "once" {
		if err := x.q.RemoveOn(DefaultTeam, x.on.ID); err != nil {
			t.Fatal(err)
		}
		var err error
		x.on, err = x.q.RegisterOn(DefaultTeam, OnTurnCompleted, x.builder.Turn, x.coord.Session, "",
			Maker{Session: x.coord.Session, Turn: x.coord.Turn})
		if err != nil {
			t.Fatal(err)
		}
	}
	a := x.start(x.builder)
	x.end(a, x.builder, Finished)
	return x, func(agent AgentOf) (int, error) {
		if mode == "once" {
			return x.q.FireOns(DefaultTeam, jobEnded(x.q), nil, nil, agent)
		}
		return x.q.FireWatchOns(DefaultTeam, x.read, nil, nil, agent)
	}
}

func TestRefusalSaveFailureDoesNotAcknowledge(t *testing.T) {
	for _, mode := range []string{"once", OnReportEvery, OnReportDone} {
		t.Run(mode, func(t *testing.T) {
			x, sweep := refusalRig(t, mode)
			if _, err := x.q.db.Exec(`CREATE TRIGGER fail_refusal_save BEFORE INSERT ON on_fires
				WHEN NEW.refusal IS NOT NULL BEGIN SELECT RAISE(ABORT, 'injected save failure'); END`); err != nil {
				t.Fatal(err)
			}
			calls := 0
			x.q.ReportRefusedWith(func(Refusal) error { calls++; return nil })
			refuse := func(Spec) (Spec, string) { return Spec{}, "agent was removed" }
			if n, err := sweep(refuse); n != 0 || err == nil || !strings.Contains(err.Error(), "injected save failure") {
				t.Fatalf("failed save: %d %v", n, err)
			}
			if calls != 0 || len(x.heard()) != 0 {
				t.Fatalf("failed save published %d notices, delivered %d turns", calls, len(x.heard()))
			}
			if why, err := refusedResult(x.q.db, x.on.ID, x.builder.Turn); err != nil || why != "" {
				t.Fatalf("failed save kept refusal %q, %v", why, err)
			}
			if _, err := x.q.db.Exec(`DROP TRIGGER fail_refusal_save`); err != nil {
				t.Fatal(err)
			}
			x.reopen()
			x.q.ReportRefusedWith(func(Refusal) error { calls++; return nil })
			for range 2 {
				if n, err := sweep(refuse); n != 0 || err != nil {
					t.Fatalf("retry: %d %v", n, err)
				}
				if err := NewRefusalPublisher(x.q, DefaultTeam).Publish(nil); err != nil {
					t.Fatal(err)
				}
			}
			if calls != 1 || len(x.heard()) != 0 {
				t.Fatalf("recovery published %d notices, delivered %d turns", calls, len(x.heard()))
			}
		})
	}
}

// Stop after the refusal is saved, before its caller can advance the cursor,
// release the hold or turn the one-shot off. A restart with permissive policy
// must finish that refusal, never turn it into a delivery.
func TestRefusalSurvivesSchedulingAcknowledgementFailure(t *testing.T) {
	for _, mode := range []string{"once", OnReportEvery, OnReportDone} {
		t.Run(mode, func(t *testing.T) {
			x, sweep := refusalRig(t, mode)
			if _, err := x.q.db.Exec(`CREATE TRIGGER fail_refusal_ack BEFORE UPDATE ON ons
				WHEN EXISTS (SELECT 1 FROM on_fires f WHERE f.on_id = NEW.id AND f.refusal IS NOT NULL)
				BEGIN SELECT RAISE(ABORT, 'injected acknowledgement failure'); END`); err != nil {
				t.Fatal(err)
			}
			when := x.q.now().UTC()
			const why = "the original refusal"
			if n, err := sweep(func(Spec) (Spec, string) { return Spec{}, why }); n != 0 ||
				err == nil || !strings.Contains(err.Error(), "injected acknowledgement failure") {
				t.Fatalf("interrupted acknowledgement: %d %v", n, err)
			}
			if _, err := x.q.db.Exec(`DROP TRIGGER fail_refusal_ack`); err != nil {
				t.Fatal(err)
			}
			x.reopen()
			// Notice publication and scheduling may resume much later.
			x.q.now = func() time.Time { return when.Add(24 * time.Hour) }
			calls := 0
			x.q.ReportRefusedWith(func(n Refusal) error {
				calls++
				if n.On != x.on.ID || n.Session != x.coord.Session || n.OriginSession != x.builder.Session ||
					n.Turn != x.builder.Turn || n.Reason != why || !n.Time.Equal(when) {
					t.Fatalf("notice changed across restart: %+v", n)
				}
				return nil
			})
			for range 2 {
				if n, err := sweep(nil); n != 0 || err != nil {
					t.Fatalf("recovered with delivery permitted: %d %v", n, err)
				}
				if err := NewRefusalPublisher(x.q, DefaultTeam).Publish(nil); err != nil {
					t.Fatal(err)
				}
			}
			if calls != 1 || len(x.heard()) != 0 {
				t.Fatalf("recovery published %d notices, delivered %d turns", calls, len(x.heard()))
			}
		})
	}
}

// A stop after a successful append but before clearing its pending field must
// retry the same notice. The publisher's stable key makes that append once.
func TestRefusalSurvivesPublicationAcknowledgementFailureAndRemoval(t *testing.T) {
	x, sweep := refusalRig(t, OnReportDone)
	if _, err := x.q.db.Exec(`CREATE TRIGGER fail_notice_ack BEFORE UPDATE OF refusal ON on_fires
		WHEN OLD.refusal IS NOT NULL AND NEW.refusal IS NULL
		BEGIN SELECT RAISE(ABORT, 'injected notice acknowledgement failure'); END`); err != nil {
		t.Fatal(err)
	}
	saved := map[string]Refusal{}
	calls := 0
	publish := func(n Refusal) error {
		calls++
		key := n.On + "/" + n.Turn
		if old, ok := saved[key]; ok && old != n {
			t.Fatalf("replayed a different notice: old %+v new %+v", old, n)
		}
		saved[key] = n
		return nil
	}
	x.q.ReportRefusedWith(publish)
	if _, err := sweep(func(Spec) (Spec, string) { return Spec{}, "the original refusal" }); err != nil {
		t.Fatal(err)
	}
	if err := NewRefusalPublisher(x.q, DefaultTeam).Publish(nil); err == nil {
		t.Fatal("acknowledgement failure was not exercised")
	}
	if _, err := x.q.db.Exec(`DROP TRIGGER fail_notice_ack`); err != nil {
		t.Fatal(err)
	}
	x.reopen()
	if err := x.q.RemoveOn(DefaultTeam, x.on.ID); err != nil {
		t.Fatal(err)
	}
	x.q.ReportRefusedWith(publish)
	for range 2 {
		if n, err := sweep(nil); n != 0 || err != nil {
			t.Fatalf("notice of a removed on: %d %v", n, err)
		}
		if err := NewRefusalPublisher(x.q, DefaultTeam).Publish(nil); err != nil {
			t.Fatal(err)
		}
	}
	if calls != 2 || len(saved) != 1 || len(x.heard()) != 0 {
		t.Fatalf("append calls=%d unique notices=%d delivered turns=%d", calls, len(saved), len(x.heard()))
	}
}

func TestRefusalPublicationPassesFailedItemsAndPages(t *testing.T) {
	x := newReportRig(t, OnReportDone)
	for i := range 101 {
		work := Job{Turn: fmt.Sprintf("t_notice_%03d", i), Session: x.builder.Session}
		if _, err := x.q.keepRefusal(x.on.ID, x.coord.Session, work, "refused", nil); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := x.q.db.Exec(`INSERT INTO teams(id, created) VALUES('another-team', 0)`); err != nil {
		t.Fatal(err)
	}
	other, err := x.q.RegisterOn("another-team", OnTurnCompleted, "t_other", "s_other", "", Maker{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := x.q.keepRefusal(other.ID, other.Session, Job{Turn: other.Subject}, "refused", nil); err != nil {
		t.Fatal(err)
	}
	fail := true
	injected := errors.New("injected first-item failure")
	calls, notices := 0, 0
	x.q.ReportRefusedWith(func(n Refusal) error {
		calls++
		if n.On != x.on.ID {
			t.Fatal("published another team's notice")
		}
		if fail && n.Turn == "t_notice_000" {
			return injected
		}
		notices++
		return nil
	})
	publisher := NewRefusalPublisher(x.q, DefaultTeam)
	if err := publisher.Publish(nil); !errors.Is(err, injected) {
		t.Fatal(err)
	}
	if calls != 100 || notices != 99 {
		t.Fatalf("first page: calls=%d notices=%d; want 100 and 99", calls, notices)
	}
	// New arrivals belong to the next finite round. They must not keep its
	// failed first notice behind an ever-growing tail.
	for i := 101; i < 201; i++ {
		if _, err := x.q.keepRefusal(x.on.ID, x.coord.Session,
			Job{Turn: fmt.Sprintf("t_notice_%03d", i)}, "refused", nil); err != nil {
			t.Fatal(err)
		}
	}
	if err := publisher.Publish(nil); err != nil {
		t.Fatal(err)
	}
	if calls != 101 || notices != 100 {
		t.Fatalf("second page: calls=%d notices=%d; want 101 and 100", calls, notices)
	}
	fail = false
	if err := publisher.Publish(nil); err != nil {
		t.Fatal(err)
	}
	if calls != 201 || notices != 200 {
		t.Fatalf("new round: calls=%d notices=%d; want 201 and 200", calls, notices)
	}
	if err := publisher.Publish(nil); err != nil {
		t.Fatal(err)
	}
	if calls != 202 || notices != 201 {
		t.Fatalf("last page: calls=%d notices=%d; want 202 and 201", calls, notices)
	}
}

func TestRefusalPublisherRevisitsAnEarlierHeldRow(t *testing.T) {
	x := newReportRig(t, OnReportDone)
	if _, err := x.q.db.Exec(`INSERT INTO on_fires(on_id, key, created) VALUES(?, 't_held', 0)`, x.on.ID); err != nil {
		t.Fatal(err)
	}
	for i := range 101 {
		if _, err := x.q.keepRefusal(x.on.ID, x.coord.Session,
			Job{Turn: fmt.Sprintf("t_later_%03d", i)}, "refused", nil); err != nil {
			t.Fatal(err)
		}
	}
	var turns []string
	x.q.ReportRefusedWith(func(n Refusal) error { turns = append(turns, n.Turn); return nil })
	publisher := NewRefusalPublisher(x.q, DefaultTeam)
	if err := publisher.Publish(nil); err != nil {
		t.Fatal(err)
	}
	if _, err := x.q.keepRefusal(x.on.ID, x.coord.Session, Job{Turn: "t_held"}, "now refused", nil); err != nil {
		t.Fatal(err)
	}
	if err := publisher.Publish(nil); err != nil {
		t.Fatal(err)
	}
	if len(turns) != 101 {
		t.Fatalf("the first round made %d attempts, want 101", len(turns))
	}
	if err := publisher.Publish(nil); err != nil {
		t.Fatal(err)
	}
	if len(turns) != 102 || turns[101] != "t_held" {
		t.Fatalf("next round missed the earlier row: %v", turns)
	}
}

// A refusal is an outcome of releasing a result, so it must obey the same
// idle/latest-turn guard as a delivered turn. Work queued during the first
// look still holds the result; no notice is owed until a result is due.
func TestRefusalWaitsForWorkQueuedAsDoneReleases(t *testing.T) {
	x, sweep := refusalRig(t, OnReportDone)
	var next Job
	x.q.idleSeen = func() {
		var err error
		next, _, err = x.q.CreateTurnLinked(DefaultTeam, "", Spec{Harness: "claude", Folder: "/x",
			Session: ids.SessionID(x.builder.Session), Prompt: "new work"}, Links{}, testLimits, nil)
		if err != nil {
			t.Fatal(err)
		}
	}
	var notices []Refusal
	x.q.ReportRefusedWith(func(n Refusal) error { notices = append(notices, n); return nil })
	refuse := func(Spec) (Spec, string) { return Spec{}, "agent was removed" }
	if n, err := sweep(refuse); err != nil || n != 0 || len(notices) != 0 {
		t.Fatalf("work queued during release: deliveries=%d notices=%+v err=%v", n, notices, err)
	}
	x.q.idleSeen = nil
	runEnd(t, x.q, x.r, next)
	for range 2 {
		if n, err := sweep(refuse); err != nil || n != 0 {
			t.Fatalf("new work ended: %d %v", n, err)
		}
		if err := NewRefusalPublisher(x.q, DefaultTeam).Publish(nil); err != nil {
			t.Fatal(err)
		}
	}
	if len(notices) != 1 || notices[0].Turn != next.Turn || len(x.heard()) != 0 {
		t.Fatalf("want one refusal of the latest result and no delivery, got %+v", notices)
	}
}

func TestRefusalColumnUpgradeDoesNotInventHistoricalNotices(t *testing.T) {
	x := newReportRig(t, OnReportDone)
	for _, why := range []string{beforeOn, "old refusal"} {
		if _, err := x.q.db.Exec(`INSERT INTO on_fires(on_id, key, error, created) VALUES(?,?,?,0)`,
			x.on.ID, why, why); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := x.q.db.Exec(`DROP INDEX on_fires_refusal; ALTER TABLE on_fires DROP COLUMN refusal`); err != nil {
		t.Fatal(err)
	}
	x.reopen()
	x.q.ReportRefusedWith(func(Refusal) error {
		t.Fatal("migration invented a notice for a historical row")
		return nil
	})
	if err := NewRefusalPublisher(x.q, DefaultTeam).Publish(nil); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := x.q.db.QueryRow(`SELECT COUNT(*) FROM on_fires WHERE on_id = ?`, x.on.ID).Scan(&count); err != nil || count != 2 {
		t.Fatalf("migration changed historical rows: %d %v", count, err)
	}
}
