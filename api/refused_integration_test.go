//go:build integration

package api

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/jobs"
	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/settings"
	"github.com/staysup/agentbus/store"
)

// A reply an on over a session would deliver once its request tree has
// reached the cost cap is not delivered, and the session it was for hears why
// (#122): delivery.refused, with the cap. The tree is
// TestSelfWatchHeldToTheCostCap's: a $0.25 cap and $0.30 spent. The on is the
// public one (POST /api/v0/ons), made by the person's turn with its own token,
// and control's scheduling and publication stages are driven separately.

// failRefused is the record with its first delivery.refused write failing,
// as a record that is briefly unwritable. Every other write goes through.
type failRefused struct {
	*store.Store
	failed      atomic.Int32
	afterAppend bool
}

func (f *failRefused) AppendOnce(e event.Event) (bool, error) {
	if e.Kind == event.DeliveryRefused && f.failed.CompareAndSwap(0, 1) {
		if f.afterAppend {
			if _, err := f.Store.AppendOnce(e); err != nil {
				return false, err
			}
		}
		return false, errors.New("injected: the record is not writable")
	}
	return f.Store.AppendOnce(e)
}

// capWatch makes the tree on s: the person's turn, an on it registers over its
// own session into a new session, $0.30 spent by the turn, and the turn ended
// and in the record. It answers the env, the turn and the session the on
// delivers to; the on has not fired.
func capWatch(t *testing.T, s stack, report string) (*env, Started, string) {
	t.Helper()
	s.permissions = filepath.Join(t.TempDir(), settings.PolicyFile)
	if err := os.WriteFile(s.permissions, []byte("[limits]\nmax_cost_usd_per_tree = 0.25\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	e, dir := askEnvOf(t, s)
	p := e.firstTurn(t, gitRepo(t), "claude", "parent", true)
	ptok := tokenOf(t, dir, "parent")
	// This session receives the parent's result. An automatic report back
	// to the parent would make the explicit on below a cycle.
	code, out := as(t, e, ptok, "POST", "/api/v0/sessions", `{"report":"none"}`)
	var sc SessionCreated
	if code != 201 || json.Unmarshal([]byte(out), &sc) != nil {
		t.Fatalf("open a session: %d %s", code, out)
	}
	if code, out := as(t, e, ptok, "POST", "/api/v0/ons", `{"event":"turn.completed","filter":{"session":"`+p.Session+`"},"session":"`+sc.Session+`","report":"`+report+`"}`); code != 201 {
		t.Fatalf("an on: %d %s", code, out)
	}
	cost := 0.30
	if _, err := e.store.AppendOnce(event.Event{ID: "mr-" + p.Turn, Kind: event.ModelResponded, Time: time.Now().UTC(),
		Session: p.Session, Turn: p.Turn, CostUSD: &cost}); err != nil {
		t.Fatal(err)
	}
	release(dir, "parent")
	waitEnded(t, e, p.Turn)
	if _, _, err := jobs.RecordTurnEnds(e.q, e.store, nil, time.Now().Add(time.Hour), 200); err != nil {
		t.Fatal(err)
	}
	if ended, err := e.store.Ended(p.Turn); err != nil || !ended {
		t.Fatalf("the turn's end is not in the record: %v %v", ended, err)
	}
	return e, p, sc.Session
}

// refusedIn reads session's delivery.refused and counts its turns, through
// the API.
func refusedIn(t *testing.T, e *env, session string) ([]event.Event, int) {
	t.Helper()
	code, out := as(t, e, token, "GET", "/api/v0/sessions/"+session+"/events?kind=delivery.refused", "")
	var page struct {
		Events []event.Event `json:"events"`
	}
	if code != 200 || json.Unmarshal([]byte(out), &page) != nil {
		t.Fatalf("session events: %d %s", code, out)
	}
	code, out = as(t, e, token, "GET", "/api/v0/turns?session="+session, "")
	var list struct {
		Turns []json.RawMessage `json:"turns"`
	}
	if code != 200 || json.Unmarshal([]byte(out), &list) != nil {
		t.Fatalf("turns: %d %s", code, out)
	}
	return page.Events, len(list.Turns)
}

// heldOnce checks the session the on was for: one notice, of the cost cap,
// naming the turn whose reply it was, and no turn, shown or queued.
func heldOnce(t *testing.T, e *env, p Started, session string) {
	t.Helper()
	got, turns := refusedIn(t, e, session)
	if len(got) != 1 {
		t.Fatalf("the receiving session has %d delivery.refused, want 1: %+v", len(got), got)
	}
	if n := got[0]; !strings.Contains(n.Error, "may cost at most $0.25") || n.Origin == nil || n.Origin.Turn != p.Turn {
		t.Fatalf("the notice is %+v, want the $0.25 cap and the parent's turn as the work", n)
	}
	if turns != 0 {
		t.Fatalf("the receiving session has %d turns, want none", turns)
	}
	queued, err := e.q.List(queue.DefaultTeam, queue.Filter{Session: session}, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(queued) != 0 {
		t.Fatalf("the receiving session has %d jobs queued, want none: %+v", len(queued), queued)
	}
}

func TestCostCapRefusalReachesTheWatchingSession(t *testing.T) {
	e, p, into := capWatch(t, stack{}, queue.OnReportDone)
	if _, err := e.q.FireWatchOns(queue.DefaultTeam, recordReader(e.store), nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	if err := queue.NewRefusalPublisher(e.q, queue.DefaultTeam).Publish(nil); err != nil {
		t.Fatal(err)
	}
	heldOnce(t, e, p, into)
}

// The notice's write fails once, before or after the event reached the store.
// Both reporting modes keep the exact
// notice pending independently of the acknowledged result. Test the
// observable outcome rather than the cursor or held result.
func TestRefusedNoticeSurvivesAFailedWrite(t *testing.T) {
	for _, report := range []string{queue.OnReportEvery, queue.OnReportDone} {
		for _, afterAppend := range []bool{false, true} {
			name := report + "/before_append"
			if afterAppend {
				name = report + "/after_append"
			}
			t.Run(name, func(t *testing.T) {
				var rec *failRefused
				e, p, into := capWatch(t, stack{record: func(st *store.Store) jobs.Recorder {
					rec = &failRefused{Store: st, afterAppend: afterAppend}
					return rec
				}}, report)
				read := recordReader(e.store)
				n, err := e.q.FireWatchOns(queue.DefaultTeam, read, nil, nil, nil)
				if n != 0 || err != nil || rec.failed.Load() != 0 {
					t.Fatalf("scheduling entered publication: deliveries=%d err=%v attempts=%d", n, err, rec.failed.Load())
				}
				publisher := queue.NewRefusalPublisher(e.q, queue.DefaultTeam)
				err = publisher.Publish(nil)
				if rec.failed.Load() != 1 {
					t.Fatal("the injected failure did not happen")
				}
				if err == nil || !strings.Contains(err.Error(), "injected") {
					t.Fatalf("publication: %v; want the injected write error", err)
				}
				want := 0
				if afterAppend {
					want = 1
				}
				if got, turns := refusedIn(t, e, into); len(got) != want || turns != 0 {
					t.Fatalf("after the failed write: notices %+v, turns %d; want %d notices and no turns", got, turns, want)
				}
				for range 2 {
					if n, err := e.q.FireWatchOns(queue.DefaultTeam, read, nil, nil, nil); n != 0 || err != nil {
						t.Fatalf("recovery sweep: %d, %v", n, err)
					}
					if err := publisher.Publish(nil); err != nil {
						t.Fatal(err)
					}
					heldOnce(t, e, p, into)
				}
			})
		}
	}
}
