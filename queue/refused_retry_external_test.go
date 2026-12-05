package queue_test

import (
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/staysup/agentbus/queue"
)

// A failed refusal report must retain the saved notice. Exercise all three
// delivery paths through the queue's public interface: one-shot, every turn,
// and the held result released when a session is done. No runner process or
// event store is needed; the record reader supplies the ended turn's event.
func TestRefusedDeliveryRetriesSavedNotice(t *testing.T) {
	for _, report := range []string{"once", queue.OnReportEvery, queue.OnReportDone} {
		t.Run(report, func(t *testing.T) {
			now := time.Date(2026, 12, 5, 0, 0, 0, 0, time.UTC)
			path := filepath.Join(t.TempDir(), "jobs.db")
			q, err := queue.Open(path, func() time.Time { return now })
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { q.Close() })
			r, err := q.RegisterRunner(queue.DefaultTeam, "fixture", []string{"agent:claude"}, "fixture", nil)
			if err != nil {
				t.Fatal(err)
			}
			create := func() queue.Job {
				t.Helper()
				j, _, err := q.Create(queue.DefaultTeam, queue.KindTurn, "",
					queue.Spec{Harness: "claude", Folder: "/fixture", Prompt: "work"}, queue.Links{})
				if err != nil {
					t.Fatal(err)
				}
				return j
			}
			target, work := create(), create()
			var on queue.On
			if report == "once" {
				on, err = q.RegisterOn(queue.DefaultTeam, queue.OnTurnCompleted, work.Turn, target.Session, "", queue.Maker{})
			} else {
				on, err = q.RegisterWatchOn(queue.DefaultTeam, queue.OnTurnCompleted,
					queue.OnFilter{Session: work.Session}, target.Session, report, "", queue.Maker{}, nil, 0)
			}
			if err != nil {
				t.Fatal(err)
			}
			// Finish both fixture turns through the runner protocol's queue
			// operations. No program is started and no folder is read.
			for range 2 {
				_, a, ok, _, err := q.Take(r.ID, time.Minute, queue.LaneInteractive)
				if err != nil || !ok {
					t.Fatalf("take: %v, %v", ok, err)
				}
				if _, cancel, err := q.Start(r.ID, a.ID, a.Number, time.Minute); err != nil || cancel {
					t.Fatalf("start: cancel %v, %v", cancel, err)
				}
				if _, err := q.End(r.ID, a.ID, a.Number, queue.Finish{Status: queue.Finished}); err != nil {
					t.Fatal(err)
				}
			}
			injected := errors.New("injected refusal write failure")
			calls, notices := 0, 0
			const why = "agent was removed"
			reportRefused := func(n queue.Refusal) error {
				id, session, turn, reason := n.On, n.Session, n.Turn, n.Reason
				if id != on.ID || session != target.Session || turn != work.Turn || reason != why {
					t.Fatalf("wrong refusal: %s %s %s %q", id, session, turn, reason)
				}
				calls++
				if calls == 1 {
					return injected
				}
				notices++
				return nil
			}
			q.ReportRefusedWith(reportRefused)
			restart := func() {
				t.Helper()
				if err := q.Close(); err != nil {
					t.Fatal(err)
				}
				q, err = queue.Open(path, func() time.Time { return now })
				if err != nil {
					t.Fatal(err)
				}
				q.ReportRefusedWith(reportRefused)
			}
			agent := func(queue.Spec) (queue.Spec, string) { return queue.Spec{}, why }
			sweep := func() (int, error) {
				if report == "once" {
					return q.FireOns(queue.DefaultTeam, func(turn string) (bool, error) {
						return turn == work.Turn, nil
					}, nil, nil, agent)
				}
				return q.FireWatchOns(queue.DefaultTeam, func(kind string, after int64, limit int) ([]queue.RecordEvent, error) {
					if kind == "turn.ended" && after < 1 {
						return []queue.RecordEvent{{ID: "ended-work", Seq: 1, Turn: work.Turn}}, nil
					}
					return nil, nil
				}, nil, nil, agent)
			}
			if n, err := sweep(); n != 0 || err != nil {
				t.Errorf("scheduling: deliveries %d, error %v; want 0 and no error", n, err)
			}
			if err := queue.NewRefusalPublisher(q, queue.DefaultTeam).Publish(nil); !errors.Is(err, injected) {
				t.Fatalf("failed report: %v; want the write error", err)
			}
			if calls != 1 || notices != 0 {
				t.Fatalf("failed report: calls %d, notices %d", calls, notices)
			}
			for range 2 {
				restart()
				if n, err := sweep(); n != 0 || err != nil {
					t.Fatalf("recovery: deliveries %d, error %v", n, err)
				}
				if err := queue.NewRefusalPublisher(q, queue.DefaultTeam).Publish(nil); err != nil {
					t.Fatal(err)
				}
			}
			if calls != 2 || notices != 1 {
				t.Fatalf("recovery: calls %d, notices %d; want 2 and 1", calls, notices)
			}
			jobs, err := q.List(queue.DefaultTeam, queue.Filter{Session: target.Session}, 10)
			if err != nil || len(jobs) != 1 || jobs[0].ID != target.ID {
				t.Fatalf("a refusal queued a turn: %+v, %v", jobs, err)
			}
			t.Logf("first write failed; after restart reported once; after another restart did nothing; no delivery turn")
		})
	}
}
