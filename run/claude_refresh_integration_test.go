//go:build integration

package run

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/staysup/agentbus/wall"
	"github.com/staysup/agentbus/wall/walltest"
)

// claudeRefreshScript is the stand-in claude of the refresh lock test. It
// does to each lock what a renewal does: makes it, as a file and as a
// folder, and removes it again. Then it writes settings.json, which a walled
// turn never may. Each write is in a subshell of its own, so a refused one
// does not end the script, and each that worked leaves a mark in the copy.
const claudeRefreshScript = `c="$HOME/.claude"; ` +
	`( : > "$c/.oauth_refresh.lock" && rm "$c/.oauth_refresh.lock" && mkdir "$c/.oauth_refresh.lock" && rmdir "$c/.oauth_refresh.lock" ) 2>/dev/null && echo ok > oauth; ` +
	`( : > "$c/.storage-write.lock" && rm "$c/.storage-write.lock" && mkdir "$c/.storage-write.lock" && rmdir "$c/.storage-write.lock" ) 2>/dev/null && echo ok > storage; ` +
	`( : > "$c/settings.json" ) 2>/dev/null && echo ok > settings; ` +
	`echo done > done`

// A walled Claude Code turn on its own login makes and removes the two locks
// it takes before it renews an expired access token, in a real srt wall,
// while its settings.json stays refused. Refused, the renewal failed and
// every call got a 401 "OAuth access token has expired" while the login was
// good (claude 2.1.331, srt 0.0.83, macOS, 2026-12-17, #545). macOS only:
// srt on Linux binds only a write path already on disk ("Skipping
// non-existent write path", #325), and a lock is there only while it is held.
func TestWalledClaudeMakesItsRefreshLocksRealSrt(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("srt on Linux binds only write paths already on disk; a lock is made and removed in the turn (#325)")
	}
	if !walltest.Beside(t) {
		return
	}
	if p := wall.Probe(context.Background(), exec.LookPath, os.Environ()); p.Problem != "" {
		if os.Getenv("AGENTBUS_WALL_REQUIRED") != "" {
			t.Fatalf("srt cannot build a wall here: %s", p.Problem)
		}
		t.Skipf("srt cannot build a wall here: %s", p.Problem)
	}
	home := realDir(t)
	t.Setenv("HOME", home)
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	config := filepath.Join(home, ".claude")
	if err := os.MkdirAll(config, 0o700); err != nil {
		t.Fatal(err)
	}
	e, st := realSrtEngine(t, claudeRefreshScript)
	folder, temp := realDir(t), realDir(t)
	turn, err := e.Start(Request{Harness: "claude", OwnLogin: true, Folder: folder, Copy: true, Temp: temp, Prompt: "hi"})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	<-turn.Done()
	if _, err := os.Stat(filepath.Join(folder, "done")); err != nil {
		t.Fatalf("the turn did not run to its end in the wall: %v\n%s", err, turnRecord(t, st, turn.ID))
	}
	for _, c := range []struct{ mark, lock string }{{"oauth", ".oauth_refresh.lock"}, {"storage", ".storage-write.lock"}} {
		if _, err := os.Stat(filepath.Join(folder, c.mark)); err != nil {
			t.Errorf("the turn could not make and remove %s in its config folder\n%s", c.lock, turnRecord(t, st, turn.ID))
		}
	}
	if _, err := os.Stat(filepath.Join(folder, "settings")); err == nil {
		t.Errorf("the turn wrote its settings.json")
	}
	if _, err := os.Stat(filepath.Join(config, "settings.json")); err == nil {
		t.Errorf("the person's settings.json was written")
	}
}
