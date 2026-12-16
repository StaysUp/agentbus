//go:build integration

package isolation

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/staysup/agentbus/blobs"
	"github.com/staysup/agentbus/connector"
	"github.com/staysup/agentbus/folders"
)

// slowBlobs reads each blob after a pause, as a store on another machine does.
type slowBlobs struct{ BlobSource }

func (s slowBlobs) Open(ctx context.Context, h string) (io.ReadCloser, error) {
	time.Sleep(50 * time.Millisecond)
	return s.BlobSource.Open(ctx, h)
}

// The snapshot a copy is built from is taken when its last file is written,
// not when it began: a file's change time is after its start, and a
// checkpoint trusts a hash only for a file changed before the snapshot.
func TestMaterialiseIsTakenAfterItsFilesAreWritten(t *testing.T) {
	src := t.TempDir()
	files := map[string]string{}
	for i := range 8 {
		files[fmt.Sprintf("f%d", i)] = fmt.Sprint(i)
	}
	fixture(t, src, files)
	dir := t.TempDir()
	reg, _ := folders.Open(filepath.Join(dir, "folders.json"))
	ref, _ := reg.Register(src)
	st, _ := blobs.Open(filepath.Join(dir, "blobs"))
	conn := &connector.Connector{Folders: reg, Store: st, State: filepath.Join(dir, "state")}
	taken, err := conn.Snapshot(context.Background(), ref)
	if err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(t.TempDir(), "copy")
	snap, err := materialise(context.Background(), &Snapshot{ID: taken.ID, Blobs: slowBlobs{st}, Times: taken.Times}, dst, 0o755)
	if err != nil {
		t.Fatal(err)
	}
	// Each file's change time is before the snapshot: read off the files,
	// not off how long the copy took.
	for name := range files {
		fi, err := os.Lstat(filepath.Join(dst, name))
		if err != nil {
			t.Fatal(err)
		}
		st, ok := fi.Sys().(*syscall.Stat_t)
		if !ok {
			t.Skip("no change time here")
		}
		if c := ctimeNano(st); c > snap.Taken() {
			t.Errorf("the snapshot was taken %v before %s was written", time.Duration(c-snap.Taken()), name)
		}
	}
}
