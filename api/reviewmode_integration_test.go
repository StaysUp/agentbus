//go:build integration

package api

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/run"
	"github.com/staysup/agentbus/store"
	"github.com/staysup/agentbus/testwait"
)

// reviewModeEnv is askEnv whose fake reviewer writes a file in its folder and
// holds, so a test reads its token and folder: a review of a turn reports as
// prompt "review", a review of the unapplied set as "reviewall".
func reviewModeEnv(t *testing.T) (*env, string) {
	t.Helper()
	dir := t.TempDir()
	script := `p=$(cat); echo '{"type":"result","session_id":"sid-'$$'"}'; ` +
		`case "$p" in "[AgentBus]"*|quick) exit 0;; "Review a change"*) p=review; printf reviewed > reviewer-wrote.txt;; "Review the changes"*) p=reviewall;; esac; ` +
		argsDump(`"$D/args-$p"`) + copyTools("tools-$p") + `env > "$D/env-$p.tmp"; pwd > "$D/pwd-$p.tmp"; mv "$D/pwd-$p.tmp" "$D/pwd-$p"; mv "$D/env-$p.tmp" "$D/env-$p"; ` +
		holdUntil(`$D/release-$p`)
	wire := func(agent, baseURL string, _ run.Access) (run.Launch, error) {
		return run.Launch{Path: "/bin/sh", Args: []string{"-c", script, "sh"},
			Env: []string{"PATH=/usr/bin:/bin", "D=" + dir, "ANTHROPIC_BASE_URL=" + baseURL}}, nil
	}
	e := stackEnv(t, stack{wire: wire})
	releaseAllAtEnd(t, dir)
	return e, dir
}

func reviewCall(id int, args string) string {
	return fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":"tools/call","params":{"name":"review_turn","arguments":%s}}`, id, args)
}

func waitFinished(t *testing.T, e *env, turn string) {
	t.Helper()
	testwait.Until(t, "turn "+turn+" to end", func() bool {
		j, err := e.q.JobByTurn(queue.DefaultTeam, turn)
		return err == nil && j.State == queue.Finished
	})
}

// 0.6.15: a direct coordinator asks a copy reviewer to review one of its
// turns. The review runs in a copy workspace of its own on the same folder,
// which holds the direct work. Its token reads that turn (the turn, its
// diff, changes and record), and what else its key may, as any turn's does. Its
// writes stay in its own copy, and it changes no other workspace.
func TestDirectCoordinatorReviewsWithACopyReviewer(t *testing.T) {
	t.Parallel()
	e, dir := reviewModeEnv(t)
	withAgents(t, e)
	lead := saveAgent(t, e, "POST", "/api/v0/agents", `{"name":"Lead","harness":"claude","access":"subscription","mode":"direct","box":"none"}`)
	rev := saveAgent(t, e, "POST", "/api/v0/agents", `{"name":"Reviewer","harness":"claude","access":"subscription","mode":"copy"}`)
	folder := t.TempDir()
	first := e.firstTurn(t, folder, string(lead.ID), "first", false)
	release(dir, "first")
	waitFinished(t, e, first.Turn)
	root := startTurn(t, e, fmt.Sprintf(`{"session":%q,"agent":%q,"prompt":"root"}`, first.Session, lead.ID))
	tok := tokenOf(t, dir, "root")
	home := workspaceOf(t, e, first.Session)

	_, session := callAskAgent(t, e, tok, reviewCall(1, fmt.Sprintf(`{"turn":%q,"agent":%q}`, first.Turn, rev.ID)))
	w := workspaceOf(t, e, session)
	if w.ID == home.ID || w.Mode != store.ModeCopy || !w.Asked || w.FolderRef != home.FolderRef {
		t.Fatalf("the review's workspace %+v, want an asked copy of %s", w, home.FolderRef)
	}
	rtok := tokenOf(t, dir, "review")
	for _, path := range []string{"/api/v0/turns/" + first.Turn, "/api/v0/turns/" + first.Turn + "/diff",
		"/api/v0/turns/" + first.Turn + "/changes", "/api/v0/turns/" + first.Turn + "/record"} {
		if code, out := as(t, e, rtok, "GET", path, ""); code != http.StatusOK {
			t.Errorf("the reviewer reads %s: %d %s", path, code, out)
		}
	}
	if code, out := as(t, e, rtok, "GET", "/api/v0/turns/"+root.Turn, ""); code != http.StatusOK {
		t.Errorf("the reviewer reads the coordinator's other turn: %d %s, want 200, as its key lets it", code, out)
	}
	for op, why := range map[string]string{"apply": " forbid applyWorkspace", "close": turnEditsRefused} {
		if code, out := as(t, e, rtok, "POST", "/api/v0/workspaces/"+home.ID+"/"+op, ""); code != http.StatusForbidden || !strings.Contains(out, why) {
			t.Errorf("the reviewer's %s of the coordinator's workspace: %d %s, want 403 %q", op, code, out, why)
		}
	}
	// Named with another session (its own, which it may read), the turn is not
	// found there: nothing is read.
	if code, out := as(t, e, rtok, "GET", "/api/v0/turns/"+first.Turn+"/diff?session="+session, ""); code == http.StatusOK {
		t.Errorf("the reviewer read the turn under its own session: %s", out)
	}
	if pwd := pwdOf(t, dir, "review"); pwd == folder || strings.HasPrefix(pwd, folder+string(filepath.Separator)) {
		t.Fatalf("the reviewer ran in the folder: %s", pwd)
	}
	if _, err := os.Stat(filepath.Join(folder, "reviewer-wrote.txt")); err == nil {
		t.Fatal("the reviewer's write reached the folder")
	}
	// It is told it runs apart, and what its folder holds (run.askedLine).
	if b, err := os.ReadFile(filepath.Join(dir, "args-review")); err != nil || !strings.Contains(string(b), "You run in a workspace of your own") {
		t.Errorf("the reviewer was not told it runs apart: %v\n%s", err, b)
	}

	// The whole unapplied set: the coordinator's workspace's changes.
	_, all := callAskAgent(t, e, tok, reviewCall(2, fmt.Sprintf(`{"agent":%q}`, rev.ID)))
	if workspaceOf(t, e, all).ID == home.ID {
		t.Fatal("the review of the set opened in the coordinator's workspace")
	}
	atok := tokenOf(t, dir, "reviewall")
	if code, out := as(t, e, atok, "GET", "/api/v0/workspaces/"+home.ID+"/changes", ""); code != http.StatusOK {
		t.Errorf("the set's reviewer reads the coordinator's changes: %d %s", code, out)
	}
}

// A review of a turn its asker may not read itself is refused, with a fixed
// reason, before anything is made: a turn whose key forbids a read cannot have
// its reviewer read it.
func TestReviewOfATurnTheAskerMayNotReadIsRefused(t *testing.T) {
	t.Parallel()
	e, dir := reviewModeEnv(t)
	withAgents(t, e)
	lead := saveAgent(t, e, "POST", "/api/v0/agents", `{"name":"Lead","harness":"claude","access":"subscription","mode":"direct","box":"none"}`)
	rev := saveAgent(t, e, "POST", "/api/v0/agents", `{"name":"Reviewer","harness":"claude","access":"subscription","mode":"copy"}`)
	direct := e.firstTurn(t, t.TempDir(), string(lead.ID), "first", false)
	if code, raw := with(t, e, token, "PATCH", "/api/v0/keys/"+rev.KeyID, `{"version":1,"policy":{"forbid":[{"action":"permissions"},{"action":"applyWorkspace"},{"action":"read","on":"Session::`+direct.Session+`"}]}}`); code != http.StatusOK {
		t.Fatalf("narrow the asker's key: %d %s", code, raw)
	}
	copied := e.firstTurn(t, gitRepo(t), string(rev.ID), "root", true)
	tok := tokenOf(t, dir, "root")
	// The two turns are two jobs, started in no set order: the record lists a
	// turn once its runner starts it. Wait for both, so a third is the only
	// thing the count below can find (macOS CI, 2026-12-10: the direct turn
	// was still starting when the count was read).
	listed := func() []string {
		n, err := e.store.Turns(store.TurnQuery{Limit: 50})
		if err != nil {
			t.Fatal(err)
		}
		var ids []string
		for _, x := range n.Turns {
			ids = append(ids, x.ID)
		}
		return ids
	}
	testwait.Until(t, "both turns to be listed", func() bool { return len(listed()) == 2 })
	jobs := func() int {
		all, err := e.q.List(queue.DefaultTeam, queue.Filter{}, 50)
		if err != nil {
			t.Fatal(err)
		}
		return len(all)
	}
	before := jobs()
	code, out := as(t, e, tok, "POST", "/api/v0/mcp", reviewCall(1, fmt.Sprintf(`{"turn":%q,"agent":%q}`, direct.Turn, rev.ID)))
	if code != http.StatusOK || !strings.Contains(out, `"isError":true`) || !strings.Contains(out, "forbid read on Session::"+direct.Session) {
		t.Fatalf("a review of an unreadable turn: %d %s", code, out)
	}
	if ids := listed(); len(ids) != 2 {
		t.Fatalf("the refused review started a turn: %v, want only %s and %s", ids, direct.Turn, copied.Turn)
	}
	// A third turn queued but not yet started is not listed: the queue
	// holds it from the moment it is asked for.
	if after := jobs(); after != before {
		t.Fatalf("the refused review queued work: %d jobs, %d before", after, before)
	}
}

// #729: a Copy author asks a Copy reviewer to review its work. The review runs
// in its own copy forked from the author's copy as it is now, never in the
// author's workspace: the reviewer sees the author's unapplied files, its own
// writes and test caches stay in its fork, the review reply delivers back to
// the author's session, a follow-up author turn does not see the reviewer's
// files, and applying the author's workspace with no turn named applies only
// the author's changes under the author's turn.
func TestCopyAuthorReviewsWithCopyReviewerKeepsReviewerWritesOutOfApply(t *testing.T) {
	t.Parallel()
	e, dir := reviewModeEnv(t)
	withAgents(t, e)
	author := saveAgent(t, e, "POST", "/api/v0/agents", `{"name":"Author","harness":"claude","access":"subscription","mode":"copy"}`)
	rev := saveAgent(t, e, "POST", "/api/v0/agents", `{"name":"Reviewer","harness":"claude","access":"subscription","mode":"copy"}`)
	folder := t.TempDir()

	// Turn 1: the author writes author.txt in its Copy workspace and ends.
	first := e.firstTurn(t, folder, string(author.ID), "first", true)
	authorPWD := pwdOf(t, dir, "first")
	if err := os.WriteFile(filepath.Join(authorPWD, "author.txt"), []byte("author v1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	release(dir, "first")
	waitFinished(t, e, first.Turn)

	// Turn 2: a live turn in the author's session drives the review.
	root := startTurn(t, e, fmt.Sprintf(`{"session":%q,"agent":%q,"prompt":"root"}`, first.Session, author.ID))
	tok := tokenOf(t, dir, "root")
	home := workspaceOf(t, e, first.Session)

	// Review of the author's first turn.
	revTurn, revSession := callAskAgent(t, e, tok, reviewCall(1, fmt.Sprintf(`{"turn":%q,"agent":%q}`, first.Turn, rev.ID)))
	w := workspaceOf(t, e, revSession)
	if w.ID == home.ID || w.Mode != store.ModeCopy || !w.Asked || w.From == nil || w.From.Workspace != home.ID || w.From.Checkpoint == "" {
		t.Fatalf("the review workspace %+v, want an asked copy forked from %s", w, home.ID)
	}

	// The reviewer runs in its own copy, sees author.txt, and writes its own
	// file plus a cache file without touching the author's copy or folder.
	revPWD := pwdOf(t, dir, "review")
	if revPWD == authorPWD || revPWD == folder {
		t.Fatalf("the reviewer ran in %s (author %s, folder %s), want its own copy", revPWD, authorPWD, folder)
	}
	if b, err := os.ReadFile(filepath.Join(revPWD, "author.txt")); err != nil || string(b) != "author v1\n" {
		t.Fatalf("the reviewer copy did not hold author.txt: %q %v", b, err)
	}
	if err := os.WriteFile(filepath.Join(revPWD, "reviewer.txt"), []byte("from reviewer\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(revPWD, ".cache"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(revPWD, ".cache", "test.json"), []byte(`{"cached":true}`), 0o644); err != nil {
		t.Fatal(err)
	}

	// Authority: the reviewer reads the reviewed turn and cannot apply or close
	// the author's workspace.
	rtok := tokenOf(t, dir, "review")
	for _, path := range []string{"/api/v0/turns/" + first.Turn, "/api/v0/turns/" + first.Turn + "/diff",
		"/api/v0/turns/" + first.Turn + "/changes", "/api/v0/turns/" + first.Turn + "/record"} {
		if code, out := as(t, e, rtok, "GET", path, ""); code != http.StatusOK {
			t.Errorf("the reviewer reads %s: %d %s", path, code, out)
		}
	}
	for op, why := range map[string]string{"apply": " forbid applyWorkspace", "close": turnEditsRefused} {
		if code, out := as(t, e, rtok, "POST", "/api/v0/workspaces/"+home.ID+"/"+op, ""); code != http.StatusForbidden || !strings.Contains(out, why) {
			t.Errorf("the reviewer's %s of the author's workspace: %d %s, want 403 %q", op, code, out, why)
		}
	}
	if b, err := os.ReadFile(filepath.Join(dir, "args-review")); err != nil ||
		!strings.Contains(string(b), "You run in a workspace of your own") ||
		strings.Contains(string(b), "less room than that agent") {
		t.Errorf("unexpected askedLine for Copy-on-Copy reviewer: %v\n%s", err, b)
	}

	// Review of the whole unapplied set (no turn named) also gets its own copy
	// and reads the author workspace's changes without editing it.
	allTurn, allSession := callAskAgent(t, e, tok, reviewCall(2, fmt.Sprintf(`{"agent":%q}`, rev.ID)))
	wAll := workspaceOf(t, e, allSession)
	if wAll.ID == home.ID || wAll.Mode != store.ModeCopy || !wAll.Asked || wAll.From == nil || wAll.From.Workspace != home.ID {
		t.Fatalf("the set review workspace %+v, want an asked copy forked from %s", wAll, home.ID)
	}
	atok := tokenOf(t, dir, "reviewall")
	if code, out := as(t, e, atok, "GET", "/api/v0/workspaces/"+home.ID+"/changes", ""); code != http.StatusOK {
		t.Errorf("the set reviewer reads the author's changes: %d %s", code, out)
	}
	for op, why := range map[string]string{"apply": " forbid applyWorkspace", "close": turnEditsRefused} {
		if code, out := as(t, e, atok, "POST", "/api/v0/workspaces/"+home.ID+"/"+op, ""); code != http.StatusForbidden || !strings.Contains(out, why) {
			t.Errorf("the set reviewer's %s of the author's workspace: %d %s, want 403 %q", op, code, out, why)
		}
	}

	// End both reviews and the driving turn; both replies deliver to the author.
	release(dir, "review")
	release(dir, "reviewall")
	release(dir, "root")
	waitFinished(t, e, revTurn)
	waitFinished(t, e, allTurn)
	waitFinished(t, e, root.Turn)

	// A reviewer's fork workspace can never be applied to the folder.
	if code, out := as(t, e, token, "POST", "/api/v0/workspaces/"+w.ID+"/apply", "{}"); code != http.StatusBadRequest || !strings.Contains(out, forkNotApplied) {
		t.Fatalf("apply of reviewer fork: %d %s, want 400 %q", code, out, forkNotApplied)
	}

	// Review replies reach the author's session.
	delivered := deliverUntil(t, e, first.Session, 2)
	for _, tn := range delivered {
		waitFinished(t, e, tn.ID)
	}

	// Multi-turn follow-up: the author's next turn runs in home without any of
	// the reviewer's files and writes author2.txt.
	second := startTurn(t, e, fmt.Sprintf(`{"session":%q,"agent":%q,"prompt":"second"}`, first.Session, author.ID))
	secondPWD := pwdOf(t, dir, "second")
	for _, leaked := range []string{"reviewer-wrote.txt", "reviewer.txt", filepath.Join(".cache", "test.json")} {
		if _, err := os.Stat(filepath.Join(secondPWD, leaked)); err == nil {
			t.Fatalf("reviewer file %s leaked into author workspace %s", leaked, secondPWD)
		}
	}
	if err := os.WriteFile(filepath.Join(secondPWD, "author2.txt"), []byte("author v2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	release(dir, "second")
	waitFinished(t, e, second.Turn)

	// Apply with no turn named: only the author's changes land in folder, and
	// the apply is recorded under the author's turn and session.
	code, st := applyWS(t, e, token, home.ID, "{}")
	if code != http.StatusAccepted || st.State != "applied" {
		t.Fatalf("apply author workspace: %d %+v", code, st)
	}
	for name, want := range map[string]string{"author.txt": "author v1\n", "author2.txt": "author v2\n"} {
		if b, err := os.ReadFile(filepath.Join(folder, name)); err != nil || string(b) != want {
			t.Errorf("folder/%s = %q (%v), want %q", name, b, err, want)
		}
	}
	for _, unwanted := range []string{"reviewer-wrote.txt", "reviewer.txt", filepath.Join(".cache", "test.json")} {
		if _, err := os.Stat(filepath.Join(folder, unwanted)); err == nil {
			t.Errorf("reviewer file %s was applied to folder", unwanted)
		}
	}
	if st.Turn != second.Turn || st.Session != first.Session {
		t.Fatalf("apply recorded under turn=%s session=%s, want author turn=%s session=%s", st.Turn, st.Session, second.Turn, first.Session)
	}
	ev := awaitOutcome(t, e, home.ID, st.Event)
	if ev.Kind != event.WorkspaceApplied || ev.Turn != second.Turn || ev.Session != first.Session || ev.To == rev.ID {
		t.Fatalf("workspace.applied event = %+v, want author turn %s (not reviewer %s)", ev, second.Turn, rev.ID)
	}
}

// A review of a Copy workspace never widens the workspace's mode and never
// runs inside the author's copy: a Direct reviewer on a Copy workspace gets an
// asked Copy fork.
func TestDirectReviewerOnCopyWorkspaceGetsCopyFork(t *testing.T) {
	t.Parallel()
	e, dir := askEnv(t)
	withAgents(t, e)
	direct := saveAgent(t, e, "POST", "/api/v0/agents", `{"name":"Direct","harness":"claude","access":"subscription","mode":"direct","box":"none"}`)
	copyAg := saveAgent(t, e, "POST", "/api/v0/agents", `{"name":"Copy","harness":"claude","access":"subscription","mode":"copy"}`)

	copyTurn := e.firstTurn(t, t.TempDir(), string(copyAg.ID), "copy-author", true)
	ctok := tokenOf(t, dir, "copy-author")
	copyHome := workspaceOf(t, e, copyTurn.Session)
	revTurn, revSess := callAskAgent(t, e, ctok, reviewCall(1, fmt.Sprintf(`{"agent":%q}`, direct.ID)))
	w := workspaceOf(t, e, revSess)
	if w.ID == copyHome.ID || w.Mode != store.ModeCopy || !w.Asked || w.From == nil || w.From.Workspace != copyHome.ID || w.From.Checkpoint == "" {
		t.Fatalf("Direct reviewer on Copy workspace got %+v, want asked copy fork of %s", w, copyHome.ID)
	}
	if _, mode := jobMode(t, e, revTurn); mode != queue.ModeCopy {
		t.Fatalf("Direct reviewer on Copy workspace ran in mode %q, want copy", mode)
	}

	release(dir, "copy-author")
	waitFinished(t, e, revTurn)
}
