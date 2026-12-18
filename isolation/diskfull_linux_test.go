package isolation

import (
	"errors"
	"math/rand/v2"
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/staysup/agentbus/workspace"
)

// On a disk with no room left, a copy that cannot be made and a checkpoint
// that cannot be taken both say the disk is full, on each backend, never
// that a file could not be read; once there is room again the checkpoint
// holds the turn's work. It fills a disk of its own, so it needs to mount
// one: as root, or in TestOverlayInUserNamespace.
func TestFullDisk(t *testing.T) {
	for _, name := range []string{Copy, Overlay} {
		t.Run(name, func(t *testing.T) {
			disk, src := t.TempDir(), t.TempDir()
			if err := syscall.Mount("tmpfs", disk, "tmpfs", 0, "size=12m"); err != nil {
				t.Skipf("no disk can be mounted here: %v", err)
			}
			t.Cleanup(func() { syscall.Unmount(disk, syscall.MNT_DETACH) })
			if name == Overlay {
				overlayOK(t)
			}
			fixture(t, src, map[string]string{"a.bin": noise(1)})
			b, _ := Get(name)
			s, err := b.Open(Request{ID: "job_1", Workdir: filepath.Join(disk, "copies"), Folder: src})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { b.Close(s) })
			fixture(t, s.Dir, map[string]string{"a.bin": noise(2)})

			// The room left decides which write fails: ours, or the private
			// git's.
			filler := filepath.Join(disk, "filler")
			for _, left := range []int64{0, 16 << 10, 64 << 10} {
				fill(t, disk, filler, left)
				if _, err := b.Checkpoint(s, "t1"); !DiskFull(err) {
					t.Errorf("a checkpoint with %d bytes left: %v, want the disk full", left, err)
				}
				if _, err := b.Open(Request{ID: "job_2", Workdir: filepath.Join(disk, "copies"), Folder: src}); !DiskFull(err) {
					t.Errorf("a copy with %d bytes left: %v, want the disk full", left, err)
				}
				if err := os.Remove(filler); err != nil {
					t.Fatal(err)
				}
			}

			if _, err := b.Checkpoint(s, "t1"); err != nil {
				t.Fatalf("with room again: %v", err)
			}
			c, err := b.Diff(s, Base, "t1")
			if err != nil {
				t.Fatal(err)
			}
			if len(c.Files) != 1 || c.Files[0].Path != "a.bin" || c.Files[0].Change != "modified" {
				t.Errorf("changes %+v, want the turn's one edit", c.Files)
			}
		})
	}
}

// A snapshot copy's walk goes on past a file it could not save. A file or a
// folder it then cannot read does not hide that the disk was full.
func TestFullDiskThenUnreadable(t *testing.T) {
	disk, src := t.TempDir(), t.TempDir()
	if err := syscall.Mount("tmpfs", disk, "tmpfs", 0, "size=12m"); err != nil {
		t.Skipf("no disk can be mounted here: %v", err)
	}
	t.Cleanup(func() { syscall.Unmount(disk, syscall.MNT_DETACH) })
	fixture(t, src, map[string]string{"a.bin": noise(1)})
	b, _ := Get(Copy)
	s, err := b.Open(Request{ID: "job_1", Workdir: filepath.Join(disk, "copies"), Folder: src})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { b.Close(s) })
	// As a snapshot copy keeps its checkpoints: not in a private git.
	if _, err := checkpoint(s, Base, copyBackend{}); err != nil {
		t.Fatal(err)
	}
	fixture(t, s.Dir, map[string]string{"a.bin": noise(2)})
	filler := filepath.Join(disk, "filler")
	fill(t, disk, filler, 16<<10)
	for _, what := range []string{"file", "folder"} {
		if _, err := checkpoint(s, "t1", thenUnreadable{what: what}); !DiskFull(err) {
			t.Errorf("a full disk, then an unreadable %s: %v, want the disk full", what, err)
		}
	}
	if err := os.Remove(filler); err != nil {
		t.Fatal(err)
	}
	for _, what := range []string{"file", "folder"} {
		if _, err := checkpoint(s, "t1", thenUnreadable{what: what}); !errors.Is(err, errNotRead) {
			t.Errorf("an unreadable %s alone: %v, want it not read", what, err)
		}
	}
}

// thenUnreadable takes the copy's files, then meets a file or a folder it
// cannot read. The test may run as root, which reads every file there is.
type thenUnreadable struct {
	copyBackend
	what string
}

func (k thenUnreadable) take(s *Space, t *trees, prev *treeState, save workspace.Hasher) (treeState, int, error) {
	cur, n, err := k.copyBackend.take(s, t, prev, save)
	if k.what == "folder" {
		return treeState{}, 0, errNotRead // as Space.walk answers one
	}
	save("gone", filepath.Join(s.Dir, "gone"), nil)
	return cur, n, err
}

// noise is 200 KB that git cannot make smaller, the same for a seed.
func noise(seed uint64) string {
	r := rand.New(rand.NewPCG(seed, 0))
	b := make([]byte, 200<<10)
	for i := range b {
		b[i] = byte(r.Uint32())
	}
	return string(b)
}

// fill writes filler until disk has left bytes free.
func fill(t *testing.T, disk, filler string, left int64) {
	t.Helper()
	var st syscall.Statfs_t
	if err := syscall.Statfs(disk, &st); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filler, make([]byte, max(int64(st.Bavail)*st.Bsize-left, 0)), 0o600); err != nil && !errors.Is(err, syscall.ENOSPC) {
		t.Fatal(err)
	}
}
