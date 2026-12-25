//go:build integration

package api

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/jobs"
	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/settings"
	"github.com/staysup/agentbus/store"
)

// startAgentEnv is askModeEnv with start_agent allowed: lead (direct),
// worker (copy) and careful (sandbox).
func startAgentEnv(t *testing.T) (e *env, dir string, lead, worker, careful SavedAgent) {
	t.Helper()
	perm := filepath.Join(t.TempDir(), settings.PolicyFile)
	if err := os.WriteFile(perm, []byte("allow = [\"start_agent\"]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	e, dir = askEnvWith(t, perm)
	withAgents(t, e)
	lead = saveAgent(t, e, "POST", "/api/v0/agents", `{"name":"Lead","harness":"claude","access":"subscription","mode":"direct","box":"none"}`)
	worker = saveAgent(t, e, "POST", "/api/v0/agents", `{"name":"Worker","harness":"claude","access":"subscription","mode":"copy"}`)
	careful = saveAgent(t, e, "POST", "/api/v0/agents", `{"name":"Careful","harness":"claude","access":"subscription","mode":"sandbox"}`)
	return e, dir, lead, worker, careful
}

// startAgent calls start_agent with tok and answers its result: the turn,
// session and workspace, or the tool's error text.
func startAgent(t *testing.T, e *env, tok string, id int, args map[string]any) (turn, session, workspace, failed string) {
	t.Helper()
	params, _ := json.Marshal(map[string]any{"name": "start_agent", "arguments": args})
	code, out := as(t, e, tok, "POST", "/api/v0/mcp", fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":"tools/call","params":%s}`, id, params))
	if code != 200 {
		t.Fatalf("mcp start_agent: %d %s", code, out)
	}
	var env struct {
		Result struct {
			Content []struct {
				Text string `json:"text"`
			} `json:"content"`
			IsError bool `json:"isError"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(out), &env); err != nil || len(env.Result.Content) == 0 {
		t.Fatalf("mcp reply %s: %v", out, err)
	}
	if env.Result.IsError {
		return "", "", "", env.Result.Content[0].Text
	}
	var r struct{ Turn, Session, Workspace string }
	if err := json.Unmarshal([]byte(env.Result.Content[0].Text), &r); err != nil {
		t.Fatalf("start_agent output %q: %v", env.Result.Content[0].Text, err)
	}
	return r.Turn, r.Session, r.Workspace, ""
}

// workspacesMade counts the workspace.created events of the record.
func workspacesMade(t *testing.T, e *env) int {
	t.Helper()
	evs, err := e.store.EventsOfKind("workspace.created", 0, 1000)
	if err != nil {
		t.Fatal(err)
	}
	return len(evs)
}

// A Direct turn starts a Direct agent with start_agent. The agent gets a new
// workspace of the same folder, its own, so its turn runs while the asker's
// is still running (no shared lane), and the asker hears back exactly once.
func TestStartAgentFromADirectTurnReportsOnce(t *testing.T) {
	t.Parallel()
	e, dir, lead, _, _ := startAgentEnv(t)
	root := e.firstTurn(t, t.TempDir(), string(lead.ID), "root", false)
	tok := tokenOf(t, dir, "root")
	home := workspaceOf(t, e, root.Session)

	turn, session, ws, failed := startAgent(t, e, tok, 1, map[string]any{"agent": string(lead.ID), "prompt": "quick"})
	if failed != "" {
		t.Fatalf("start_agent: %s", failed)
	}
	w := workspaceOf(t, e, session)
	if w.ID != ws || w.ID == home.ID || w.Mode != store.ModeDirect || w.FolderRef != home.FolderRef || w.FolderRef == "" || w.From != nil || w.Asked {
		t.Fatalf("the started agent's workspace %+v, want a new direct workspace of %s beside %s", w, home.FolderRef, home.ID)
	}
	if again, s2, _, _ := startAgent(t, e, tok, 1, map[string]any{"agent": string(lead.ID), "prompt": "quick"}); again != turn || s2 != session {
		t.Fatalf("a retry made %s in %s, want %s in %s", again, s2, turn, session)
	}
	// Its turn runs before the asker's ends: it holds no place in the
	// asker's lane.
	if started := waitAskedTurn(t, e, session); started.Origin == nil || started.Origin.Kind != event.OriginAsked || started.Origin.Turn != root.Turn {
		t.Fatalf("the started turn's origin %+v, want asked by %s", started.Origin, root.Turn)
	}
	release(dir, "root")
	got := deliverUntil(t, e, root.Session, 1)
	// The sweep once more: a second delivery would show now.
	if _, _, err := jobs.RecordTurnEnds(e.q, e.store, nil, time.Now().Add(time.Hour), 200); err != nil {
		t.Fatal(err)
	}
	if _, err := e.q.FireWatchOns(queue.DefaultTeam, recordReader(e.store), nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	if again := deliverUntil(t, e, root.Session, 1); len(got) != 1 || len(again) != 1 || got[0].Origin.Session != session {
		t.Fatalf("the asker heard %d then %d results (%+v), want one from %s", len(got), len(again), got, session)
	}
}

// A Copy turn starts a Direct agent: the new workspace is a copy (the
// agent's mode narrowed to the asker's), of the person's folder its own copy
// came from, never a fork of its copy.
func TestStartAgentFromACopyTurnStartsACopy(t *testing.T) {
	t.Parallel()
	e, dir, lead, worker, _ := startAgentEnv(t)
	root := e.firstTurn(t, gitRepo(t), string(worker.ID), "root", true)
	tok := tokenOf(t, dir, "root")
	home := workspaceOf(t, e, root.Session)

	turn, session, _, failed := startAgent(t, e, tok, 1, map[string]any{"agent": string(lead.ID), "prompt": "quick"})
	if failed != "" {
		t.Fatalf("start_agent: %s", failed)
	}
	w := workspaceOf(t, e, session)
	if w.ID == home.ID || w.Mode != store.ModeCopy || w.FolderRef != home.FolderRef || w.From != nil || w.Machine != home.Machine {
		t.Fatalf("the started agent's workspace %+v, want a new copy of %s", w, home.FolderRef)
	}
	if agent, mode := jobMode(t, e, turn); agent != settings.ModeDirect || mode != queue.ModeCopy {
		t.Fatalf("the started turn: agent mode %q in %q, want a direct agent in a copy", agent, mode)
	}
	// The person changes the agent's mode; a retry of the same call still
	// gets the same turn, session and workspace, not a 409.
	saveAgent(t, e, "PUT", "/api/v0/agents/"+string(lead.ID), `{"name":"Lead","harness":"claude","access":"subscription","mode":"sandbox"}`)
	again, s2, w2, failed := startAgent(t, e, tok, 1, map[string]any{"agent": string(lead.ID), "prompt": "quick"})
	if failed != "" || again != turn || s2 != session || w2 != w.ID {
		t.Fatalf("a retry after the agent's mode changed: %q, turn %s in %s (%s), want %s in %s (%s)", failed, again, s2, w2, turn, session, w.ID)
	}
	// The same with a mode named: copy was within the agent's direct when
	// first asked, and is not within its sandbox now. The retry still gets
	// what the call made.
	saveAgent(t, e, "PUT", "/api/v0/agents/"+string(lead.ID), `{"name":"Lead","harness":"claude","access":"subscription","mode":"direct","box":"none"}`)
	named := map[string]any{"agent": string(lead.ID), "prompt": "named", "mode": "copy"}
	turn3, s3, w3, failed := startAgent(t, e, tok, 2, named)
	if failed != "" {
		t.Fatalf("start_agent with mode copy: %s", failed)
	}
	saveAgent(t, e, "PUT", "/api/v0/agents/"+string(lead.ID), `{"name":"Lead","harness":"claude","access":"subscription","mode":"sandbox"}`)
	again, s2, w2, failed = startAgent(t, e, tok, 2, named)
	if failed != "" || again != turn3 || s2 != s3 || w2 != w3 {
		t.Fatalf("a retry with mode copy after the agent became sandbox: %q, turn %s in %s (%s), want %s in %s (%s)", failed, again, s2, w2, turn3, s3, w3)
	}
}

// A Copy turn that asks for a Direct workspace is refused, saying why, and
// nothing is made: no workspace, no session, no turn. A mode wider than the
// agent's own is refused the same way.
func TestStartAgentRefusesAModeWiderThanTheAsker(t *testing.T) {
	t.Parallel()
	e, dir, lead, worker, careful := startAgentEnv(t)
	root := e.firstTurn(t, gitRepo(t), string(worker.ID), "root", true)
	tok := tokenOf(t, dir, "root")
	before := workspacesMade(t, e)

	_, _, _, failed := startAgent(t, e, tok, 1, map[string]any{"agent": string(lead.ID), "prompt": "quick", "mode": "direct"})
	if !strings.Contains(failed, "403") || !strings.Contains(failed, agentDirectRefused) {
		t.Fatalf("a Copy turn asking for Direct: %q, want the 403 refusal", failed)
	}
	_, _, _, failed = startAgent(t, e, tok, 2, map[string]any{"agent": string(careful.ID), "prompt": "quick", "mode": "copy"})
	if !strings.Contains(failed, "409") || !strings.Contains(failed, "more room than its own mode") {
		t.Fatalf("a mode wider than the agent's: %q, want 409", failed)
	}
	if after := workspacesMade(t, e); after != before {
		t.Fatalf("a refused start_agent made %d workspaces", after-before)
	}
	list, err := e.store.Turns(store.TurnQuery{Limit: 100})
	if err != nil {
		t.Fatal(err)
	}
	for _, tn := range list.Turns {
		if tn.Session != root.Session {
			t.Fatalf("a refused start_agent left turn %s in session %s", tn.ID, tn.Session)
		}
	}
}

// A key that a folder check holds, made by a folder.check machine action, made no
// workspace. A workspace asked under it, with a mode wider than its agent's,
// is refused as a request of other fields, and nothing is made.
func TestAFolderCheckKeyDoesNotSkipTheModeCheck(t *testing.T) {
	t.Parallel()
	e, _, lead, _, careful := startAgentEnv(t)
	root := e.firstTurn(t, t.TempDir(), string(lead.ID), "root", false)
	home := workspaceOf(t, e, root.Session)
	resp, raw := do(t, e.req(t, "POST", "/api/v0/machine-actions", strings.NewReader(fmt.Sprintf(`{"kind":"folder.check","input":{"folder":%q},"idempotency_key":"k1"}`, t.TempDir()))))
	if resp.StatusCode/100 != 2 {
		t.Fatalf("register a folder: %d %s", resp.StatusCode, raw)
	}
	before := workspacesMade(t, e)
	body := fmt.Sprintf(`{"folder_ref":%q,"machine":%q,"agent":%q,"mode":"copy","idempotency_key":"k1"}`, home.FolderRef, home.Machine, careful.ID)
	resp, raw = do(t, e.req(t, "POST", "/api/v0/workspaces", strings.NewReader(body)))
	if resp.StatusCode != 409 || !strings.Contains(raw, workspaceConflict) {
		t.Fatalf("a wider mode under a folder check's key: %d %s, want 409", resp.StatusCode, raw)
	}
	if after := workspacesMade(t, e); after != before {
		t.Fatalf("a refused workspace made %d workspaces", after-before)
	}
}
