package isolation

import (
	"context"
	"errors"
	"testing"

	"github.com/staysup/agentbus/workspace"
)

// stopKeeper learns every file, and ends the checkpoint's context during
// the first.
type stopKeeper struct {
	stop  context.CancelFunc
	calls int
}

func (k *stopKeeper) take(*Space, *trees, *treeState, workspace.Hasher) (treeState, int, error) {
	return treeState{}, 0, nil
}

func (k *stopKeeper) learn(ctx context.Context, _ *Space, _ string, _ workspace.File) (string, bool, bool) {
	k.calls++
	k.stop()
	return "", false, ctx.Err() == nil
}

// Learning Base hashes holds the space's lock, so a stopped checkpoint
// stops it: no file is read after the stop, and the stop is the error.
func TestLearnBaseStopsWithTheCheckpoint(t *testing.T) {
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	k := &stopKeeper{stop: stop}
	s := &Space{ID: "job_1", Workdir: t.TempDir()}
	f := workspace.File{Size: MaxFileDiff + 1, Mode: 0o644}
	changed := []fileDiff{{rel: "a.bin", a: f, inA: true}, {rel: "b.bin", a: f, inA: true}}
	if _, err := learnBase(ctx, s, k, changed); !errors.Is(err, context.Canceled) {
		t.Fatalf("want the stop as the error, got %v", err)
	}
	if k.calls != 1 {
		t.Fatalf("read %d files, want 1: the second comes after the stop", k.calls)
	}
}
