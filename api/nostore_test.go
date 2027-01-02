package api

import (
	"net/http"
	"testing"
	"time"

	"github.com/staysup/agentbus/event"
)

// Reads of a turn's details and model calls return recorded session
// data, so responses carrying them are not stored by caches.
func TestTurnReadsNoStore(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	now := time.Now().UTC()
	for _, ev := range []event.Event{
		{ID: "evt_1", Kind: event.TurnStarted, Time: now, Session: "s1", Turn: "t_1", Text: "go", Harness: "claude"},
		{ID: "evt_2", Kind: event.ModelRequested, Time: now, Session: "s1", Turn: "t_1", Exchange: "x-1", Model: "m"},
		{ID: "evt_3", Kind: event.ModelResponded, Time: now, Session: "s1", Turn: "t_1", Exchange: "x-1", Status: 200, Text: "done"},
	} {
		if _, _, err := e.store.Append(ev); err != nil {
			t.Fatal(err)
		}
	}
	for _, path := range []string{
		"/api/v0/turns/t_1",
		"/api/v0/turns/t_1/calls",
	} {
		resp, body := do(t, e.req(t, "GET", path, nil))
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("%s: %d %s", path, resp.StatusCode, body)
		}
		if got := resp.Header.Get("Cache-Control"); got != "no-store" {
			t.Errorf("%s: Cache-Control %q, want no-store", path, got)
		}
	}
}
