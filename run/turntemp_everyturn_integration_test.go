//go:build integration

package run

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/staysup/agentbus/harness"
)

// everyTempVar writes each temp variable of a turn to the file its script
// is given, one a line.
const everyTempVar = `for v in TMPDIR TMP TEMP TEMPDIR GOTMPDIR CLAUDE_CODE_TMPDIR TMPPREFIX; do eval "echo $v=\$$v"; done`

// A turn with no box has a temp folder of its own, whatever its harness (a
// command line's too) and wherever it works: every variable a tool reads its
// temp folder from names it, and it is gone when the turn ends. The session
// state a boxed OpenCode turn keeps in there stays where it was with no box,
// where the session's next turn looks for it.
func TestAnUnboxedTurnHasItsOwnTemp(t *testing.T) {
	names := []string{harness.Shell}
	for _, h := range harness.All() {
		if n := h.Info().Name; !slices.Contains(names, n) {
			names = append(names, n)
		}
	}
	for _, name := range names {
		for _, place := range []string{"folder", "scratch"} {
			t.Run(name+"/"+place, func(t *testing.T) {
				t.Setenv("HOME", realDir(t))
				t.Setenv("XDG_DATA_HOME", "/the/persons/data")
				t.Setenv("GOTMPDIR", "")
				said := filepath.Join(realDir(t), "said")
				e, st := wallEngine(t, `(`+everyTempVar+`; echo "XDG_DATA_HOME=$XDG_DATA_HOME"; [ -d "$TMPDIR" ] && echo there) > "`+said+`"; : > "$TMPDIR/left"`, nil)
				req := Request{Harness: name, Folder: realDir(t), Prompt: "hi"}
				if place == "scratch" {
					req.NewSession = "0123456789abcdef"
					req.Scratch = req.NewSession
				}
				turn, err := e.Start(req)
				if err != nil {
					t.Fatalf("Start: %v", err)
				}
				<-turn.Done()
				if turn.temp == "" || filepath.Dir(turn.temp) != e.TurnTemps() {
					t.Fatalf("the turn's temp folder is %q, want one in the runner's %s\n%s", turn.temp, e.TurnTemps(), turnRecord(t, st, turn.ID))
				}
				b, _ := os.ReadFile(said)
				want := strings.Join(append(tempVars(turn.temp), "XDG_DATA_HOME=/the/persons/data", "there"), "\n") + "\n"
				if string(b) != want {
					t.Errorf("the turn's environment has\n%swant\n%s", b, want)
				}
				if _, err := os.Lstat(turn.temp); !os.IsNotExist(err) {
					t.Errorf("the turn's temp folder is left after it ended: %v", err)
				}
			})
		}
	}
}

// A turn with no box whose temp folder cannot be made starts all the same,
// with the runner's own temp folder, as before it had one, and the log says
// so. A boxed one is refused (TestCopyTurnRefusedWithoutItsOwnTemp).
func TestAnUnboxedTurnStartsWithoutItsOwnTemp(t *testing.T) {
	t.Setenv("HOME", realDir(t))
	was := realDir(t)
	t.Setenv("TMPDIR", was)
	folder := realDir(t)
	var mu sync.Mutex
	var log []string
	e, st := wallEngineEnv(t, `echo "$TMPDIR" > tmpdir`, nil, nil, func(c *Config) {
		c.TurnTempRoot = ""
		c.Logf = func(f string, _ ...any) { mu.Lock(); log = append(log, f); mu.Unlock() }
	})
	turn, err := e.Start(Request{Harness: "claude", Folder: folder, Prompt: "hi"})
	if err != nil {
		t.Fatalf("Start: %v, want the turn to start", err)
	}
	<-turn.Done()
	if b, _ := os.ReadFile(filepath.Join(folder, "tmpdir")); string(b) != was+"\n" {
		t.Errorf("TMPDIR is %q, want the runner's own %q\n%s", b, was, turnRecord(t, st, turn.ID))
	}
	mu.Lock()
	defer mu.Unlock()
	if !slices.ContainsFunc(log, func(l string) bool { return strings.HasPrefix(l, "run.temp_none ") }) {
		t.Errorf("the log %q does not say the turn has no temp folder of its own", log)
	}
}
