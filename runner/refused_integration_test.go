//go:build integration

package runner

import (
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/staysup/agentbus/queue"
)

// Control is upgraded under a runner that runs a turn, and refuses the
// runner's next take. The turn is not stopped for it: it goes on to its own
// end and is finished as any turn is. The runner starts no job queued
// meanwhile, and Run returns control's reason once the turn has ended.
func TestRefusedRunnerLetsItsTurnEnd(t *testing.T) {
	var upgraded atomic.Bool
	var takes atomic.Int32
	worldPlane = func(control http.Handler) http.Handler {
		older := olderRunner(control, &takes)
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if upgraded.Load() {
				older.ServeHTTP(w, r)
				return
			}
			control.ServeHTTP(w, r)
		})
	}
	defer func() { worldPlane = func(control http.Handler) http.Handler { return control } }()
	w := newWorld(t, 2)
	id := w.create(t, queue.Spec{Harness: "claude", Prompt: "hold", Model: "haiku"}).ID
	waitFor(t, "the turn", func() bool { return len(w.runs()) == 1 })

	upgraded.Store(true)
	select {
	case <-w.r.refused:
	case <-time.After(15 * time.Second):
		t.Fatal("the runner did not take control's refusal as one")
	}
	later := w.create(t, queue.Spec{Harness: "claude", Prompt: "hold", Model: "haiku"}).ID
	time.Sleep(300 * time.Millisecond) // longer than a take waits (MaxWait)
	select {
	case <-w.done:
		t.Fatal("Run returned while its turn still ran")
	default:
	}
	if j := w.job(t, id); j.Ended != nil {
		t.Fatalf("the running turn was ended at the refusal: %+v %s", j, j.Result)
	}
	if n := len(w.runs()); n != 1 {
		t.Fatalf("%d turns started, want 1: a refused runner took a job", n)
	}

	w.release()
	waitFor(t, "the turn's end", func() bool { return w.job(t, id).Ended != nil })
	if j := w.job(t, id); j.State != queue.Finished || result(t, j).State != "finished" {
		t.Fatalf("the turn did not end as finished: %+v %s", j, j.Result)
	}
	select {
	case <-w.done:
	case <-time.After(15 * time.Second):
		t.Fatal("Run did not return once its turn had ended")
	}
	if w.ended == nil || !strings.Contains(w.ended.Error(), sameRelease) {
		t.Fatalf("Run returned %v, want control's reason (%q)", w.ended, sameRelease)
	}
	// The later job never started. Control may have handed it to a take the
	// runner gave up as it was refused: a job taken with no runner, which
	// control queues again when its lease runs out (runner.loop).
	if n := len(w.runs()); n != 1 {
		t.Fatalf("%d turns started, want 1: a refused runner ran a job", n)
	}
	for _, a := range w.job(t, later).Attempts {
		if a.Started != nil {
			t.Fatalf("a job queued after the refusal was started: %+v", a)
		}
	}
}
