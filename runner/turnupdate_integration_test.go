//go:build integration

package runner

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/staysup/agentbus/blobs"
	"github.com/staysup/agentbus/queue"
)

// refusingSink is control's blob store that, once period is set, answers
// period-1 asks and refuses the one after, again and again: with period-1
// the asks a turn's own changeset takes, each try gets its changeset in and
// has its merge refused.
type refusingSink struct {
	blobs.Sink
	asks, period atomic.Int32
}

func (s *refusingSink) Missing(ctx context.Context, hs []string) ([]string, error) {
	n := s.asks.Add(1)
	if p := s.period.Load(); p > 0 && n%p == 0 {
		return nil, errors.New("blobs: missing answered 413")
	}
	return s.Sink.Missing(ctx, hs)
}

// A turn whose merge control's store keeps refusing ends failed, saying why
// in plain words, though its own changes went in (review t_a0ad5e09395fba35
// P2: the refusal was only logged, and the turn ended finished with a
// changeset on top of a baseline control never got). A turn never ends
// finished unless control holds the baseline its changes are applied
// against.
func TestTurnNeverFinishesWithoutItsUpdate(t *testing.T) {
	w := newUpdateWorld(t)
	control := &finishes{}
	sink := &refusingSink{Sink: w.store}
	r := w.runner(t, control, sink)
	at := w.attempt(r)
	w.updated(t, at)
	// How many asks the turn's own changeset takes, measured: the sink then
	// refuses the ask after them, the merge's first, in every try.
	at.agentEnded()
	at.localChanges()
	if !at.endOK {
		t.Fatal("the turn's changes could not be read")
	}
	if _, err := r.publish(context.Background(), w.space, at.endChanges.To); err != nil {
		t.Fatal(err)
	}
	own := sink.asks.Swap(0)
	if own == 0 {
		t.Fatal("the changeset asked control's store nothing")
	}
	sink.period.Store(own + 1)
	at.finish(context.Background(), queue.Finish{Status: queue.Finished, Session: "s1", Result: []byte(`{"state":"finished"}`)})
	call, res := control.only(t)
	if call.Status != queue.Failed || call.Reason != ReasonChangesNotKept {
		t.Fatalf("the turn ended %s (%s), want failed (%s): %s", call.Status, call.Reason, ReasonChangesNotKept, call.Result)
	}
	if !strings.Contains(res.Error, "could not be sent to control") || !strings.Contains(res.Error, "cannot be applied") {
		t.Fatalf("the failed turn says %q", res.Error)
	}
	if res.Changeset != "" || len(res.Updates) != 0 {
		t.Fatalf("the failed turn still names a changeset or an update: %s", call.Result)
	}
}
