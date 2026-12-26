package connector

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/staysup/agentbus/blobs"
	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/workspace"
)

// reasonOf reads why an apply stopped from the error's type, wrapped as the
// os package wraps it, never from its text (#438).
func TestReasonOfReadsTheErrorsType(t *testing.T) {
	gone := filepath.Join(t.TempDir(), "gone")
	here := t.TempDir()
	path := func(err error) error { return &fs.PathError{Op: "rename", Path: "x", Err: err} }
	for _, c := range []struct {
		dir  string
		err  error
		want string
	}{
		{"", &Conflict{Files: []ConflictFile{{"a", WhyChanged}}}, queue.ApplyConflicted},
		{"", &WriteError{Reason: queue.ApplyNotWritable}, queue.ApplyNotWritable},
		{"", context.Canceled, queue.ApplyStopped},
		{"", ErrStopped, queue.ApplyStopped},
		{"", fmt.Errorf("x: %w", context.DeadlineExceeded), queue.ApplyStopped},
		{"", ErrChangeset, queue.ApplyChangesUnavailable},
		{"", ErrTruncated, queue.ApplyChangesUnavailable},
		{"", ErrNotFolder, queue.ApplyFolderMissing},
		{"", ErrUnknown, queue.ApplyFolderMissing},
		{"", &os.LinkError{Op: "rename", Old: "a", New: "b", Err: syscall.EXDEV}, queue.ApplyOtherFilesystem},
		{"", path(syscall.EACCES), queue.ApplyNotWritable},
		{"", path(syscall.EPERM), queue.ApplyNotWritable},
		{"", path(syscall.EROFS), queue.ApplyNotWritable},
		{gone, path(syscall.ENOENT), queue.ApplyFolderMissing},
		{here, path(syscall.ENOENT), queue.ApplyWriteFailed},
		{"", path(syscall.ENOSPC), queue.ApplyWriteFailed},
		{"", errors.New("anything else"), queue.ApplyWriteFailed},
	} {
		if got := reasonOf(c.dir, c.err); got != c.want {
			t.Errorf("reasonOf(%v) = %q, want %q", c.err, got, c.want)
		}
	}
}

// readOnlySub is a folder holding sub/keep.txt, sub made read-only, and the
// changes that add a.txt and sub/b.txt.
func readOnlySub(t *testing.T) (folder, ref string, c *Connector, cs string) {
	t.Helper()
	if os.Geteuid() == 0 {
		t.Skip("root writes a read-only folder")
	}
	folder = t.TempDir()
	write(t, folder, map[string]string{"sub/keep.txt": "keep\n"})
	c, ref = newConnector(t, folder)
	cs = putChangeset(t, c, workspace.Changeset{Space: "s", Checkpoint: "t1", Files: []workspace.FileChange{
		{Path: "a.txt", Now: fileOf("A\n", 0o644)},
		{Path: "sub/b.txt", Now: fileOf("B\n", 0o644)},
	}}, map[string]string{"a": "A\n", "b": "B\n"})
	sub := filepath.Join(folder, "sub")
	if err := os.Chmod(sub, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(sub, 0o755) })
	return folder, ref, c, cs
}

// A file whose own folder cannot be written, the first to be put in place:
// nothing was written, and the apply says so, with why and where. Before, it
// answered ErrPartial ("files lists those that were") with no files (#438).
func TestApplyThatWritesNothingIsNotPartial(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root writes a read-only folder")
	}
	folder := t.TempDir()
	write(t, folder, map[string]string{"sub/keep.txt": "keep\n"})
	st, err := blobs.Open(filepath.Join(t.TempDir(), "store"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.PutBytes([]byte("B\n")); err != nil {
		t.Fatal(err)
	}
	sub := filepath.Join(folder, "sub")
	os.Chmod(sub, 0o555)
	t.Cleanup(func() { os.Chmod(sub, 0o755) })
	cs := &workspace.Changeset{Space: "s", Checkpoint: "t1", Files: []workspace.FileChange{{Path: "sub/b.txt", Now: fileOf("B\n", 0o644)}}}
	done, err := (&Connector{Store: st}).ApplyChangesIn(context.Background(), folder, nil, cs)
	var we *WriteError
	if errors.Is(err, ErrPartial) || !errors.As(err, &we) || we.Reason != queue.ApplyNotWritable || we.Path != "sub/b.txt" || len(done.Files) != 0 {
		t.Fatalf("apply: %+v, %v (%+v); want a WriteError not_writable at sub/b.txt, nothing written", done, err, we)
	}
	if _, err := os.Stat(filepath.Join(sub, "b.txt")); err == nil {
		t.Fatal("sub/b.txt was written")
	}
}

// Through ApplyJob, as a runner reads it: a.txt is put in place, then
// sub/b.txt cannot be: wrote some, a.txt listed, stopped at sub/b.txt.
func TestApplyJobSaysWhereAPartialApplyStopped(t *testing.T) {
	folder, ref, c, cs := readOnlySub(t)
	res, err := Jobs{Connector: c}.ApplyJob(context.Background(), []workspace.Place{{Ref: ref}}, "", cs, false)
	if err != nil || res.Wrote != queue.WroteSome || res.Reason != queue.ApplyNotWritable || res.StoppedAt != "sub/b.txt" ||
		len(res.Files) != 1 || res.Files[0] != "a.txt" {
		t.Fatalf("apply: %+v, %v; want wrote some, not_writable at sub/b.txt, a.txt written", res, err)
	}
	if text(t, filepath.Join(folder, "a.txt")) != "A\n" || text(t, filepath.Join(folder, "sub", "b.txt")) != "<missing>" {
		t.Fatal("the folder is not as the answer says")
	}
}

// An edit found just before a file's own write, after another was written,
// is a conflict part way: Reason conflict, stopped at the edited file.
func TestApplyEditFoundPartWaySaysConflict(t *testing.T) {
	folder, c, cs := stopFixture(t)
	beforeWrite = func(rel string) {
		if rel == "b.txt" {
			write(t, folder, map[string]string{"b.txt": "mine\n"})
		}
	}
	t.Cleanup(func() { beforeWrite = nil })
	done, err := c.ApplyChangesIn(context.Background(), folder, nil, cs)
	if !errors.Is(err, ErrPartial) || done.Reason != queue.ApplyConflicted || done.StoppedAt != "b.txt" {
		t.Fatalf("apply: %+v, %v; want ErrPartial, conflict at b.txt", done, err)
	}
}

// stoppingRemote is the control plane's store when the apply is stopped
// while it is read.
type stoppingRemote struct{ stop context.CancelFunc }

func (r stoppingRemote) Open(ctx context.Context, h string) (io.ReadCloser, error) {
	r.stop()
	return nil, ctx.Err()
}

func (r stoppingRemote) Missing(context.Context, []string) ([]string, error) { return nil, nil }

func (r stoppingRemote) Put(context.Context, string, io.Reader) error { return nil }

// An apply stopped while the turn's changes are fetched was stopped: the
// changes are not unavailable.
func TestApplyStoppedWhileChangesAreFetchedSaysStopped(t *testing.T) {
	c, ref := newConnector(t, t.TempDir())
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	c.Remote = stoppingRemote{stop}
	res, err := Jobs{Connector: c}.ApplyJob(ctx, []workspace.Place{{Ref: ref}}, "", workspace.TreeHash([]byte("not held")), false)
	if err == nil || res.Reason != queue.ApplyStopped || res.Wrote != queue.WroteNone {
		t.Fatalf("apply: %+v, %v; want stopped, wrote none", res, err)
	}
}

// A file that cannot be staged is named, for a file the apply writes (a link
// whose target is longer than any path) and for a change of mode only (a file
// with another name in the folder, whose copy is taken away).
func TestApplySaysWhichFileCouldNotBeStaged(t *testing.T) {
	t.Run("write", func(t *testing.T) {
		c, ref := newConnector(t, t.TempDir())
		link := string(workspace.LinkContent(strings.Repeat("x", 8<<10)))
		cs := putChangeset(t, c, workspace.Changeset{Space: "s", Checkpoint: "t1", Files: []workspace.FileChange{
			{Path: "link", Now: fileOf(link, fs.ModeSymlink)},
		}}, map[string]string{"link": link})
		res, err := Jobs{Connector: c}.ApplyJob(context.Background(), []workspace.Place{{Ref: ref}}, "", cs, false)
		if err == nil || res.Reason != queue.ApplyWriteFailed || res.Wrote != queue.WroteNone || res.StoppedAt != "link" {
			t.Fatalf("apply: %+v, %v; want write_failed at link, wrote none", res, err)
		}
	})
	t.Run("mode", func(t *testing.T) {
		folder := linkedFolder(t)
		c, ref := newConnector(t, folder)
		cs := putChangeset(t, c, workspace.Changeset{Space: "s", Checkpoint: "t1", Files: []workspace.FileChange{
			{Path: "a.txt", Base: fileOf("ordinary text\n", 0o644), Now: fileOf("ordinary text\n", 0o755)},
		}}, map[string]string{"a": "ordinary text\n"})
		stagedHook = func(tmp string) { os.Remove(tmp) }
		t.Cleanup(func() { stagedHook = nil })
		res, err := Jobs{Connector: c}.ApplyJob(context.Background(), []workspace.Place{{Ref: ref}}, "", cs, false)
		if err == nil || res.Reason != queue.ApplyWriteFailed || res.Wrote != queue.WroteNone || res.StoppedAt != "a.txt" {
			t.Fatalf("apply: %+v, %v; want write_failed at a.txt, wrote none", res, err)
		}
	})
}

// A folder that is there but may not be read, or lies in one that may not be
// searched, is not missing: permission was denied, in words that leave out
// the machine's path.
func TestApplyToAFolderItMayNotOpenIsNotMissing(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root opens any folder")
	}
	for _, locked := range []string{"parent", "parent/folder"} {
		t.Run(locked, func(t *testing.T) {
			top := t.TempDir()
			folder := filepath.Join(top, "parent", "folder")
			write(t, folder, map[string]string{"keep.txt": "keep\n"})
			c, ref := newConnector(t, folder)
			cs := putChangeset(t, c, workspace.Changeset{Space: "s", Checkpoint: "t1", Files: []workspace.FileChange{
				{Path: "a.txt", Now: fileOf("A\n", 0o644)},
			}}, map[string]string{"a": "A\n"})
			dir := filepath.Join(top, filepath.FromSlash(locked))
			if err := os.Chmod(dir, 0); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { os.Chmod(dir, 0o755) })
			res, err := Jobs{Connector: c}.ApplyJob(context.Background(), []workspace.Place{{Ref: ref}}, "", cs, false)
			if err == nil || res.Reason != queue.ApplyNotWritable || res.Wrote != queue.WroteNone || strings.Contains(err.Error(), top) {
				t.Fatalf("apply: %+v, %v; want not_writable, wrote none, no path in the error", res, err)
			}
		})
	}
}
