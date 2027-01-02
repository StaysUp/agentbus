package runner

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"net/http"
	"os"
	"strings"
	"sync"
	"testing"

	"github.com/staysup/agentbus/jobs"
	"github.com/staysup/agentbus/queue"
)

// staleControl is control that has decided the attempt's end (its lease ran
// out, another attempt runs the turn): it answers the attempt's heartbeat
// 409 stale, as jobs.queueError does, and counts every other call of the
// attempt that reaches it.
type staleControl struct {
	mu    sync.Mutex
	after []string
}

func (c *staleControl) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	markControl(w)
	op, ok := strings.CutPrefix(r.URL.Path, "/api/v0/runner/attempts/att_1/")
	switch {
	case !ok:
		w.Write([]byte(`{}`))
	case op == "heartbeat":
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusConflict)
		_ = json.NewEncoder(w).Encode(jobs.JobError{Error: "this attempt is no longer current: stop its work", Stale: true})
	default:
		// A lost attempt's record still goes, through the outbox: control
		// takes its calls' events late (jobs/record.go). Its end does not.
		if op != "record" {
			c.mu.Lock()
			c.after = append(c.after, op)
			c.mu.Unlock()
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusConflict)
		_ = json.NewEncoder(w).Encode(jobs.JobError{Error: "this attempt is no longer current: stop its work", Stale: true})
	}
}

// A turn's end whose first heartbeat control answers stale stops there: the
// attempt is no longer control's (lease.go), so its changes, events and
// finish are not sent, and its kept end goes (finish: "Once the attempt is
// gone ... nothing is kept").
func TestAnEndWhoseHeartbeatIsAnsweredStaleStops(t *testing.T) {
	c := &staleControl{}
	r, at := endWorld(t, c)
	r.clock = noWait
	at.finish(context.Background(), queue.Finish{Status: queue.Finished, Session: "s1", Result: []byte(`{"state":"finished"}`)})
	c.mu.Lock()
	after := c.after
	c.mu.Unlock()
	if len(after) > 0 {
		t.Fatalf("control answered the end's heartbeat stale, and the runner still sent %v", after)
	}
	if !at.gone() {
		t.Fatal("control answered the end's heartbeat stale, and the attempt is not gone")
	}
	if _, err := os.Stat(r.keptPath("att_1")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("the end of an attempt control ended is still kept: %v", err)
	}
}
