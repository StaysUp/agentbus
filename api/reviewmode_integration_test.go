//go:build integration

package api

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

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
		`case "$p" in "[AgentBus notice: "*|quick) exit 0;; "Review a change"*) p=review; printf reviewed > reviewer-wrote.txt;; "Review the changes"*) p=reviewall;; esac; ` +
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
