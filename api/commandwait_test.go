package api

import (
	"strings"
	"testing"
	"time"

	"github.com/staysup/agentbus/ids"
	"github.com/staysup/agentbus/queue"
)

// A command waits for another command on the same files even when the
// machine has a place. A command elsewhere waits only once both places fill.
func TestHandedOverCommandWaits(t *testing.T) {
	t.Parallel()
	now := time.Now()
	e := newJobsEnvAt(t, func() time.Time { return now })
	e.api.cfg.Now = e.q.Now
	const team, machine = queue.DefaultTeam, "con_0123456789abcdef"
	r := machineWith(t, e.q, "private", machine, "linux")
	two := 2
	if _, err := e.q.SetTurnsAtOnce(team, machine, &two); err != nil {
		t.Fatal(err)
	}
	command := func(ws ids.WorkspaceID, links queue.Links) queue.Job {
		t.Helper()
		j, _, err := e.q.CreateTurnLinked(team, "", queue.Spec{Harness: "shell", Prompt: "private command",
			Machine: machine, Workspace: ws, Session: ids.SessionID(queue.NewID("s_"))}, links, nil)
		if err != nil {
			t.Fatal(err)
		}
		return j
	}
	take := func(j queue.Job) queue.Attempt {
		t.Helper()
		got, a, ok, err := e.q.Take(r.ID, time.Minute, queue.LaneDelegated)
		if err != nil || !ok || got.ID != j.ID {
			t.Fatalf("take: got %s, want %s, err %v", got.ID, j.ID, err)
		}
		return a
	}
	check := func(j queue.Job, ahead int, reason, why string) {
		t.Helper()
		var one OneTurn
		if code := getJSON(t, e, "/api/v0/turns/"+j.Turn, &one); code != 200 || one.Turn.Ahead != ahead {
			t.Fatalf("%s: HTTP %d, ahead %d, want %d", j.Turn, code, one.Turn.Ahead, ahead)
		}
		if got, words := waitsOf(t, e, token, j.Turn); got != reason || words != why {
			t.Errorf("%s: got %q %q, want %q %q", j.Turn, got, words, reason, why)
		}
	}
	const same = "Another command in this workspace must finish first."
	const full = "All delegated places on this machine are busy."
	parent, _, err := e.q.Create(team, queue.KindTurn, "", queue.Spec{Harness: "claude", AgentID: "claude",
		Workspace: "ws_parent", Session: "parent", Prompt: "ask"}, queue.Links{})
	if err != nil {
		t.Fatal(err)
	}
	asked := queue.Links{Chain: &queue.Chain{By: parent.Turn, BySession: parent.Session, Root: parent.Session, Depth: 1}}
	first := command("ws_a", asked)
	next := command("ws_a", asked)
	check(next, 1, "workspace_command", same)
	// A machine going away takes precedence over a command in the lane, but
	// the lane is unchanged and a key without listRunners reads no machine name.
	plain := keyWith(t, e, token, "plain", `"policy":{"forbid":[{"action":"listRunners"}]}`).Key
	onJobs(t, e, `UPDATE runners SET created = ?1 - 1, seen = ?1`, now.Add(-time.Hour).UnixNano())
	for tok, prefix := range map[string]string{token: "private was connected", plain: "The machine that must run this was connected"} {
		if reason, why := waitsOf(t, e, tok, next.Turn); reason != "machine_offline" || !strings.HasPrefix(why, prefix) {
			t.Errorf("offline command: %q %q, want machine_offline %q", reason, why, prefix)
		}
	}
	onJobs(t, e, `UPDATE runners SET seen = ?1`, now.UnixNano())
	check(next, 1, "workspace_command", same)
	a := take(first)
	b := command("ws_b", asked)
	check(b, 0, "", "")
	busy := take(b)
	check(b, 0, "", "") // taken, not waiting for itself
	c := command("ws_c", asked)
	check(next, 1, "workspace_command", same)
	check(c, 0, "delegated_capacity", full)
	check(command("ws_d", queue.Links{}), 0, "", "") // the person's own command
	check(command("ws_parent", asked), 1, "", "")    // the asking turn, not a command
	onJobs(t, e, `UPDATE runners SET caps = json_set(caps, '$.finishing', json(?))`, `{"turns":2}`)
	check(next, 1, "runner_finishing", runnerFinishingWhy(r.Name, 2))
	check(c, 0, "runner_finishing", runnerFinishingWhy(r.Name, 2))
	onJobs(t, e, `UPDATE runners SET caps = json_remove(caps, '$.finishing')`)
	if _, err := e.q.End(r.ID, busy.ID, busy.Number, queue.Finish{Status: queue.Finished}); err != nil {
		t.Fatal(err)
	}
	check(c, 0, "", "")
	if _, err := e.q.End(r.ID, a.ID, a.Number, queue.Finish{Status: queue.Finished}); err != nil {
		t.Fatal(err)
	}
	check(next, 0, "", "")
	cancel := command("ws_a", asked)
	check(cancel, 1, "workspace_command", same)
	if _, err := e.q.Cancel(team, cancel.ID); err != nil {
		t.Fatal(err)
	}
	check(cancel, 0, "", "")
}
