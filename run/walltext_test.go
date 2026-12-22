package run

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

// Every temp variable ends in a slash, as macOS's own TMPDIR does (macOS
// tar joins $TMPDIR and tar.md.XXXXXX with none), and zsh's TMPPREFIX is in
// the turn's temp folder (zsh writes a here-document there, never in
// TMPDIR). A dir given with a slash gets one, not two.
func TestTempVarsEndInASlash(t *testing.T) {
	for _, dir := range []string{"/w/temps/s1", "/w/temps/s1/"} {
		got := tempVars(dir)
		for _, name := range tempEnv {
			if !slices.Contains(got, name+"=/w/temps/s1/") {
				t.Errorf("tempVars(%q) has no %s=/w/temps/s1/: %q", dir, name, got)
			}
		}
		if !slices.Contains(got, "TMPPREFIX=/w/temps/s1/zsh") {
			t.Errorf("tempVars(%q) has no TMPPREFIX in the folder: %q", dir, got)
		}
	}
}

// The xcrun shims' cache goes to a file in the session's cache by xcrun_db,
// so it never writes the system's temp folder, which the wall refuses.
func TestXcrunCacheInTheSessionCache(t *testing.T) {
	if !slices.Contains(cacheVars("/c", nil), "xcrun_db="+filepath.Join("/c", "xcrun_db")) {
		t.Errorf("no xcrun_db in %q", cacheVars("/c", nil))
	}
}

// Go's telemetry goes to the session's cache by TEST_TELEMETRY_DIR, and the
// person's mode file is linked in from Go's own folder on each system.
func TestGoTelemetryInTheSessionCache(t *testing.T) {
	if !slices.Contains(cacheVars("/c", nil), "TEST_TELEMETRY_DIR="+filepath.Join("/c", "go-telemetry")) {
		t.Errorf("no TEST_TELEMETRY_DIR in %q", cacheVars("/c", nil))
	}
	if got := goTelemetryHome("darwin"); got != "Library/Application Support/go/telemetry" {
		t.Errorf("macOS: %q", got)
	}
	if got := goTelemetryHome("linux"); got != ".config/go/telemetry" {
		t.Errorf("Linux: %q", got)
	}
}

// The machine's folders go just ahead of /usr/bin, each once: what is ahead
// of /usr/bin stays ahead, and a PATH with no /usr/bin is left as it is.
func TestWallPathGoesAheadOfUsrBin(t *testing.T) {
	dev := []string{"/Dev/usr/bin"}
	for path, want := range map[string]string{
		"/usr/bin:/bin":                           "/Dev/usr/bin:/usr/bin:/bin",
		"/opt/homebrew/bin:/usr/bin:/bin":         "/opt/homebrew/bin:/Dev/usr/bin:/usr/bin:/bin",
		"/Dev/usr/bin:/opt/homebrew/bin:/usr/bin": "/opt/homebrew/bin:/Dev/usr/bin:/usr/bin",
		"/opt/homebrew/bin:/bin":                  "/opt/homebrew/bin:/bin",
		"":                                        "",
	} {
		if got := wallPath(dev, path); got != want {
			t.Errorf("wallPath(%q) = %q, want %q", path, got, want)
		}
	}
}

// A refused write under the shared /tmp or macOS's own per-user temp folder
// names $TMPDIR; the system temp folder's says to give mktemp a template
// there, as the scratch line does. Any other path says neither.
func TestRefusedTextNamesTheTurnsTemp(t *testing.T) {
	for _, p := range []string{"/tmp", "/private/tmp/x"} {
		if got := refusedText(p); !strings.Contains(got, "$TMPDIR") || strings.Contains(got, "mktemp") {
			t.Errorf("refusedText(%q) = %q", p, got)
		}
	}
	for _, p := range []string{"/private/var/folders/k5/19hxtft57zlbppyvj3ftwgjw0000gn/T/xcrun_db-t3iJ3vXg",
		"/var/folders/k5/abc/T/tmp.X1y2Z3", "/private/var/folders/k5/abc/T"} {
		if got := refusedText(p); !strings.Contains(got, "$TMPDIR") || !strings.Contains(got, `mktemp "$TMPDIR/x.XXXXXX"`) {
			t.Errorf("refusedText(%q) = %q, want $TMPDIR and the mktemp template", p, got)
		}
	}
	for _, p := range []string{"/private/var/folders/k5/abc/C/mds/x", "/private/var/folders/k5/abc/Tx", "/Users/me/.zshrc"} {
		if got := refusedText(p); strings.Contains(got, "mktemp") || strings.Contains(got, "shared /tmp") {
			t.Errorf("refusedText(%q) = %q, want the plain text", p, got)
		}
	}
	if !strings.Contains(WallScratchLine, "$TMPDIR") || !strings.Contains(WallScratchLine, `mktemp "$TMPDIR/x.XXXXXX"`) {
		t.Errorf("the scratch line %q names no mktemp template under $TMPDIR", WallScratchLine)
	}
}

// Off macOS, Go reads its telemetry mode below XDG_CONFIG_HOME when that is
// an absolute path, so the link of the person's mode file comes from there
// (found in review 2026-12-11); on macOS Go reads no XDG variable. The
// link is checked with goos as the runner's, so it runs on every system.
func TestGoTelemetryModeFromXDGConfig(t *testing.T) {
	if got := goTelemetryXDG("linux"); got != filepath.Join("go", "telemetry") {
		t.Errorf("Linux: %q", got)
	}
	if got := goTelemetryXDG("darwin"); got != "" {
		t.Errorf("macOS: %q", got)
	}
	if runtime.GOOS == "darwin" {
		return
	}
	xdg := t.TempDir()
	dir := filepath.Join(xdg, "go", "telemetry")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "mode"), []byte("off"), 0o600); err != nil {
		t.Fatal(err)
	}
	own := t.TempDir()
	if err := linkCacheConfig(own, []string{"HOME=" + t.TempDir(), "XDG_CONFIG_HOME=" + xdg}); err != nil {
		t.Fatal(err)
	}
	if got, err := os.Readlink(filepath.Join(own, "go-telemetry", "mode")); err != nil || got != filepath.Join(dir, "mode") {
		t.Errorf("the mode link is %q (%v), want %s", got, err, filepath.Join(dir, "mode"))
	}
}
