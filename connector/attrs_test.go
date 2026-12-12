//go:build darwin || linux

package connector

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/staysup/agentbus/workspace"
	"golang.org/x/sys/unix"
)

// A change of mode only keeps the file's extended attributes, such as a
// macOS resource fork: a file with one name is chmod'ed in place, and one
// with other names is replaced by a file that carries them. Its other
// names keep their mode either way.
func TestApplyModeKeepsAttributes(t *testing.T) {
	for _, linked := range []bool{false, true} {
		folder := linkedFolder(t)
		a := filepath.Join(folder, "a.txt")
		if !linked {
			os.Remove(filepath.Join(folder, "b.txt"))
		}
		if err := unix.Setxattr(a, "user.agentbus", []byte("kept"), 0); err != nil {
			t.Skipf("the disk keeps no extended attributes: %v", err)
		}
		c, ref := newConnector(t, folder)
		h := putChangeset(t, c, workspace.Changeset{Space: "job_1", Checkpoint: "t1", Files: []workspace.FileChange{
			{Path: "a.txt", Base: fileOf("ordinary text\n", 0o644), Now: fileOf("ordinary text\n", 0o755)},
		}}, map[string]string{"a": "ordinary text\n"})
		if _, err := c.Apply(context.Background(), ref, "", h); err != nil {
			t.Fatalf("linked %v: apply: %v", linked, err)
		}
		v := make([]byte, 16)
		n, err := unix.Getxattr(a, "user.agentbus", v)
		if err != nil || string(v[:n]) != "kept" {
			t.Errorf("linked %v: the attribute is %q %v, want kept", linked, v[:max(n, 0)], err)
		}
		if fi, _ := os.Lstat(a); fi.Mode().Perm() != 0o755 {
			t.Errorf("linked %v: a.txt is %04o", linked, fi.Mode().Perm())
		}
		if linked {
			if fi, _ := os.Lstat(filepath.Join(folder, "b.txt")); fi.Mode().Perm() != 0o644 {
				t.Errorf("b.txt is %04o, want 0644", fi.Mode().Perm())
			}
		}
	}
}

// A file the Base recorded unhashed (the local fast path), whose turn changes
// only its mode, is a change of mode only too: the apply reads it, finds the
// turn's bytes and keeps its attributes, and the preview shows the modes with
// no diff left out, binary as it is. Before, it was written as new content:
// a new file from the store, without them, and its preview left a diff out.
func TestApplyModeOnlyOverAnUnhashedBase(t *testing.T) {
	for _, linked := range []bool{false, true} {
		folder := t.TempDir()
		old := filepath.Join(folder, "tool")
		if err := os.WriteFile(old, []byte("x\x00y"), 0o644); err != nil {
			t.Fatal(err)
		}
		os.Chmod(old, 0o644)
		if linked {
			if err := os.Link(old, filepath.Join(folder, "twin")); err != nil {
				t.Fatal(err)
			}
		}
		if err := unix.Setxattr(old, "user.agentbus", []byte("kept"), 0); err != nil {
			t.Skipf("the disk keeps no extended attributes: %v", err)
		}
		fi, _ := os.Lstat(old)
		base := workspace.File{Size: fi.Size(), Mode: fi.Mode(), ModTime: fi.ModTime().UnixNano()}
		c, ref := newConnector(t, folder)
		h := putChangeset(t, c, workspace.Changeset{Space: "job_1", Checkpoint: "t1", BaseTaken: time.Now().Add(time.Minute).UnixNano(),
			Files: []workspace.FileChange{{Path: "tool", Base: &base, Now: fileOf("x\x00y", 0o755)}}},
			map[string]string{"a": "x\x00y"})
		p, err := c.Preview(context.Background(), ref, "", h)
		if err != nil || len(p.Files) != 1 || p.Files[0].DiffLeftOut || p.Files[0].OldMode != "0644" || p.Files[0].NewMode != "0755" {
			t.Errorf("linked %v: preview %+v %v", linked, p, err)
		}
		if _, err := c.Apply(context.Background(), ref, "", h); err != nil {
			t.Fatalf("linked %v: apply: %v", linked, err)
		}
		v := make([]byte, 16)
		n, err := unix.Getxattr(old, "user.agentbus", v)
		if err != nil || string(v[:n]) != "kept" {
			t.Errorf("linked %v: the attribute is %q %v, want kept", linked, v[:max(n, 0)], err)
		}
		if fi, _ := os.Lstat(old); fi.Mode().Perm() != 0o755 {
			t.Errorf("linked %v: tool is %04o", linked, fi.Mode().Perm())
		}
		if linked {
			if fi, _ := os.Lstat(filepath.Join(folder, "twin")); fi.Mode().Perm() != 0o644 {
				t.Errorf("twin is %04o, want 0644", fi.Mode().Perm())
			}
		}
	}
}

// The file put in place of a linked one holds only the attributes the
// folder's file held: one the new file was given (on Linux, an access ACL
// from the folder's default ACL) is taken away, so the copy grants no access
// the file never gave.
func TestApplyModeCarriesOnlyTheFilesAttributes(t *testing.T) {
	folder := linkedFolder(t)
	a := filepath.Join(folder, "a.txt")
	if err := unix.Setxattr(a, "user.agentbus", []byte("kept"), 0); err != nil {
		t.Skipf("the disk keeps no extended attributes: %v", err)
	}
	c, ref := newConnector(t, folder)
	h := putChangeset(t, c, workspace.Changeset{Space: "job_1", Checkpoint: "t1", Files: []workspace.FileChange{
		{Path: "a.txt", Base: fileOf("ordinary text\n", 0o644), Now: fileOf("ordinary text\n", 0o755)},
	}}, map[string]string{"a": "ordinary text\n"})
	// The new file is given an attribute the folder's file lacks, as a
	// folder's default ACL gives one, just after it is made.
	stagedHook = func(tmp string) { unix.Setxattr(tmp, "user.extra", []byte("given"), 0) }
	defer func() { stagedHook = nil }()
	if _, err := c.Apply(context.Background(), ref, "", h); err != nil {
		t.Fatal(err)
	}
	if _, err := unix.Getxattr(a, "user.extra", make([]byte, 16)); err == nil {
		t.Fatal("the file put in place keeps an attribute the folder's file never had")
	}
	v := make([]byte, 16)
	if n, err := unix.Getxattr(a, "user.agentbus", v); err != nil || string(v[:n]) != "kept" {
		t.Fatalf("the file's own attribute: %q %v", v[:max(n, 0)], err)
	}
}
