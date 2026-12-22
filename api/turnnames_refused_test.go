package api

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/run"
	"github.com/staysup/agentbus/settings"
)

// left is what a one-call first turn may have written: sessions,
// workspaces and ons.
type left struct{ sessions, workspaces, ons int }

func leftNow(t *testing.T, e *env) left {
	t.Helper()
	ons, err := e.q.ListOns(queue.DefaultTeam)
	if err != nil {
		t.Fatal(err)
	}
	return left{countKindAPI(t, e, event.SessionCreated), countKindAPI(t, e, event.WorkspaceCreated), len(ons)}
}

// leftNothing fails when anything was written since before, or when key
// was used: by the queue (a job) or by the record (the session's turn/key).
func leftNothing(t *testing.T, e *env, name string, before left, key string) {
	t.Helper()
	leftNothingAs(t, e, name, before, queue.Asked{Key: key})
}

// leftNothingAs is leftNothing for a key in its caller's scope.
func leftNothingAs(t *testing.T, e *env, name string, before left, k queue.Asked) {
	t.Helper()
	key := k.Key
	if now := leftNow(t, e); now != before {
		t.Errorf("%s: a refused first turn left %d sessions, %d workspaces and %d ons", name,
			now.sessions-before.sessions, now.workspaces-before.workspaces, now.ons-before.ons)
	}
	if used, err := e.q.HasAskedKey(queue.DefaultTeam, k); err != nil || used {
		t.Errorf("%s: the queue holds a job of key %s (%v)", name, key, err)
	}
	if _, _, found, err := e.store.CreatedByKey(event.SessionCreated, "$.session", "turn/"+k.Scoped()); err != nil || found {
		t.Errorf("%s: the record holds a session of key %s (%v)", name, key, err)
	}
}

// turnTokens is a jobs env with saved agents, a folder held with a Copy
// turn's token in a copy of it, and the Copier agent.
func turnTokens(t *testing.T) (e *env, held, copySess string) {
	t.Helper()
	e = newJobsEnv(t)
	withAgents(t, e)
	grants := map[string]run.Grant{}
	e.api.cfg.RunnerTokens = fakeTurns(e.store, grants)
	saveAgent(t, e, "POST", "/api/v0/agents", `{"name":"Copier","harness":"claude","access":"subscription","mode":"copy"}`)
	saveAgent(t, e, "POST", "/api/v0/agents", `{"name":"Other","harness":"claude","access":"subscription","mode":"copy"}`)
	held, m := e.folderRef(t, namedDir(t, "held"))
	copySess = e.makeSession(t, e.makeWorkspace(t, held, m, true))
	grants["tok_copy"] = run.Grant{Session: copySess, Turn: "t_copy", Root: copySess}
	return e, held, copySess
}

// tokenKey is key as tok_copy sends it, in its session's scope (turnScope).
func tokenKey(copySess, key string) queue.Asked {
	return queue.Asked{Key: key, Scope: "session/" + copySess}
}

// A turn token's first turn past its tree's cost cap is refused (403) by the
// job write, and leaves nothing: no workspace, session or on (the opener's),
// and its key unused, so the same key with other fields makes its turn once
// the cap allows.
func TestOneCallFirstTurnCostCapLeavesNothing(t *testing.T) {
	t.Parallel()
	e, _, cs := turnTokens(t)
	e.api.cfg.Settings = settings.NewFiles(t.TempDir())
	if code, raw := patchRules(t, e, `{"limits":{"max_cost_usd_per_tree":1}}`); code != http.StatusOK {
		t.Fatalf("set the cap: %d %s", code, raw)
	}
	var cost atomic.Int64
	cost.Store(1_000_000)
	e.q.ReadCostWith(func([]string) (float64, error) { return float64(cost.Load()), nil })
	before := leftNow(t, e)
	code, raw := callAs(t, e, "tok_copy", "POST", "/api/v0/turns", `{"agent":"Copier","folder":"held","prompt":"hi","idempotency_key":"k-cost"}`)
	if code != http.StatusForbidden || !strings.Contains(raw, "Cost per request tree") {
		t.Fatalf("past the cap: %d %s", code, raw)
	}
	leftNothingAs(t, e, "cost cap", before, tokenKey(cs, "k-cost"))
	cost.Store(0)
	code, raw = callAs(t, e, "tok_copy", "POST", "/api/v0/turns", `{"agent":"Other","folder":"held","prompt":"other","idempotency_key":"k-cost"}`)
	var st Started
	if code != http.StatusAccepted || decodeInto(raw, &st) != nil || st.Existing {
		t.Fatalf("the key again, with other fields: %d %s, want a new turn", code, raw)
	}
	if now := leftNow(t, e); now.sessions != before.sessions+1 || now.ons != before.ons+1 {
		t.Fatalf("the turn made: %+v from %+v, want one session and its opener's on", now, before)
	}
}

// A turn token's shell line refused by its own checks (403) leaves nothing.
func TestOneCallFirstTurnShellRefusalLeavesNothing(t *testing.T) {
	t.Parallel()
	e, _, cs := turnTokens(t)
	before := leftNow(t, e)
	code, raw := callAs(t, e, "tok_copy", "POST", "/api/v0/turns", `{"agent":"shell","folder":"held","prompt":"echo hi","idempotency_key":"k-shell"}`)
	if code != http.StatusForbidden {
		t.Fatalf("a shell line the turn may not send: %d %s", code, raw)
	}
	leftNothingAs(t, e, "shell", before, tokenKey(cs, "k-shell"))
	code, raw = callAs(t, e, "tok_copy", "POST", "/api/v0/turns", `{"agent":"Copier","folder":"held","prompt":"hi","idempotency_key":"k-shell"}`)
	if code != http.StatusAccepted {
		t.Fatalf("the key again, with other fields: %d %s", code, raw)
	}
}

// A key revoked once the request is past the door is refused (401) by the
// job write and leaves nothing; the key is free for a request of other
// fields.
func TestOneCallFirstTurnRevokedKeyLeavesNothing(t *testing.T) {
	t.Parallel()
	e := newJobsEnv(t)
	withAgents(t, e)
	saveAgent(t, e, "POST", "/api/v0/agents", `{"name":"Copier","harness":"claude","access":"subscription","mode":"copy"}`)
	saveAgent(t, e, "POST", "/api/v0/agents", `{"name":"Other","harness":"claude","access":"subscription","mode":"copy"}`)
	e.folderRef(t, namedDir(t, "solo"))
	gone := makeKeyAs(t, e, token, "gone")
	before := leftNow(t, e)
	rec := serveHooked(t, e, gone.Key, "POST", "/api/v0/turns", `{"agent":"Copier","folder":"solo","prompt":"hi","idempotency_key":"k-gone"}`, nil, func() {
		if code, raw := with(t, e, token, "DELETE", "/api/v0/keys/"+gone.ID, ""); code != http.StatusNoContent {
			t.Fatalf("revoke: %d %s", code, raw)
		}
	})
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("revoked at the handler: %d %s", rec.Code, rec.Body.String())
	}
	leftNothing(t, e, "revoked key", before, "k-gone")
	if code, _, raw := postTurnBody(t, e, `{"agent":"Other","folder":"solo","prompt":"other","idempotency_key":"k-gone"}`); code != http.StatusAccepted {
		t.Fatalf("the key again, with other fields: %d %s", code, raw)
	}
}

// A key that already started another turn is 409 and leaves nothing: the
// key still answers for its own turn.
func TestOneCallFirstTurnKeyUsedLeavesNothing(t *testing.T) {
	t.Parallel()
	e := newJobsEnv(t)
	withAgents(t, e)
	ag := saveAgent(t, e, "POST", "/api/v0/agents", `{"name":"Copier","harness":"claude","access":"subscription","mode":"copy"}`)
	ref, m := e.folderRef(t, namedDir(t, "solo"))
	s := e.makeSession(t, e.makeWorkspace(t, ref, m, true))
	first := fmt.Sprintf(`{"session":%q,"agent":%q,"prompt":"a","idempotency_key":"k-used"}`, s, ag.ID)
	code, own, raw := postTurnBody(t, e, first)
	if code != http.StatusAccepted {
		t.Fatalf("the key's own turn: %d %s", code, raw)
	}
	before := leftNow(t, e)
	code, _, raw = postTurnBody(t, e, `{"agent":"Copier","folder":"solo","prompt":"a","idempotency_key":"k-used"}`)
	if code != http.StatusConflict || !strings.Contains(raw, "idempotency_key already started a turn") {
		t.Fatalf("a key that started another turn: %d %s", code, raw)
	}
	if now := leftNow(t, e); now != before {
		t.Errorf("the refused first turn left %+v from %+v", now, before)
	}
	if _, _, found, err := e.store.CreatedByKey(event.SessionCreated, "$.session", "turn/k-used"); err != nil || found {
		t.Errorf("the record holds a session of the key (%v)", err)
	}
	if code, again, raw := postTurnBody(t, e, first); code != http.StatusAccepted || again.Turn != own.Turn || !again.Existing {
		t.Fatalf("the key's own request again: %d %s, want its turn %s", code, raw, own.Turn)
	}
}

// A full queue (429) leaves nothing, and the key unused.
func TestOneCallFirstTurnFullQueueLeavesNothing(t *testing.T) {
	t.Parallel()
	e := newJobsEnv(t)
	withAgents(t, e)
	saveAgent(t, e, "POST", "/api/v0/agents", `{"name":"Copier","harness":"claude","access":"subscription","mode":"copy"}`)
	e.folderRef(t, namedDir(t, "solo"))
	for i := 0; ; i++ {
		_, _, err := e.q.Create(queue.DefaultTeam, queue.KindTurn, "", queue.Spec{Harness: "claude", Folder: "/x", Prompt: "fill"}, queue.Links{})
		if err != nil {
			if err != queue.ErrFull || i > queue.MaxQueued {
				t.Fatalf("filling the queue: %v after %d", err, i)
			}
			break
		}
	}
	before := leftNow(t, e)
	code, _, raw := postTurnBody(t, e, `{"agent":"Copier","folder":"solo","prompt":"hi","idempotency_key":"k-full"}`)
	if code != http.StatusTooManyRequests {
		t.Fatalf("a full queue: %d %s", code, raw)
	}
	leftNothing(t, e, "full queue", before, "k-full")
}

// A machine removed: its folders are no longer listed, so a first turn on
// one is not found (400) before anything is planned, and leaves nothing.
// The queue's own refusal of a removed machine's copy (409) is held by
// queue.TestCreateOpeningTurnWritesOnlyWhenMade.
func TestOneCallFirstTurnRemovedMachineLeavesNothing(t *testing.T) {
	t.Parallel()
	var at atomic.Int64
	at.Store(time.Now().UnixNano())
	e := newJobsEnvAt(t, func() time.Time { return time.Unix(0, at.Load()) })
	withAgents(t, e)
	saveAgent(t, e, "POST", "/api/v0/agents", `{"name":"Copier","harness":"claude","access":"subscription","mode":"copy"}`)
	otherMachine(t, e, "attic", "con_00000000000000a7", queue.FolderInfo{Ref: "fld_00000000000000a7", Name: "away"})
	at.Add(int64(2 * queue.RunnerFresh)) // it went offline, so it may be removed
	if err := e.q.RemoveRunner(queue.DefaultTeam, "con_00000000000000a7"); err != nil {
		t.Fatal(err)
	}
	before := leftNow(t, e)
	code, _, raw := postTurnBody(t, e, `{"agent":"Copier","folder":"away","prompt":"hi","idempotency_key":"k-away"}`)
	if code != http.StatusBadRequest || !strings.Contains(raw, `no folder named \"away\"`) {
		t.Fatalf("a removed machine's folder: %d %s", code, raw)
	}
	leftNothing(t, e, "removed machine", before, "k-away")
}

// The one thing a first turn can leave is a fault's: the record took the
// session and the job's write then failed (a store or disk error, 500). Such
// a session is harmless: it has no turn, nothing is queued, and no on
// watches it. The same request sent again with its key makes its turn in
// that same session, and nothing twice.
func TestOneCallFirstTurnFaultLeavesAHarmlessSession(t *testing.T) {
	t.Parallel()
	e, _, cs := turnTokens(t)
	var fail atomic.Bool
	fail.Store(true)
	e.api.afterRecord = func() error {
		if fail.Load() {
			return errors.New("the job's commit failed")
		}
		return nil
	}
	const body = `{"agent":"Copier","folder":"held","prompt":"hi","idempotency_key":"k-fault"}`
	before := leftNow(t, e)
	code, raw := callAs(t, e, "tok_copy", "POST", "/api/v0/turns", body)
	if code != http.StatusInternalServerError {
		t.Fatalf("a failed job write: %d %s, want 500", code, raw)
	}
	session, _, found, err := e.store.CreatedByKey(event.SessionCreated, "$.session", "turn/"+tokenKey(cs, "k-fault").Scoped())
	if err != nil || !found {
		t.Fatalf("the fault's session is not in the record (%v): the test needs it there", err)
	}
	if used, err := e.q.HasAskedKey(queue.DefaultTeam, tokenKey(cs, "k-fault")); err != nil || used {
		t.Fatalf("a job of the key was kept (%v)", err)
	}
	if work, err := e.q.SessionHasWork(queue.DefaultTeam, session); err != nil || work {
		t.Fatalf("the fault's session has work queued (%v)", err)
	}
	if now := leftNow(t, e); now.ons != before.ons {
		t.Fatalf("the fault left %d ons", now.ons-before.ons)
	}
	if turns, err := e.api.sessionHasTurns(session); err != nil || turns {
		t.Fatalf("the fault's session has turns (%v)", err)
	}

	fail.Store(false)
	code, raw = callAs(t, e, "tok_copy", "POST", "/api/v0/turns", body)
	var st Started
	if code != http.StatusAccepted || decodeInto(raw, &st) != nil || st.Session != session || st.Existing {
		t.Fatalf("the request again: %d %s, want its turn in session %s", code, raw, session)
	}
	if now := leftNow(t, e); now.sessions != before.sessions+1 || now.workspaces != before.workspaces+1 || now.ons != before.ons+1 {
		t.Fatalf("after the retry: %+v from %+v, want one session, one workspace and one on", now, before)
	}
}

// A keyed first turn sent again after its agent's mode changed gets its turn
// back, and nothing is written: the key's lookup comes before the mode check
// (Codex review of option A, P2).
func TestOneCallFirstTurnRetryAfterModeChangeGetsItsTurn(t *testing.T) {
	t.Parallel()
	e := newJobsEnv(t)
	withAgents(t, e)
	ag := saveAgent(t, e, "POST", "/api/v0/agents", `{"name":"Copier","harness":"claude","access":"subscription","mode":"copy"}`)
	e.folderRef(t, namedDir(t, "solo"))
	const body = `{"agent":"Copier","folder":"solo","prompt":"hi","idempotency_key":"k-mode"}`
	code, first, raw := postTurnBody(t, e, body)
	if code != http.StatusAccepted {
		t.Fatalf("the first turn: %d %s", code, raw)
	}
	saveAgent(t, e, "PUT", "/api/v0/agents/"+string(ag.ID), `{"name":"Copier","harness":"claude","access":"subscription","mode":"sandbox"}`)
	before := leftNow(t, e)
	code, again, raw := postTurnBody(t, e, body)
	if code != http.StatusAccepted || again.Turn != first.Turn || again.Session != first.Session || !again.Existing {
		t.Fatalf("the same request after the mode changed: %d %s, want turn %s again", code, raw, first.Turn)
	}
	if now := leftNow(t, e); now != before {
		t.Fatalf("the retry wrote %+v from %+v", now, before)
	}
}

// retryGetsItsTurn sends body, lets change happen, and sends body again: the
// retry must answer the first turn, existing, writing nothing.
func retryGetsItsTurn(t *testing.T, e *env, name, body string, change func()) {
	t.Helper()
	code, first, raw := postTurnBody(t, e, body)
	if code != http.StatusAccepted {
		t.Fatalf("%s: the first turn: %d %s", name, code, raw)
	}
	change()
	before := leftNow(t, e)
	code, again, raw := postTurnBody(t, e, body)
	if code != http.StatusAccepted || again.Turn != first.Turn || again.Session != first.Session || !again.Existing {
		t.Fatalf("%s: the same request again: %d %s, want turn %s again", name, code, raw, first.Turn)
	}
	if now := leftNow(t, e); now != before {
		t.Fatalf("%s: the retry wrote %+v from %+v", name, now, before)
	}
}

// A keyed first turn sent again once its folder is no longer listed (its
// machine was removed) gets its turn back: the key is looked up before the
// folder is.
func TestOneCallFirstTurnRetryAfterFolderRemovedGetsItsTurn(t *testing.T) {
	t.Parallel()
	var at atomic.Int64
	at.Store(time.Now().UnixNano())
	e := newJobsEnvAt(t, func() time.Time { return time.Unix(0, at.Load()) })
	withAgents(t, e)
	saveAgent(t, e, "POST", "/api/v0/agents", `{"name":"Copier","harness":"claude","access":"subscription","mode":"copy"}`)
	otherMachine(t, e, "attic", "con_00000000000000a7", queue.FolderInfo{Ref: "fld_00000000000000a7", Name: "away"})
	retryGetsItsTurn(t, e, "folder removed", `{"agent":"Copier","folder":"away","prompt":"hi","idempotency_key":"k-away"}`, func() {
		at.Add(int64(2 * queue.RunnerFresh))
		if err := e.q.RemoveRunner(queue.DefaultTeam, "con_00000000000000a7"); err != nil {
			t.Fatal(err)
		}
		if code, _, raw := postTurnBody(t, e, `{"agent":"Copier","folder":"away","prompt":"hi","idempotency_key":"k-away-new"}`); code != http.StatusBadRequest {
			t.Fatalf("a new turn on the removed folder: %d %s, want 400", code, raw)
		}
	})
}

// A keyed first turn sent again once its agent was deleted gets its turn
// back: the key is looked up before the agent is. A request of other fields
// with that key is still 409.
func TestOneCallFirstTurnRetryAfterAgentDeletedGetsItsTurn(t *testing.T) {
	t.Parallel()
	e := newJobsEnv(t)
	withAgents(t, e)
	ag := saveAgent(t, e, "POST", "/api/v0/agents", `{"name":"Copier","harness":"claude","access":"subscription","mode":"copy"}`)
	e.folderRef(t, namedDir(t, "solo"))
	retryGetsItsTurn(t, e, "agent deleted", `{"agent":"Copier","folder":"solo","prompt":"hi","idempotency_key":"k-gone-agent"}`, func() {
		if code, raw := callAs(t, e, token, "DELETE", "/api/v0/agents/"+string(ag.ID), ""); code != http.StatusNoContent && code != http.StatusOK {
			t.Fatalf("delete the agent: %d %s", code, raw)
		}
	})
	if code, _, raw := postTurnBody(t, e, `{"agent":"Copier","folder":"solo","prompt":"other","idempotency_key":"k-gone-agent"}`); code != http.StatusConflict {
		t.Fatalf("the key with another prompt: %d %s, want 409", code, raw)
	}
}
