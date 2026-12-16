//go:build integration

package run

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/staysup/agentbus/settings"
	"github.com/staysup/agentbus/store"
)

// A walled turn's hint is built from the list its wall enforces
// (Config.WallWritable, given the wall the turn runs in) and kept while the
// turn runs: it names each writable path, the turn's own $TMPDIR as the turn's
// environment holds it (case 1 of 12-15: a write to /tmp), where the turn's
// own processes are listed (case 2: a refused ps), and where the turn may
// write (case 3: a write outside the copy). It goes once the turn ends. A
// Direct turn, which has no wall, has none.
func TestWalledTurnKeepsItsHint(t *testing.T) {
	for _, copy := range []bool{true, false} {
		t.Setenv("HOME", realTemp(t))
		path := filepath.Join(t.TempDir(), settings.PolicyFile)
		writePerm(t, path, "")
		st, err := store.Open(filepath.Join(t.TempDir(), "events.db"))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { st.Close() })
		data := realTemp(t)
		var built Wall
		e, err := New(Config{Store: st, BaseURL: "http://127.0.0.1:1", Settings: settings.NewFiles(filepath.Dir(path)),
			Wire: func(string, string, Access) (Launch, error) {
				return Launch{Path: "/bin/sh", Args: []string{"-c", "exec sleep 100000"}}, nil
			},
			Wall: func(w Wall, argv []string) ([]string, string, error) {
				built = w
				return argv, "s", os.Mkdir(w.Dir, 0o700)
			},
			WallWritable: func(w Wall) ([]string, error) {
				if w.Dir != built.Dir {
					t.Errorf("the hint's list is of wall %q, want the turn's own %q", w.Dir, built.Dir)
				}
				return append(append([]string{w.Folder}, w.Keep...), "/state/of/a/cli"), nil
			},
			WallFolders: func() ([]string, string) { return []string{realTemp(t)}, data }, WallFiles: filepath.Join(data, "walls")})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(e.StopAll)
		folder, temp := realTemp(t), realTemp(t)
		turn, err := e.Start(Request{Harness: "claude", Folder: folder, Copy: copy, Temp: temp, Prompt: "hi"})
		if err != nil {
			t.Fatalf("copy %v: Start: %v", copy, err)
		}
		hint := e.WallHint(turn.Session, turn.ID)
		if !copy {
			if hint != "" {
				t.Errorf("a Direct turn has a hint: %q", hint)
			}
			e.Stop(turn.ID)
			turn.Ended()
			continue
		}
		tmp := filepath.Join(temp, turn.Session)
		for _, want := range []string{
			"  - " + folder + "\n", "  - " + tmp + "\n", "  - /state/of/a/cli\n",
			"$TMPDIR, which is " + tmp + "/, never in /tmp", `mktemp "$TMPDIR/x.XXXXXX"`,
			"GET /api/v0/turns/" + turn.ID + "/processes", "an agent that can see them",
		} {
			if !strings.Contains(hint, want) {
				t.Errorf("the hint does not hold %q:\n%s", want, hint)
			}
		}
		if e.WallHint(turn.Session, "t_0000000000000000") != "" || e.WallHint("other", turn.ID) != "" {
			t.Error("another turn's hint is this turn's")
		}
		e.Stop(turn.ID)
		turn.Ended()
		if h := e.WallHint(turn.Session, turn.ID); h != "" {
			t.Errorf("the hint outlived its turn: %q", h)
		}
	}
}
