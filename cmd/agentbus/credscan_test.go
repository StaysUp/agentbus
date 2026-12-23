package main

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/staysup/agentbus/isolation"
)

// scanMissed says whether the scan of TestXProcNoCredentialWhereAnotherWallReads
// left something unread at p, which the check cannot pass: any error but a
// file gone while the walk ran (no credential) or the work folder of an
// overlay copy's mount (overlayWorkFolder), which holds nothing of a turn's.
func scanMissed(p string, err error) bool {
	return err != nil && !errors.Is(err, fs.ErrNotExist) && !overlayWorkFolder(p)
}

// overlayWorkFolder says whether p is the work folder of an overlay copy's
// mount (isolation.OverlayWorkFolder), which overlayfs makes mode 000 and
// fills with nothing of the copy: p is that folder of its space's state,
// and the space's record says it is an overlay. It is told by what it is,
// never by the error opening it gave, so any other folder or file the scan
// cannot read still fails it.
func overlayWorkFolder(p string) bool {
	state := filepath.Dir(filepath.Dir(p))
	workdir, id := filepath.Dir(filepath.Dir(state)), filepath.Base(state)
	if p != isolation.OverlayWorkFolder(workdir, id) {
		return false
	}
	if fi, err := os.Lstat(p); err != nil || !fi.IsDir() {
		return false
	}
	b, err := os.ReadFile(isolation.RecordPath(workdir, id))
	var rec struct{ Backend string }
	return err == nil && json.Unmarshal(b, &rec) == nil && rec.Backend == isolation.Overlay
}

// The scan passes over an overlay copy's work folder, which overlayfs makes
// mode 000 (on a runner whose copies are overlays every run failed: "a file
// the scan could not read: .isolation/<ws>/w/work", 2026-12-22), and over
// nothing else it cannot read: the same folder of a space that is no
// overlay, a file in its place, or any other folder.
func TestScanPassesOnlyAnOverlaysWorkFolder(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads a folder of mode 000")
	}
	root := t.TempDir()
	workdir := filepath.Join(root, "sessions")
	var locked []string
	t.Cleanup(func() {
		for _, p := range locked {
			_ = os.Chmod(p, 0o700)
		}
	})
	space := func(id, backend string, workIsFile bool) string {
		t.Helper()
		work := isolation.OverlayWorkFolder(workdir, id)
		if err := os.MkdirAll(filepath.Dir(work), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(isolation.RecordPath(workdir, id), []byte(`{"id":"`+id+`","backend":"`+backend+`"}`), 0o600); err != nil {
			t.Fatal(err)
		}
		var err error
		if workIsFile {
			err = os.WriteFile(work, []byte("x"), 0)
		} else if err = os.Mkdir(work, 0o700); err == nil {
			_ = os.WriteFile(filepath.Join(work, "inside"), nil, 0o600)
			err = os.Chmod(work, 0)
		}
		if err != nil {
			t.Fatal(err)
		}
		locked = append(locked, work)
		return work
	}
	space("ws_overlay", isolation.Overlay, false)
	copied := space("ws_copy", isolation.Copy, false)
	asFile := space("ws_file", isolation.Overlay, true)
	other := filepath.Join(root, "state", "work")
	if err := os.MkdirAll(other, 0o700); err != nil || os.Chmod(other, 0) != nil {
		t.Fatal(err)
	}
	locked = append(locked, other)

	// The walk as the scan walks: a folder it cannot open, and a file it
	// cannot read.
	var missed []string
	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err == nil && d.Type().IsRegular() {
			_, err = os.ReadFile(p)
		}
		if scanMissed(p, err) {
			missed = append(missed, p)
		}
		return nil
	})
	slices.Sort(missed)
	want := []string{copied, asFile, other}
	slices.Sort(want)
	if !slices.Equal(missed, want) {
		t.Fatalf("the scan missed %q, want %q", missed, want)
	}
}

// tokenShape is any AgentBus token prefix followed by at least 16 token characters.
var tokenShape = regexp.MustCompile(`ab[a-z]_[A-Za-z0-9._-]{16,}`)

func isTokenIdentByte(b byte) bool {
	return (b >= 'A' && b <= 'Z') || (b >= 'a' && b <= 'z') || (b >= '0' && b <= '9') || b == '_' || b == '-'
}

// findCredTokens returns every AgentBus token in b, ignoring mid-identifier
// matches (e.g. a 16-hex session ID ending in "ab" glued to a turn ID "t_..."
// in SQLite WAL) and retired abt_ matches shorter than 64 characters.
func findCredTokens(b []byte) []string {
	var out []string
	for _, loc := range tokenShape.FindAllIndex(b, -1) {
		start, end := loc[0], loc[1]
		if start > 0 && isTokenIdentByte(b[start-1]) {
			continue
		}
		tok := string(b[start:end])
		if strings.HasPrefix(tok, "abt_") && len(tok) < len("abt_")+64 {
			continue
		}
		out = append(out, tok)
	}
	return out
}

func TestFindCredTokensIgnoresGluedIDs(t *testing.T) {
	// Glued session ID ending in "ab" + turn ID "t_..." from #589 (WAL index).
	wal := []byte("0123456789abcdabt_e6a9ac8a6997c009 s_0123456789abcdabt_e6a9ac8a6997c009")
	if got := findCredTokens(wal); len(got) != 0 {
		t.Fatalf("glued ids matched as tokens: %q", got)
	}
	// Unglued short retired abt_ prefix is also ignored (<64 chars after prefix).
	if got := findCredTokens([]byte(`"abt_e6a9ac8a6997c009"`)); len(got) != 0 {
		t.Fatalf("short retired abt_ matched as token: %q", got)
	}
	// Real active tokens (abr_, abp_, abs_) and 64-char abt_ tokens are still found.
	real := `{"token":"abr_0123456789abcdef","key":"abp_0123456789abcdef","old":"abt_` + strings.Repeat("0a", 32) + `"}`
	got := findCredTokens([]byte(real))
	if len(got) != 3 {
		t.Fatalf("got %d tokens %q, want 3", len(got), got)
	}
}
