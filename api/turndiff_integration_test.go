//go:build integration

package api

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/ids"
	"github.com/staysup/agentbus/isolation"
	"github.com/staysup/agentbus/jobs"
	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/run"
	"github.com/staysup/agentbus/settings"
	"github.com/staysup/agentbus/store"
)

// diffEnv starts an API whose turns run a shell that edits its folder by
// prompt: edit1 and edit2 change files, hold writes its environment to
// <dir>/env-hold and waits for <dir>/release-hold. Every turn prints a
// resume id, so the session continues.
func diffEnv(t *testing.T, perm string) (*env, string) {
	t.Helper()
	dir := t.TempDir()
	script := `for a; do p="$a"; done; echo '{"type":"result","session_id":"sid-'$$'"}'; ` +
		`case "$p" in ` +
		`edit1) printf 'one\nTWO\n' > a.txt; echo new > b.txt; rm -f gone.txt;; ` +
		`edit2) printf 'one\nthree\n' > a.txt;; ` +
		`hold) env > "$D/env-hold.tmp"; mv "$D/env-hold.tmp" "$D/env-hold"; ` +
		`i=0; while [ ! -e "$D/release-hold" ] && [ $i -lt 30000 ]; do sleep 0.02; i=$((i+1)); done;; ` +
		`esac`
	wire := func(agent, baseURL string, _ run.Access) (run.Launch, error) {
		return run.Launch{Path: "/bin/sh", Args: []string{"-c", script, "sh"},
			Env: []string{"PATH=/usr/bin:/bin", "D=" + dir, "ANTHROPIC_BASE_URL=" + baseURL}}, nil
	}
	return stackEnv(t, stack{wire: wire, permissions: perm}), dir
}

// outcomeKept waits for the turn's job to end and its changes to move to
// the record (jobs/outcome.go).
func outcomeKept(t *testing.T, e *env, turn string) queue.Job {
	t.Helper()
	for deadline := time.Now().Add(15 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		j := waitEnded(t, e, turn)
		if res, _ := queue.ReadResult(j.Result); res.ChangesEvent != "" || res.Changes == nil {
			return j
		}
	}
	t.Fatalf("turn %s: its changes did not move to the record", turn)
	return queue.Job{}
}

// waitEnded waits for the turn's job to end.
func waitEnded(t *testing.T, e *env, turn string) queue.Job {
	t.Helper()
	for deadline := time.Now().Add(15 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		j, err := e.q.JobByTurn(queue.DefaultTeam, turn)
		if err != nil {
			t.Fatal(err)
		}
		if j.Ended != nil {
			return j
		}
	}
	t.Fatalf("turn %s did not end", turn)
	return queue.Job{}
}

// wsOfTurn is the workspace a turn runs in, from the record.
func wsOfTurn(t *testing.T, e *env, turn string) string {
	t.Helper()
	j, err := e.q.JobByTurn(queue.DefaultTeam, turn)
	if err != nil {
		t.Fatalf("job of %s: %v", turn, err)
	}
	ws, found, err := e.store.WorkspaceOf(ids.SessionID(j.Session))
	if err != nil || !found {
		t.Fatalf("workspace of %s: found=%v err=%v", turn, found, err)
	}
	return string(ws)
}

// applyAs applies turn's workspace up to turn, through POST
// /api/v0/workspaces/{ws}/apply, as tok.
func applyAs(t *testing.T, e *env, tok, turn string) (int, ApplyState) {
	t.Helper()
	return applyWS(t, e, tok, wsOfTurn(t, e, turn), `{"turn":"`+turn+`"}`)
}

// applyWS posts an apply of ws with the given body (which may be empty). The
// route answers 202 before the apply runs (async by default); on a 202 it waits
// for the outcome the reply named and answers that, read from GET
// /api/v0/workspaces/{ws} as a caller does.
func applyWS(t *testing.T, e *env, tok, ws, body string) (int, ApplyState) {
	t.Helper()
	code, out := as(t, e, tok, "POST", "/api/v0/workspaces/"+ws+"/apply", body)
	var st ApplyState
	if err := json.Unmarshal([]byte(out), &st); err != nil {
		t.Fatalf("apply %s: %d %s", ws, code, out)
	}
	if code == http.StatusAccepted {
		if st.State != "queued" && st.State != "running" || st.Event == "" {
			t.Fatalf("apply %s: 202 %s, want queued with its event", ws, out)
		}
		return code, appliedState(awaitOutcome(t, e, ws, st.Event))
	}
	return code, st
}

// awaitOutcome waits for the outcome of a workspace action the route answered
// 202 for: the event the reply named, read from GET /api/v0/workspaces/{ws}/outcome: the read the
// route docs give every caller.
func awaitOutcome(t *testing.T, e *env, ws, evt string) event.Event {
	t.Helper()
	for deadline := time.Now().Add(15 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		var out event.Event
		if code := getJSON(t, e, "/api/v0/workspaces/"+ws+"/outcome?event="+evt, &out); code == 200 && out.ID == evt {
			return out
		}
	}
	t.Fatalf("workspace %s: no outcome %s on the record", ws, evt)
	return event.Event{}
}

// appliedState is an apply's outcome event as ApplyState shows an apply.
func appliedState(e event.Event) ApplyState {
	st := ApplyState{Turn: e.Turn, Session: e.Session, Event: e.ID}
	if a := e.Applied; a != nil {
		st.State, st.Turns, st.By, st.Error = a.Result, a.Turns, a.By, a.Error
		st.Files, st.Count, st.Truncated, st.Pruned = a.Files, a.Count, a.Truncated, a.Pruned
		for _, c := range a.Conflicts {
			st.Conflicts = append(st.Conflicts, queue.ApplyConflict{Path: c.Path, Why: c.Why, Markers: c.Markers})
		}
	}
	return st
}

// The workspace apply route: an empty body applies the head turn resolved from
// the queue's appliable cursor (not store.HeadTurn); a turn of another
// workspace is 404; an unknown workspace is 404; a direct workspace is 400; a
// malformed body is 400.
func TestWorkspaceApplyRoute(t *testing.T) {
	e, _ := diffEnv(t, filepath.Join(t.TempDir(), settings.PolicyFile))
	folder := t.TempDir()
	os.WriteFile(filepath.Join(folder, "a.txt"), []byte("one\ntwo\n"), 0o644)
	first := e.firstTurn(t, folder, "claude", "edit1", true)
	waitEnded(t, e, first.Turn)
	ws := wsOfTurn(t, e, first.Turn)

	// An empty body applies the workspace's head turn (from the queue cursor).
	if code, st := applyWS(t, e, token, ws, "{}"); code != 202 || st.State != "applied" || len(st.Files) == 0 {
		t.Fatalf("empty-body apply: %d %+v", code, st)
	}
	// A second empty-body apply has nothing to do: 200 already.
	if code, st := applyWS(t, e, token, ws, ""); code != 200 || !st.Already {
		t.Fatalf("second empty-body apply: %d %+v", code, st)
	}

	// A turn of another workspace is refused here, never applied.
	other := e.firstTurn(t, t.TempDir(), "claude", "edit2", true)
	waitEnded(t, e, other.Turn)
	if code, _ := applyWS(t, e, token, ws, `{"turn":"`+other.Turn+`"}`); code != 404 {
		t.Fatalf("apply a turn of another workspace: %d, want 404", code)
	}

	// A malformed or non-object body is 400, not an apply of the head.
	for _, bad := range []string{"null", "[]", "{}}", `{"turn":"x"}}`, `{"nope":1}`} {
		if code, _ := applyWS(t, e, token, ws, bad); code != 400 {
			t.Errorf("malformed body %q: %d, want 400", bad, code)
		}
	}

	// An unknown workspace is 404.
	if code, _ := applyWS(t, e, token, "ws_0000000000000000", "{}"); code != 404 {
		t.Fatalf("unknown workspace apply: %d, want 404", code)
	}

	// A direct (non-sandbox) workspace has nothing to apply: 400.
	direct := e.firstTurn(t, t.TempDir(), "claude", "edit3", false)
	waitEnded(t, e, direct.Turn)
	dws := wsOfTurn(t, e, direct.Turn)
	if code, out := as(t, e, token, "POST", "/api/v0/workspaces/"+dws+"/apply", "{}"); code != 400 || !strings.Contains(out, "folder as it is") {
		t.Fatalf("direct workspace apply: %d %s, want 400", code, out)
	}
}

func diffOf(t *testing.T, e *env, turn string) TurnDiff {
	t.Helper()
	code, out := as(t, e, token, "GET", "/api/v0/turns/"+turn+"/diff", "")
	if code != 200 {
		t.Fatalf("diff %s: %d %s", turn, code, out)
	}
	var d TurnDiff
	if err := json.Unmarshal([]byte(out), &d); err != nil {
		t.Fatal(err)
	}
	return d
}

func turnChangesOf(t *testing.T, e *env, turn string) TurnChangesPage {
	t.Helper()
	code, out := as(t, e, token, "GET", "/api/v0/turns/"+turn+"/changes", "")
	if code != 200 {
		t.Fatalf("changes %s: %d %s", turn, code, out)
	}
	var p TurnChangesPage
	if err := json.Unmarshal([]byte(out), &p); err != nil {
		t.Fatal(err)
	}
	return p
}

// A turn in an isolated copy has a diff with each file's own unified diff,
// and applying it writes the files into the person's folder. The same apply
// again is a no-op. A file the person changed since refuses the next apply
// with 409, naming it, and writes nothing; once it is resolved the apply
// goes through, here from another turn's own token.
func TestTurnDiffAndApply(t *testing.T) {
	perm := filepath.Join(t.TempDir(), settings.PolicyFile)
	e, dir := diffEnv(t, perm)
	folder := t.TempDir()
	fixture := map[string]string{"a.txt": "one\ntwo\n", "gone.txt": "bye\n"}
	for p, c := range fixture {
		if err := os.WriteFile(filepath.Join(folder, p), []byte(c), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	read := func(p string) string {
		b, err := os.ReadFile(filepath.Join(folder, p))
		if err != nil {
			return "<missing>"
		}
		return string(b)
	}

	first := startTurn(t, e, `{"session":"`+e.newSession(t, folder, true)+`","agent":"claude","prompt":"edit1"}`)
	waitEnded(t, e, first.Turn)
	if read("a.txt") != "one\ntwo\n" || read("b.txt") != "<missing>" {
		t.Fatal("the turn's edits reached the person's folder before an apply")
	}
	d := diffOf(t, e, first.Turn)
	if d.Files == nil || !d.Files.Isolated || d.Files.From != "base" || d.Files.To != first.Turn || d.Files.Count != 3 {
		t.Fatalf("files: %+v", d.Files)
	}
	diffs := map[string]string{}
	for _, f := range turnChangesOf(t, e, first.Turn).Changes {
		if f.Diff != nil {
			diffs[f.Path] = f.Change + "\n" + *f.Diff
		}
	}
	// The changes list pages: limit 1 returns one file at a time and
	// next_before walks the rest; count stays 3 and no file is cut.
	paged, before := map[string]bool{}, int64(0)
	for i := 0; i < 5; i++ {
		path := "/api/v0/turns/" + first.Turn + "/changes?limit=1"
		if before > 0 {
			path += "&before=" + strconv.FormatInt(before, 10)
		}
		code, out := as(t, e, token, "GET", path, "")
		if code != 200 {
			t.Fatalf("changes page: %d %s", code, out)
		}
		var p TurnChangesPage
		if err := json.Unmarshal([]byte(out), &p); err != nil {
			t.Fatal(err)
		}
		if p.Count != 3 || len(p.Changes) != 1 {
			t.Fatalf("changes page: count %d, %d files", p.Count, len(p.Changes))
		}
		paged[p.Changes[0].Path] = true
		if p.NextBefore == nil {
			break
		}
		before = *p.NextBefore
	}
	if len(paged) != 3 {
		t.Fatalf("paged %d distinct files, want 3", len(paged))
	}
	want := map[string]string{
		"a.txt":    "modified\n--- a/a.txt\n+++ b/a.txt\n@@ -1,2 +1,2 @@\n one\n-two\n+TWO\n",
		"b.txt":    "added\n--- /dev/null\n+++ b/b.txt\n@@ -0,0 +1 @@\n+new\n",
		"gone.txt": "deleted\n--- a/gone.txt\n+++ /dev/null\n@@ -1 +0,0 @@\n-bye\n",
	}
	for p, w := range want {
		if diffs[p] != w {
			t.Errorf("%s: %q, want %q", p, diffs[p], w)
		}
	}
	if d.Agent != "claude" || d.State != "finished" || d.DurationMS == nil || d.Apply.State != "none" {
		t.Errorf("diff header: agent %q state %q duration %v apply %+v", d.Agent, d.State, d.DurationMS, d.Apply)
	}

	code, st := applyAs(t, e, token, first.Turn)
	if code != 202 || st.State != "applied" || st.Already || !slices.Equal(st.Files, []string{"a.txt", "b.txt", "gone.txt"}) {
		t.Fatalf("apply: %d %+v", code, st)
	}
	if st.By == nil || st.By.Kind != "person" || !slices.Equal(st.Turns, []string{first.Turn}) {
		t.Fatalf("apply: by %+v, turns %v", st.By, st.Turns)
	}
	if read("a.txt") != "one\nTWO\n" || read("b.txt") != "new\n" || read("gone.txt") != "<missing>" {
		t.Fatalf("after the apply: a %q b %q gone %q", read("a.txt"), read("b.txt"), read("gone.txt"))
	}
	again, st2 := applyAs(t, e, token, first.Turn)
	if again != 200 || st2.State != "applied" || !st2.Already || st2.Turn != st.Turn {
		t.Fatalf("second apply: %d %+v", again, st2)
	}
	if d := diffOf(t, e, first.Turn); d.Apply.State != "applied" || d.Apply.Turn != first.Turn {
		t.Errorf("diff after the apply: %+v", d.Apply)
	}

	// The next turn changes a.txt, and so does the person.
	second := startTurn(t, e, `{"agent":"claude","session":"`+first.Session+`","prompt":"edit2"}`)
	waitEnded(t, e, second.Turn)
	os.WriteFile(filepath.Join(folder, "a.txt"), []byte("mine\n"), 0o644)
	code, st = applyAs(t, e, token, second.Turn)
	if code != 202 || st.State != "refused" || len(st.Conflicts) != 1 || st.Conflicts[0].Path != "a.txt" ||
		st.Conflicts[0].Why != "changed in your folder since the checkpoint" || !strings.Contains(st.Error, "a.txt") {
		t.Fatalf("apply over the person's edit: %d %+v", code, st)
	}
	if read("a.txt") != "mine\n" {
		t.Fatalf("a refused apply wrote a.txt: %q", read("a.txt"))
	}

	// Resolved, and applied by a turn of the session with its own token.
	// With apply off in [agent_api] (off by default too), the token is
	// refused first.
	os.WriteFile(filepath.Join(folder, "a.txt"), []byte("one\nTWO\n"), 0o644)
	os.WriteFile(perm, []byte("[agent_api]\napply = false\n"), 0o600)
	held := startTurn(t, e, `{"agent":"claude","session":"`+first.Session+`","prompt":"hold"}`)
	tok := tokenOf(t, dir, "hold")
	ws := wsOfTurn(t, e, first.Turn)
	if code, out := as(t, e, tok, "POST", "/api/v0/workspaces/"+ws+"/apply", `{"turn":"`+second.Turn+`"}`); code != 403 || !strings.Contains(out, "Agents may apply is off in Settings") {
		t.Fatalf("apply switched off: %d %s", code, out)
	}
	// The person turns it on while the turn runs: that reaches the next turn,
	// never the running one (O2.4).
	os.WriteFile(perm, []byte("[agent_api]\napply = true\n"), 0o600)
	if code, out := as(t, e, tok, "POST", "/api/v0/workspaces/"+ws+"/apply", `{"turn":"`+second.Turn+`"}`); code != 403 || !strings.Contains(out, "Agents may apply is off in Settings") {
		t.Fatalf("apply switched on mid-turn reached the running turn: %d %s", code, out)
	}
	release(dir, "hold")
	waitEnded(t, e, held.Turn)
	os.Remove(filepath.Join(dir, "release-hold"))
	os.Remove(filepath.Join(dir, "env-hold"))
	third := startTurn(t, e, `{"agent":"claude","session":"`+first.Session+`","prompt":"hold"}`)
	tok = tokenOf(t, dir, "hold")
	// apply is not in the workspace lane (it reads finished checkpoints and the
	// folder, never the live copy), so a turn token applies an earlier turn's
	// changes while its own turn runs, at once.
	code, st = applyAs(t, e, tok, second.Turn)
	if code != 202 || st.State != "applied" || !slices.Equal(st.Files, []string{"a.txt"}) || read("a.txt") != "one\nthree\n" {
		t.Fatalf("apply by a turn token: %d %+v, a.txt %q", code, st, read("a.txt"))
	}
	if st.By == nil || st.By.Kind != "agent" || st.By.Session != first.Session || st.By.Turn != third.Turn ||
		!slices.Equal(st.Turns, []string{second.Turn}) {
		t.Fatalf("apply by a turn token: by %+v, turns %v", st.By, st.Turns)
	}
	// Each apply is in the record once, as turn.applied, and the diff
	// reads it from there.
	var applied []event.Applied
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		recs, err := e.store.After(0, store.Filter{Session: first.Session, Only: true}, 1000)
		if err != nil {
			t.Fatal(err)
		}
		applied = applied[:0]
		for _, r := range recs {
			var ev event.Event
			if r.Kind == event.WorkspaceApplied && json.Unmarshal(r.Data, &ev) == nil && ev.Applied != nil {
				applied = append(applied, *ev.Applied)
			}
		}
		if len(applied) >= 3 {
			break
		}
	}
	if len(applied) != 3 || applied[0].Result != "applied" || applied[1].Result != "refused" || len(applied[1].Conflicts) != 1 ||
		applied[2].Result != "applied" || applied[2].By.Kind != "agent" {
		t.Fatalf("turn.applied events: %+v", applied)
	}
	if d := diffOf(t, e, second.Turn); d.Apply.State != "applied" || d.Apply.By == nil || d.Apply.By.Kind != "agent" {
		t.Errorf("diff after the agent's apply: %+v", d.Apply)
	}
	// A running turn cannot be applied.
	if code, out := as(t, e, token, "POST", "/api/v0/workspaces/"+ws+"/apply", `{"turn":"`+third.Turn+`"}`); code != 400 || !strings.Contains(out, applyNotEnded) {
		t.Errorf("apply of a running turn: %d %s", code, out)
	}
	release(dir, "hold")
	waitEnded(t, e, third.Turn)
	if code, out := as(t, e, token, "POST", "/api/v0/workspaces/"+ws+"/apply", `{"turn":"t_0000000000000000"}`); code != 404 {
		t.Errorf("apply of an unknown turn: %d %s", code, out)
	}
}

// A turn's changes have one source, its checkpoints, whatever the isolation
// backend: the job's result holds what the backend's Diff of the turn's
// start and end checkpoints answers, and GET /turns/{id}/diff shows the
// same. In a folder used as it is (a direct workspace), the folder changes in
// place and AgentBus keeps no record of the changes (0.6.5): no turn.changed,
// and the diff's files are null. (The copy's private git repo tracks the copy
// for Discard; it never touches the person's folder -- TestDiscardLeavesThePersonsRepo.)
func TestTurnChangesAreTheCheckpointDiff(t *testing.T) {
	for _, setting := range []string{settings.IsolationCopy, settings.IsolationOverlay, settings.IsolationNone} {
		t.Run(setting, func(t *testing.T) {
			// Where no overlay can be mounted, the setting falls back to
			// copy, which the copy subtest already covers.
			if setting == settings.IsolationOverlay {
				if why := isolation.OverlayWhy(t.TempDir()); why != "" {
					t.Skip("no overlay can be mounted here, so the setting would fall back to copy: " + why)
				}
			}
			perm := filepath.Join(t.TempDir(), settings.PolicyFile)
			if err := os.WriteFile(perm, []byte("isolation = \""+setting+"\"\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			e, _ := diffEnv(t, perm)
			folder := t.TempDir()
			for p, c := range map[string]string{"a.txt": "one\ntwo\n", "gone.txt": "bye\n"} {
				if err := os.WriteFile(filepath.Join(folder, p), []byte(c), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			// The sandbox is the switch for copy-or-folder; the isolation
			// setting only picks the backend, so "none" is tested as a direct
			// (sandbox false) workspace, not a sandbox one that ignores it.
			sandbox := setting != settings.IsolationNone
			first := startTurn(t, e, `{"session":"`+e.newSession(t, folder, sandbox)+`","agent":"claude","prompt":"edit1"}`)
			waitEnded(t, e, first.Turn)
			second := startTurn(t, e, `{"agent":"claude","session":"`+first.Session+`","prompt":"edit2"}`)
			waitEnded(t, e, second.Turn)
			for _, c := range []struct {
				st    Started
				count int
			}{{first, 3}, {second, 1}} {
				j := outcomeKept(t, e, c.st.Turn)
				res, err := queue.ReadResult(j.Result)
				if setting == settings.IsolationNone {
					changed, cerr := jobs.Changes(e.store, j)
					if err != nil || res.Changes != nil || res.ChangesEvent != "" || res.Changeset != "" || changed != nil || cerr != nil {
						t.Fatalf("turn %s in the folder recorded changes: %s, %+v, %v", c.st.Turn, j.Result, changed, cerr)
					}
					if d := diffOf(t, e, c.st.Turn); d.Files != nil {
						t.Fatalf("turn %s in the folder: the diff has files %+v", c.st.Turn, d.Files)
					}
					continue
				}
				if err != nil || res.Changes != nil || res.ChangesEvent == "" {
					t.Fatalf("turn %s: the job keeps more than a pointer: %s", c.st.Turn, j.Result)
				}
				changed, err := jobs.Changes(e.store, j)
				if err != nil || changed == nil || changed.Count != c.count {
					t.Fatalf("turn %s: turn.changed %+v, %v", c.st.Turn, changed, err)
				}
				if d := diffOf(t, e, c.st.Turn); !reflect.DeepEqual(d.Files, filesSummary(changed)) {
					t.Fatalf("turn %s: the diff %+v is not the record's %+v", c.st.Turn, d.Files, changed)
				}
				// The copy is at <workdir>/<id>, named by its space: the
				// backend diffs the turn's checkpoints again, and answers what
				// the result holds. No path of the runner's is in the result.
				if res.Folder != "" || j.Workspace == nil || j.Workspace.Space == "" || res.Changeset == "" {
					t.Fatalf("turn %s: result folder %q, workspace %+v, changeset %q", c.st.Turn, res.Folder, j.Workspace, res.Changeset)
				}
				s, err := isolation.LoadID(e.workdir, j.Workspace.Space)
				if err != nil {
					t.Fatal(err)
				}
				if s.Backend != setting || s.Fallback != "" {
					t.Fatalf("turn %s ran in a %s copy (%s), not %s", c.st.Turn, s.Backend, s.Fallback, setting)
				}
				b, _ := isolation.Get(s.Backend)
				want, err := b.Diff(s, changed.From, changed.To)
				if err != nil || changed.To != c.st.Turn || !reflect.DeepEqual(jobs.EventChanges(&want), changed) {
					t.Fatalf("turn %s: the record %+v is not the checkpoints' diff %+v (%v)", c.st.Turn, changed, want, err)
				}
			}
			if b, err := os.ReadFile(filepath.Join(folder, "a.txt")); setting == settings.IsolationNone && string(b) != "one\nthree\n" {
				t.Fatalf("the folder used as it is has a.txt %q, %v", b, err)
			}
		})
	}
}

// actWS posts a discard, update or close of ws, which answers 202 with the
// event its outcome will be, and waits for that outcome on the record.
func actWS(t *testing.T, e *env, tok, ws, action, body string) event.Event {
	t.Helper()
	code, out := as(t, e, tok, "POST", "/api/v0/workspaces/"+ws+"/"+action, body)
	var st struct {
		State string `json:"state"`
		Event string `json:"event"`
	}
	if err := json.Unmarshal([]byte(out), &st); err != nil || code != http.StatusAccepted || st.State != "queued" || st.Event == "" {
		t.Fatalf("%s %s: %d %s, want 202 queued with its event", action, ws, code, out)
	}
	return awaitOutcome(t, e, ws, st.Event)
}
