package runner

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/workspace"
)

// keyOf is the copy key a test names by its string.
func keyOf(t testing.TB, s string) workspace.CopyKey {
	t.Helper()
	k, ok := workspace.ParseKey(s)
	if !ok {
		t.Fatalf("no key has the shape %q", s)
	}
	return k
}

// sessionTouch is what a job of session alone touches.
func sessionTouch(session string) touch {
	return touch{names: []string{stateName, session}}
}

// copyTouch is what a job of copy key alone touches.
func copyTouch(t testing.TB, key string) touch {
	return touch{names: []string{stateName}, copy: keyOf(t, key)}
}

// runHeld runs job as runAttempt does: its start, its copy's line, then its
// end while it holds the copy, then the release.
func runHeld(t testing.TB, r *Runner, job queue.Job) {
	t.Helper()
	at := &attempt{r: r, job: job, cancel: make(chan struct{}), stale: make(chan struct{})}
	tc := touchOf(job)
	r.beginJob(job, tc)
	release, ok := r.holdCopy(context.Background(), at)
	if !ok {
		t.Fatal("the job could not hold its copy")
	}
	r.endJob(job, at.copyHeld, tc)
	release()
}

// writeRecord writes a copy's record as isolation keeps it: space id, and
// key when it is not the id ("" keeps none, as a copy made before keys).
func writeRecord(t testing.TB, copies, id, key string) {
	t.Helper()
	rec := map[string]string{"id": id, "backend": "copy"}
	if key != "" {
		rec["key"] = key
	}
	b, err := json.Marshal(rec)
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(copies, ".isolation", id, "space.json")
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, b, 0o600); err != nil {
		t.Fatal(err)
	}
}
