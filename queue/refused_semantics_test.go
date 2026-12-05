package queue

import (
	"errors"
	"testing"

	"github.com/staysup/agentbus/ids"
)

// These regression cases use the real durable queue and injected record-write
// failures. They do not start an agent or claim an end-to-end UI check.
func TestRefusalNoticeDoesNotHoldDependentWork(t *testing.T) {
	for _, mode := range []string{"once", OnReportEvery, OnReportDone} {
		t.Run(mode, func(t *testing.T) {
			x := newReportRig(t, OnReportDone)
			b := x.start(x.builder)
			review, err := askTurn(x.q, asked(x.builder.Session, x.builder.Turn, x.coord.Session, 2), "")
			if err != nil {
				t.Fatal(err)
			}
			maker := Maker{Session: x.builder.Session, Turn: "missing-asking-turn"}
			var inner On
			if mode == "once" {
				inner, err = x.q.RegisterOn(DefaultTeam, OnTurnCompleted, review.Turn, x.builder.Session, "", maker)
			} else {
				inner, err = x.q.RegisterWatchOn(DefaultTeam, OnTurnCompleted, OnFilter{Session: review.Session},
					x.builder.Session, mode, "", maker, nil, x.last())
			}
			if err != nil {
				t.Fatal(err)
			}
			// The dependent is visited BEFORE the failing watch. This isolates
			// the dependency rule from skipping later watches on an error.
			if _, err := x.q.db.Exec(`UPDATE ons SET created = CASE WHEN id = ? THEN 1 ELSE 2 END`, x.on.ID); err != nil {
				t.Fatal(err)
			}
			x.end(b, x.builder, Finished)
			r := x.start(review)
			x.end(r, review, Finished)
			injected := errors.New("injected notice write failure")
			fail, notices := true, 0
			report := func(n Refusal) error {
				on, session, turn, why := n.On, n.Session, n.Turn, n.Reason
				if on != inner.ID || session != x.builder.Session || turn != review.Turn {
					t.Fatalf("unexpected refusal: %s %s %s %q", on, session, turn, why)
				}
				if fail {
					return injected
				}
				notices++
				return nil
			}
			sweep := func() error {
				if mode == "once" {
					_, err := x.q.FireOns(DefaultTeam, jobEnded(x.q), nil, nil, nil)
					return err
				}
				_, err := x.q.FireWatchOns(DefaultTeam, x.read, nil, nil, nil)
				return err
			}
			x.q.ReportRefusedWith(report)
			for i := range 2 {
				if err := sweep(); err != nil {
					t.Fatalf("scheduling %d: %v", i, err)
				}
				if mode == "once" {
					_, err := x.q.FireWatchOns(DefaultTeam, x.read, nil, nil, nil)
					if err != nil {
						t.Fatal(err)
					}
				}
				if err := NewRefusalPublisher(x.q, DefaultTeam).Publish(nil); !errors.Is(err, injected) {
					t.Fatalf("failed publication %d: %v", i, err)
				}
				if busy, err := done(x.q.db, DefaultTeam, x.on.ID, x.builder.Session); err != nil || busy {
					t.Fatalf("dependent busy=%v, err=%v; want idle", busy, err)
				}
				if i == 1 && len(x.heard()) != 1 {
					t.Fatal("dependent did not report while the notice failed")
				}
				x.reopen()
				x.q.ReportRefusedWith(report)
			}
			fail = false
			if err := sweep(); err != nil {
				t.Fatal(err)
			}
			if err := NewRefusalPublisher(x.q, DefaultTeam).Publish(nil); err != nil {
				t.Fatal(err)
			}
			x.fire()
			if notices != 1 || len(x.heard()) != 1 || len(deliveriesOf(t, x.q, x.builder.Session)) != 0 {
				t.Fatalf("recovery: notices=%d coordinator=%d builder=%d", notices, len(x.heard()),
					len(deliveriesOf(t, x.q, x.builder.Session)))
			}
			t.Log("notice publication failed across reopen; coordinator heard builder before notice recovery; recovery adds one notice, no new turn")
		})
	}
}

// Both watches have no dependency on each other. Only their sweep order
// changes. A failed notice must not skip the healthy watch in either order.
func TestRefusalNoticeDoesNotHoldUnrelatedWork(t *testing.T) {
	for _, failingFirst := range []bool{false, true} {
		name := "healthy_first"
		if failingFirst {
			name = "failing_first"
		}
		t.Run(name, func(t *testing.T) {
			x := newReportRig(t, OnReportDone)
			b := x.start(x.builder)
			other := job(t, x.q, "")
			bad, err := x.q.RegisterWatchOn(DefaultTeam, OnTurnCompleted, OnFilter{Session: other.Session},
				x.coord.Session, OnReportDone, "", Maker{Turn: "missing-asking-turn"}, nil, x.last())
			if err != nil {
				t.Fatal(err)
			}
			first := x.on.ID
			if failingFirst {
				first = bad.ID
			}
			if _, err := x.q.db.Exec(`UPDATE ons SET created = CASE WHEN id = ? THEN 1 ELSE 2 END`, first); err != nil {
				t.Fatal(err)
			}
			x.end(b, x.builder, Finished)
			runEnd(t, x.q, x.r, other)
			injected := errors.New("injected notice write failure")
			x.q.ReportRefusedWith(func(Refusal) error { return injected })
			for range 2 {
				if _, err := x.q.FireWatchOns(DefaultTeam, x.read, nil, nil, nil); err != nil {
					t.Fatal(err)
				}
				if err := NewRefusalPublisher(x.q, DefaultTeam).Publish(nil); !errors.Is(err, injected) {
					t.Fatal(err)
				}
			}
			want := 1
			if len(x.heard()) != want {
				t.Fatalf("unrelated deliveries=%d, want %d", len(x.heard()), want)
			}
			t.Logf("two ticks with notice-write failure: unrelated delivered=%d", len(x.heard()))
			x.q.ReportRefusedWith(func(Refusal) error { return nil })
			if err := NewRefusalPublisher(x.q, DefaultTeam).Publish(nil); err != nil {
				t.Fatal(err)
			}
			x.fire()
			if len(x.heard()) != 1 {
				t.Fatalf("after recovery unrelated delivered=%d, want 1", len(x.heard()))
			}
		})
	}
}

// A result was already selected and refused, then its notice write failed.
// Ending another turn before retry must not erase that observable refusal.
// This regression fails on 157f14a for done.
func TestRefusalOwedNoticeSurvivesANewerResult(t *testing.T) {
	for _, mode := range []string{OnReportEvery, OnReportDone} {
		t.Run(mode, func(t *testing.T) {
			x := newReportRig(t, mode)
			b := x.start(x.builder)
			x.end(b, x.builder, Finished)
			injected := errors.New("injected notice write failure")
			attempts := []string{}
			notices := map[string]int{}
			var original Refusal
			report := func(n Refusal) error {
				attempts = append(attempts, n.Turn)
				if len(attempts) == 1 {
					original = n
					return injected
				}
				if n.Turn == x.builder.Turn && n != original {
					t.Fatalf("the owed notice changed: %+v, want %+v", n, original)
				}
				notices[n.Turn]++
				return nil
			}
			reason := "agent was removed"
			refuse := func(Spec) (Spec, string) { return Spec{}, reason }
			x.q.ReportRefusedWith(report)
			if _, err := x.q.FireWatchOns(DefaultTeam, x.read, nil, nil, refuse); err != nil {
				t.Fatal(err)
			}
			if err := NewRefusalPublisher(x.q, DefaultTeam).Publish(nil); !errors.Is(err, injected) {
				t.Fatalf("first write: %v", err)
			}
			x.reopen()
			x.q.ReportRefusedWith(report)
			reason = "a different refusal for the newer result"
			next, _, err := x.q.CreateTurnLinked(DefaultTeam, "", Spec{Harness: "claude", Folder: "/x",
				Session: ids.SessionID(x.builder.Session), Prompt: "newer result"}, Links{}, testLimits, nil)
			if err != nil {
				t.Fatal(err)
			}
			runEnd(t, x.q, x.r, next)
			for range 3 {
				if _, err := x.q.FireWatchOns(DefaultTeam, x.read, nil, nil, refuse); err != nil {
					t.Fatal(err)
				}
				if err := NewRefusalPublisher(x.q, DefaultTeam).Publish(nil); err != nil {
					t.Fatal(err)
				}
			}
			t.Logf("old=%s newer=%s reporter attempts=%v notices: old=%d newer=%d delivered turns=%d",
				x.builder.Turn, next.Turn, attempts, notices[x.builder.Turn], notices[next.Turn], len(x.heard()))
			if notices[x.builder.Turn] != 1 || notices[next.Turn] != 1 || len(x.heard()) != 0 {
				t.Fatalf("owed refusal lost: old=%d newer=%d deliveries=%d; want one notice for each refused attempt and no delivery",
					notices[x.builder.Turn], notices[next.Turn], len(x.heard()))
			}
		})
	}
}
