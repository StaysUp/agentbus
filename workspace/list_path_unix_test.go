//go:build linux || darwin

package workspace

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"syscall"
	"testing"

	"golang.org/x/sys/unix"
)

func TestListKeepsLongPathFolderOpaque(t *testing.T) {
	root := t.TempDir()
	write(t, filepath.Join(root, "ok"), "ok")
	parent := root
	for len(parent)+201 < unix.PathMax-1 {
		parent = filepath.Join(parent, strings.Repeat("d", 200))
	}
	if err := os.MkdirAll(parent, 0o755); err != nil {
		t.Fatal(err)
	}
	folder, err := os.OpenRoot(parent)
	if err != nil {
		t.Fatal(err)
	}
	defer folder.Close()
	name := strings.Repeat("f", unix.PathMax-len(parent)-1)
	if err := folder.WriteFile(name, []byte("too long for a full path"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(parent, name)); !errors.Is(err, syscall.ENAMETOOLONG) {
		t.Fatalf("full pathname: got %v, want ENAMETOOLONG", err)
	}
	rel, err := filepath.Rel(root, parent)
	if err != nil {
		t.Fatal(err)
	}

	listed, truncated, err := List(root, true, 1, nil)
	var unlisted *NotListed
	if truncated || !errors.As(err, &unlisted) || !reflect.DeepEqual(unlisted.Folders, []string{rel}) {
		t.Fatalf("List truncated=%v, err=%#v, want the long-path folder unlisted", truncated, err)
	}
	if got := rels(listed); !got["ok"] || !got[rel] || got[rel+"/"+name] {
		t.Fatal("List should keep the readable file and the opaque folder without its contents")
	}

	snap, err := WalkParallel(root, nil, nil, 2)
	if !errors.As(err, &unlisted) || !reflect.DeepEqual(unlisted.Folders, []string{rel}) || !reflect.DeepEqual(snap.Paths(), []string{"ok"}) {
		t.Fatalf("WalkParallel: snapshot=%v, err=%#v, want ok and the long-path folder unlisted", snap, err)
	}
}
