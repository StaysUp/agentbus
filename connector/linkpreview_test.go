package connector

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/staysup/agentbus/blobs"
	"github.com/staysup/agentbus/workspace"
)

// The preview says what the apply makes of a file. A regular file the apply
// replaces with a symbolic link is not a binary edit: its entry must differ
// from one, and it must name where the link will point, as the apply then
// makes it point there.
func TestPreviewShowsWhereALinkPoints(t *testing.T) {
	folder := t.TempDir()
	write(t, folder, map[string]string{"config.json": "{}\n"})
	c, ref := newConnector(t, folder)
	target := "../../.aws/credentials"
	binary := workspace.Changeset{Space: "job_1", Checkpoint: "t1", Files: []workspace.FileChange{
		{Path: "config.json", Base: fileOf("{}\n", 0o644), Now: fileOf("\x00\x01", 0o644)},
	}}
	link := workspace.Changeset{Space: "job_1", Checkpoint: "t2", Files: []workspace.FileChange{
		{Path: "config.json", Base: fileOf("{}\n", 0o644), Now: linkOf(target)},
	}}
	hb := putChangeset(t, c, binary, map[string]string{"b": "\x00\x01"})
	hl := putChangeset(t, c, link, map[string]string{"l": string(workspace.LinkContent(target))})
	pb, err := c.Preview(context.Background(), ref, "", hb)
	if err != nil {
		t.Fatal(err)
	}
	pl, err := c.Preview(context.Background(), ref, "", hl)
	if err != nil {
		t.Fatal(err)
	}
	shown, _ := json.Marshal(pl)
	if reflect.DeepEqual(pb.Files, pl.Files) {
		t.Errorf("the preview of a file made a link is the preview of a binary edit: %s", shown)
	}
	if !strings.Contains(string(shown), target) {
		t.Errorf("the preview never says where config.json will point: %s", shown)
	}
	if _, err := c.Apply(context.Background(), ref, "", hl); err != nil {
		t.Fatal(err)
	}
	if got, err := os.Readlink(filepath.Join(folder, "config.json")); err != nil || got != target {
		t.Fatalf("after apply config.json -> %q, %v", got, err)
	}
}

// Added, deleted, retargeted, and replaced symbolic links carry their kind and
// target on the preview entry, while regular files keep those fields empty.
func TestPreviewLinkTransitions(t *testing.T) {
	folder := t.TempDir()
	write(t, folder, map[string]string{"reg.txt": "hi\n"})
	if err := os.Symlink("old-a", filepath.Join(folder, "retarget")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("old-b", filepath.Join(folder, "tofile")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("gone-target", filepath.Join(folder, "gone")); err != nil {
		t.Fatal(err)
	}
	c, ref := newConnector(t, folder)
	cs := workspace.Changeset{Space: "job_1", Checkpoint: "t1", Files: []workspace.FileChange{
		{Path: "added", Now: linkOf("new-target")},
		{Path: "gone", Base: linkOf("gone-target")},
		{Path: "reg.txt", Base: fileOf("hi\n", 0o644), Now: fileOf("bye\n", 0o644)},
		{Path: "retarget", Base: linkOf("old-a"), Now: linkOf("new-a")},
		{Path: "tofile", Base: linkOf("old-b"), Now: fileOf("plain\n", 0o644)},
	}}
	h := putChangeset(t, c, cs, map[string]string{
		"a": string(workspace.LinkContent("new-target")),
		"b": "bye\n",
		"c": string(workspace.LinkContent("new-a")),
		"d": "plain\n",
	})
	p, err := c.Preview(context.Background(), ref, "", h)
	if err != nil {
		t.Fatal(err)
	}
	byPath := map[string]struct {
		kind, oldKind, target, oldTarget string
	}{}
	for _, f := range p.Files {
		byPath[f.Path] = struct{ kind, oldKind, target, oldTarget string }{f.Kind, f.OldKind, f.LinkTarget, f.OldLinkTarget}
	}
	if got := byPath["added"]; got.kind != "link" || got.oldKind != "" || got.target != "new-target" || got.oldTarget != "" {
		t.Errorf("added link: %+v", got)
	}
	if got := byPath["gone"]; got.kind != "" || got.oldKind != "link" || got.target != "" || got.oldTarget != "gone-target" {
		t.Errorf("deleted link: %+v", got)
	}
	if got := byPath["reg.txt"]; got.kind != "" || got.oldKind != "" || got.target != "" || got.oldTarget != "" {
		t.Errorf("regular file should keep kind fields empty: %+v", got)
	}
	if got := byPath["retarget"]; got.kind != "link" || got.oldKind != "link" || got.target != "new-a" || got.oldTarget != "old-a" {
		t.Errorf("retargeted link: %+v", got)
	}
	if got := byPath["tofile"]; got.kind != "file" || got.oldKind != "link" || got.target != "" || got.oldTarget != "old-b" {
		t.Errorf("link replaced by file: %+v", got)
	}
}

// A missing remote symlink blob leaves LinkTarget blank rather than aborting
// the preview and hiding other file changes.
func TestPreviewContinuesWhenRemoteLinkBlobMissing(t *testing.T) {
	folder := t.TempDir()
	write(t, folder, map[string]string{"a.txt": "one\n"})
	c, ref := newConnector(t, folder)
	remote, err := blobs.Open(filepath.Join(t.TempDir(), "remote"))
	if err != nil {
		t.Fatal(err)
	}
	c.Remote = remote
	if _, err := remote.PutBytes([]byte("two\n")); err != nil {
		t.Fatal(err)
	}
	cs := workspace.Changeset{Space: "job_1", Checkpoint: "t1", Files: []workspace.FileChange{
		{Path: "a.txt", Base: fileOf("one\n", 0o644), Now: fileOf("two\n", 0o644)},
		{Path: "added", Now: linkOf("missing-target")},
	}}
	cb, _ := json.Marshal(cs)
	h, err := remote.PutBytes(cb)
	if err != nil {
		t.Fatal(err)
	}
	p, err := c.Preview(context.Background(), ref, "", h)
	if err != nil {
		t.Fatalf("preview aborted on missing remote link blob: %v", err)
	}
	if len(p.Files) != 2 || p.Files[0].Path != "a.txt" || p.Files[0].Diff == nil {
		t.Fatalf("a.txt diff lost: %+v", p.Files)
	}
	if p.Files[1].Path != "added" || p.Files[1].Kind != "link" || p.Files[1].LinkTarget != "" {
		t.Fatalf("added link = %+v, want kind=link and blank target", p.Files[1])
	}
}

// A concurrent symlink replacement between the conflict check and preview
// rendering must not pair the checked conflict/diff state with the new link's
// target.
func TestPreviewKeepsCheckedLinkTargetOnConcurrentEdit(t *testing.T) {
	linkPath := func(folder, name string) string { return filepath.Join(folder, name) }
	for _, tc := range []struct {
		name         string
		baseTarget   string
		wantConflict string
	}{
		{name: "conflict pairs with checked target", baseTarget: "expected-target", wantConflict: WhyChanged},
		{name: "clean check pairs with checked target", baseTarget: "checked-target"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			folder := t.TempDir()
			if err := os.Symlink("checked-target", linkPath(folder, "l")); err != nil {
				t.Fatal(err)
			}
			c, ref := newConnector(t, folder)
			remote, err := blobs.Open(filepath.Join(t.TempDir(), "remote"))
			if err != nil {
				t.Fatal(err)
			}
			newContent := workspace.LinkContent("next-target")
			nowHash, err := remote.PutBytes(newContent)
			if err != nil {
				t.Fatal(err)
			}
			cs := workspace.Changeset{Space: "job_1", Checkpoint: "t1", Files: []workspace.FileChange{
				{Path: "l", Base: linkOf(tc.baseTarget), Now: linkOf("next-target")},
			}}
			cb, err := json.Marshal(cs)
			if err != nil {
				t.Fatal(err)
			}
			h, err := remote.PutBytes(cb)
			if err != nil {
				t.Fatal(err)
			}
			c.Remote = &slowRemote{
				Store: remote,
				on:    nowHash,
				hook: func() {
					_ = os.Remove(linkPath(folder, "l"))
					if err := os.Symlink("concurrent-target", linkPath(folder, "l")); err != nil {
						t.Errorf("concurrent symlink replace: %v", err)
					}
				},
			}
			p, err := c.Preview(context.Background(), ref, "", h)
			if err != nil {
				t.Fatal(err)
			}
			if tc.wantConflict != "" {
				if len(p.Conflicts) != 1 || p.Conflicts[0].Path != "l" || p.Conflicts[0].Why != tc.wantConflict {
					t.Fatalf("conflicts = %+v, want [{Path:l Why:%s}]", p.Conflicts, tc.wantConflict)
				}
			} else if len(p.Conflicts) != 0 {
				t.Fatalf("unexpected conflicts: %+v", p.Conflicts)
			}
			if len(p.Files) != 1 || p.Files[0].OldKind != "link" || p.Files[0].OldLinkTarget != "checked-target" {
				t.Fatalf("preview files = %+v, want OldKind=link OldLinkTarget=checked-target", p.Files)
			}
		})
	}
}
