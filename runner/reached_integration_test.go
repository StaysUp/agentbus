//go:build integration

package runner

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/staysup/agentbus/blobs"
	"github.com/staysup/agentbus/queue"
)

// A turn's changes that never get through to control's blob store, while
// control answers the runner's other calls (its heartbeats), do not hold the
// turn's end for ever: the turn ends failed, its changes not kept, with
// why. (A store that is away for a while, control's heartbeats not answered
// either, is waited out: TestTurnChangesWaitForControlsBlobStore.)
func TestTurnChangesThatDoNotGetThroughEndNotKept(t *testing.T) {
	sink := &awaySink{fails: 1 << 30}
	defer func(old func(*blobs.Store) blobs.Sink) { worldSink = old }(worldSink)
	worldSink = func(s *blobs.Store) blobs.Sink { sink.Sink = s; return sink }
	w := newWorld(t, 1)
	pinCopy(t)
	src := t.TempDir()
	write(t, filepath.Join(src, "a.txt"), "v1\n")
	j := w.create(t, queue.Spec{Harness: "claude", Folder: src, Isolate: true, Prompt: "write b.txt two"})
	w.release()
	waitFor(t, "the turn ended", func() bool { return w.job(t, j.ID).Ended != nil })
	n := w.job(t, j.ID)
	if n.State != queue.Failed || !strings.Contains(string(n.Result), changesUnsent) {
		t.Fatalf("the turn %s %s: %s; want failed, its changes not kept", n.State, n.Reason, n.Result)
	}
}
