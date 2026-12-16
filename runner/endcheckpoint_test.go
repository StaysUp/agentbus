package runner

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/staysup/agentbus/queue"
)

// A turn whose end checkpoint fails (a folder it saw before can no longer be
// listed) ends failed, as changes not kept, with the checkpoint's own plain
// reason on the record, never finished with an empty diff: the person, seeing
// no changes, could close the copy and lose the turn's work. This holds with
// a store for its changes or without one.
func TestEndCheckpointFailureIsRecorded(t *testing.T) {
	for _, withSink := range []bool{true, false} {
		name := "without a store"
		if withSink {
			name = "with a store"
		}
		t.Run(name, func(t *testing.T) {
			w := newUpdateWorldWith(t, func(folder string) {
				write(t, filepath.Join(folder, "data", "seed.sql"), "insert\n")
			})
			control := &finishes{}
			r := w.runner(t, control, nil)
			if withSink {
				r = w.runner(t, control, w.store)
			}
			at := w.attempt(r)
			write(t, filepath.Join(w.space.Dir, "a.txt"), "edited\n")
			locked := filepath.Join(w.space.Dir, "data")
			if err := os.Chmod(locked, 0); err != nil {
				t.Fatal(err)
			}
			defer os.Chmod(locked, 0o755)
			if _, err := os.ReadDir(locked); err == nil {
				t.Skip("this process lists every folder")
			}
			at.finish(context.Background(), queue.Finish{Status: queue.Finished, Session: "s1", Result: []byte(`{"state":"finished"}`)})
			call, res := control.only(t)
			if call.Status != queue.Failed || call.Reason != ReasonChangesNotKept {
				t.Fatalf("the turn ended %s (%s), want failed (%s): %s", call.Status, call.Reason, ReasonChangesNotKept, call.Result)
			}
			if !strings.Contains(res.Error, "could not be read") || strings.Contains(res.Error, "sent to control") {
				t.Fatalf("the reason on the record: %q, want the checkpoint's own", res.Error)
			}
		})
	}
}
