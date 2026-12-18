package api

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/staysup/agentbus/queue"
)

// Close answers at once with the queued close, as POST /api/v0/turns does
// (0.6.7). It waited up to TurnWait (30 seconds by default) for the close to
// run, so a caller closing a dozen workspaces waited minutes.
func TestCloseAnswersQueuedAtOnce(t *testing.T) {
	t.Parallel()
	var later atomic.Int64 // how far the queue's clock is ahead
	e := newJobsEnvAt(t, func() time.Time { return time.Now().Add(time.Duration(later.Load())) })
	e.api.cfg.TurnWait = time.Hour // a route that waited would not answer
	e.q.ReadAppliedWith(e.store.Applied)
	ref, machine := e.folderRef(t, "/tmp")
	ws := e.makeWorkspace(t, ref, machine, true)
	// A runner of the folder's machine is seen, so a close can be queued for
	// it. Nothing takes the close. The folder's reporter row is not seen for
	// a while first: an enroll does not take a machine whose runner is live.
	later.Store(int64(queue.RunnerFresh + time.Second))
	r := e.req(t, "POST", "/api/v0/runner/register", strings.NewReader(
		`{"name":"r","capacity":1,"protocol":13,"capabilities":{"machine":"`+machine+`"}}`))
	r.Header.Set("Authorization", "Bearer "+enrollTok)
	if resp, raw := do(t, r); resp.StatusCode != http.StatusCreated {
		t.Fatalf("register: %d %s", resp.StatusCode, raw)
	}
	resp, err := http.DefaultClient.Do(e.req(t, "POST", "/api/v0/workspaces/"+ws+"/close", nil))
	if err != nil {
		t.Fatalf("close: %v, want an answer at once", err)
	}
	raw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	var st CloseState
	if err := json.Unmarshal(raw, &st); err != nil || resp.StatusCode != http.StatusAccepted || st.State != "queued" {
		t.Fatalf("close: %d %s, want 202 queued", resp.StatusCode, raw)
	}
	// A second close while the first waits is refused, as before.
	if resp, raw := do(t, e.req(t, "POST", "/api/v0/workspaces/"+ws+"/close", nil)); resp.StatusCode != http.StatusConflict {
		t.Fatalf("second close: %d %s, want 409", resp.StatusCode, raw)
	}
}
