package workspace

import (
	"fmt"
	"testing"
)

func sp(s string) *string { return &s }

// The segments of a turn's own edits, around a merge, are one change list:
// a file in both is one change, from its first start to its last end, with
// both diffs; what the turn did to it over all is its kind.
func TestJoinSegments(t *testing.T) {
	before := Changes{Kind: KindSnapshot, Files: []Change{
		{Path: "a.go", Change: "modified", SHA256Before: "a0", SHA256: "a1", Diff: sp("-x\n+y\n")},
		{Path: "new.go", Change: "added", SHA256: "n1"},
		{Path: "gone.go", Change: "deleted", SHA256Before: "g0"},
	}}
	after := Changes{Kind: KindSnapshot, Partial: true, Files: []Change{
		{Path: "a.go", Change: "modified", SHA256Before: "a2", SHA256: "a3", Diff: sp("-y\n+z\n")},
		{Path: "new.go", Change: "modified", SHA256Before: "n1", SHA256: "n2"},
		{Path: "gone.go", Change: "added", SHA256: "g1"},
		{Path: "b.go", Change: "added", SHA256: "b1"},
	}}
	got := Join([]Changes{before, after}, nil)
	if got.Count != 4 || !got.Partial || got.Kind != KindSnapshot {
		t.Fatalf("joined %+v", got)
	}
	want := map[string]Change{
		"a.go":    {Path: "a.go", Change: "modified", SHA256Before: "a0", SHA256: "a3"},
		"b.go":    {Path: "b.go", Change: "added", SHA256: "b1"},
		"gone.go": {Path: "gone.go", Change: "modified", SHA256Before: "g0", SHA256: "g1"},
		"new.go":  {Path: "new.go", Change: "added", SHA256: "n2"},
	}
	for i, c := range got.Files {
		w := want[c.Path]
		if i > 0 && got.Files[i-1].Path > c.Path {
			t.Fatalf("not sorted: %v", got.Files)
		}
		if c.Change != w.Change || c.SHA256Before != w.SHA256Before || c.SHA256 != w.SHA256 {
			t.Errorf("%s: %+v, want %+v", c.Path, c, w)
		}
	}
	if d := got.Files[0]; d.Path != "a.go" || d.Diff == nil || *d.Diff != "-x\n+y\n-y\n+z\n" {
		t.Errorf("a.go's diff: %v", d.Diff)
	}
}

// CodeRabbit, 2026-11-30, four findings on Join, each a case here.
func TestJoinFromEachPathsTwoEnds(t *testing.T) {
	// A file the agent added, then removed after a merge, is no change;
	// one added, removed and added again is added.
	t.Run("added then deleted", func(t *testing.T) {
		got := Join([]Changes{
			{Count: 2, Files: []Change{{Path: "scratch.txt", Change: "added", Size: 3, SHA256: "s1"}, {Path: "again.txt", Change: "added", SHA256: "x1"}}},
			{Count: 2, Files: []Change{{Path: "scratch.txt", Change: "deleted", Size: 3, SHA256: "s1", SHA256Before: "s1"}, {Path: "again.txt", Change: "deleted", SHA256: "x1", SHA256Before: "x1"}}},
			{Count: 1, Files: []Change{{Path: "again.txt", Change: "added", SHA256: "x2"}}},
		}, nil)
		if got.Count != 1 || len(got.Files) != 1 || got.Files[0].Path != "again.txt" || got.Files[0].Change != "added" || got.Files[0].SHA256 != "x2" {
			t.Fatalf("joined %+v", got)
		}
	})
	// A file changed, then removed: deleted, with its size and hash at the
	// start.
	t.Run("a deletion keeps the start", func(t *testing.T) {
		got := Join([]Changes{
			{Count: 1, Files: []Change{{Path: "a", Change: "modified", Size: 2, SHA256: "B", SHA256Before: "A"}}},
			{Count: 1, Files: []Change{{Path: "a", Change: "deleted", Size: 2, SHA256: "B", SHA256Before: "B"}}},
		}, func(p string) (int64, bool) { return 1, p == "a" })
		if f := got.Files[0]; f.Change != "deleted" || f.SHA256 != "A" || f.SHA256Before != "A" || f.Size != 1 {
			t.Fatalf("joined %+v", f)
		}
	})
	// One truncated segment keeps its count.
	t.Run("a truncated segment's count", func(t *testing.T) {
		files := make([]Change, MaxChanges)
		for i := range files {
			files[i] = Change{Path: fmt.Sprintf("f%04d", i), Change: "added", SHA256: "h"}
		}
		got := Join([]Changes{{Count: 1200, Truncated: true, Files: files}}, nil)
		if got.Count != 1200 || !got.Truncated || len(got.Files) != MaxChanges {
			t.Fatalf("count %d truncated %v files %d", got.Count, got.Truncated, len(got.Files))
		}
	})
	// Two segments of a thousand paths each list at most MaxChanges.
	t.Run("the limit after joining", func(t *testing.T) {
		var parts []Changes
		for s := range 2 {
			files := make([]Change, MaxChanges)
			for i := range files {
				files[i] = Change{Path: fmt.Sprintf("s%d/f%04d", s, i), Change: "added", SHA256: "h"}
			}
			parts = append(parts, Changes{Count: MaxChanges, Files: files})
		}
		got := Join(parts, nil)
		if got.Count != 2*MaxChanges || !got.Truncated || len(got.Files) != MaxChanges {
			t.Fatalf("count %d truncated %v files %d", got.Count, got.Truncated, len(got.Files))
		}
	})
}

func TestJoinLinkSegments(t *testing.T) {
	rows := []struct {
		name      string
		parts     []Changes
		wantCount int
		want      *Change
	}{
		{
			name: "file edit then file to link",
			parts: []Changes{
				{Count: 1, Files: []Change{{Path: "p", Change: "modified", SHA256Before: "f0", SHA256: "f1"}}},
				{Count: 1, Files: []Change{{Path: "p", Change: "modified", SHA256Before: "f1", SHA256: "l1", OldKind: "file", Kind: "link", LinkTarget: "new-target"}}},
			},
			wantCount: 1,
			want:      &Change{Path: "p", Change: "modified", SHA256Before: "f0", SHA256: "l1", OldKind: "file", Kind: "link", LinkTarget: "new-target"},
		},
		{
			name: "link to file then file edit",
			parts: []Changes{
				{Count: 1, Files: []Change{{Path: "p", Change: "modified", SHA256Before: "l0", SHA256: "f1", OldKind: "link", OldLinkTarget: "old-target", Kind: "file"}}},
				{Count: 1, Files: []Change{{Path: "p", Change: "modified", SHA256Before: "f1", SHA256: "f2"}}},
			},
			wantCount: 1,
			want:      &Change{Path: "p", Change: "modified", SHA256Before: "l0", SHA256: "f2", OldKind: "link", OldLinkTarget: "old-target", Kind: "file"},
		},
		{
			name: "link deleted then file added",
			parts: []Changes{
				{Count: 1, Files: []Change{{Path: "p", Change: "deleted", SHA256Before: "l0", SHA256: "l0", OldKind: "link", OldLinkTarget: "old-target"}}},
				{Count: 1, Files: []Change{{Path: "p", Change: "added", SHA256: "f1"}}},
			},
			wantCount: 1,
			want:      &Change{Path: "p", Change: "modified", SHA256Before: "l0", SHA256: "f1", OldKind: "link", OldLinkTarget: "old-target", Kind: "file"},
		},
		{
			name: "file to link then link to file clears kinds",
			parts: []Changes{
				{Count: 1, Files: []Change{{Path: "p", Change: "modified", SHA256Before: "f0", SHA256: "l1", OldKind: "file", Kind: "link", LinkTarget: "mid"}}},
				{Count: 1, Files: []Change{{Path: "p", Change: "modified", SHA256Before: "l1", SHA256: "f2", OldKind: "link", OldLinkTarget: "mid", Kind: "file"}}},
			},
			wantCount: 1,
			want:      &Change{Path: "p", Change: "modified", SHA256Before: "f0", SHA256: "f2"},
		},
		{
			name: "link to file then deleted",
			parts: []Changes{
				{Count: 1, Files: []Change{{Path: "p", Change: "modified", SHA256Before: "l0", SHA256: "f1", OldKind: "link", OldLinkTarget: "old-target", Kind: "file"}}},
				{Count: 1, Files: []Change{{Path: "p", Change: "deleted", SHA256Before: "f1", SHA256: "f1"}}},
			},
			wantCount: 1,
			want:      &Change{Path: "p", Change: "deleted", SHA256Before: "l0", SHA256: "l0", OldKind: "link", OldLinkTarget: "old-target"},
		},
		{
			name: "link added then deleted is omitted",
			parts: []Changes{
				{Count: 1, Files: []Change{{Path: "p", Change: "added", SHA256: "l1", Kind: "link", LinkTarget: "t1"}}},
				{Count: 1, Files: []Change{{Path: "p", Change: "deleted", SHA256Before: "l1", SHA256: "l1", OldKind: "link", OldLinkTarget: "t1"}}},
			},
			wantCount: 0,
		},
		{
			name: "link added then retargeted",
			parts: []Changes{
				{Count: 1, Files: []Change{{Path: "p", Change: "added", SHA256: "l1", Kind: "link", LinkTarget: "t1"}}},
				{Count: 1, Files: []Change{{Path: "p", Change: "modified", SHA256Before: "l1", SHA256: "l2", OldKind: "link", OldLinkTarget: "t1", Kind: "link", LinkTarget: "t2"}}},
			},
			wantCount: 1,
			want:      &Change{Path: "p", Change: "added", SHA256: "l2", Kind: "link", LinkTarget: "t2"},
		},
		{
			name: "link deleted then link added",
			parts: []Changes{
				{Count: 1, Files: []Change{{Path: "p", Change: "deleted", SHA256Before: "l0", SHA256: "l0", OldKind: "link", OldLinkTarget: "old-target"}}},
				{Count: 1, Files: []Change{{Path: "p", Change: "added", SHA256: "l1", Kind: "link", LinkTarget: "new-target"}}},
			},
			wantCount: 1,
			want:      &Change{Path: "p", Change: "modified", SHA256Before: "l0", SHA256: "l1", OldKind: "link", OldLinkTarget: "old-target", Kind: "link", LinkTarget: "new-target"},
		},
	}
	for _, r := range rows {
		t.Run(r.name, func(t *testing.T) {
			got := Join(r.parts, nil)
			if got.Count != r.wantCount || len(got.Files) != r.wantCount {
				t.Fatalf("got count=%d files=%+v, want %d", got.Count, got.Files, r.wantCount)
			}
			if r.want == nil {
				return
			}
			f := got.Files[0]
			if f.Path != r.want.Path || f.Change != r.want.Change ||
				f.SHA256Before != r.want.SHA256Before || f.SHA256 != r.want.SHA256 ||
				f.OldKind != r.want.OldKind || f.Kind != r.want.Kind ||
				f.OldLinkTarget != r.want.OldLinkTarget || f.LinkTarget != r.want.LinkTarget {
				t.Fatalf("got %+v, want %+v", f, *r.want)
			}
		})
	}
}
