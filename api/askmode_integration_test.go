//go:build integration

package api

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/staysup/agentbus/agents"
	"github.com/staysup/agentbus/event"

	"github.com/staysup/agentbus/ids"
	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/settings"
	"github.com/staysup/agentbus/store"
)

// askModeEnv is an ask env with saved agents, ask_agent allowed, and three
// agents: lead (direct), worker (copy) and careful (sandbox).
func askModeEnv(t *testing.T) (e *env, dir string, lead, worker, careful SavedAgent) {
	t.Helper()
	perm := filepath.Join(t.TempDir(), settings.PolicyFile)
	if err := os.WriteFile(perm, []byte("allow = [\"ask_agent\"]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	e, dir = askEnvWith(t, perm)
	withAgents(t, e)
	lead = saveAgent(t, e, "POST", "/api/v0/agents", `{"name":"Lead","harness":"claude","access":"subscription","mode":"direct"}`)
	worker = saveAgent(t, e, "POST", "/api/v0/agents", `{"name":"Worker","harness":"claude","access":"subscription","mode":"copy"}`)
	careful = saveAgent(t, e, "POST", "/api/v0/agents", `{"name":"Careful","harness":"claude","access":"subscription","mode":"sandbox"}`)
	return e, dir, lead, worker, careful
}

func askModeCall(id int, agent ids.AgentID) string {
	return fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":"tools/call","params":{"name":"ask_agent","arguments":{"agent":%q,"prompt":"quick"}}}`, id, agent)
}

func workspaceOf(t *testing.T, e *env, session string) store.Workspace {
	t.Helper()
	id, found, err := e.store.WorkspaceOf(ids.SessionID(session))
	if err != nil || !found {
		t.Fatalf("session %s has no workspace: %v", session, err)
	}
	w, found, err := e.store.Workspace(id)
	if err != nil || !found {
		t.Fatalf("workspace %s: %v %v", id, found, err)
	}
	return w
}

func jobMode(t *testing.T, e *env, turn string) (agent, turnMode string) {
	t.Helper()
	j, err := e.q.JobByTurn(queue.DefaultTeam, turn)
	if err != nil {
		t.Fatal(err)
	}
	return j.Spec.AgentMode, queue.TurnMode(j.Kind, j.Spec)
}

// 0.6.15: a Direct turn asks a Copy agent. Its new session opens in a new
// Copy workspace on the asker's folder, made by the asker (whose token then
// reaches it), not in the asker's workspace, which stays Direct. A retry of
// the same call finds the same session and makes no second workspace. A
// follow-up turn in that session runs where it is, as before.
func TestDirectAskOfACopyAgentGetsACopyWorkspace(t *testing.T) {
	t.Parallel()
	e, dir, lead, worker, _ := askModeEnv(t)
	root := e.firstTurn(t, t.TempDir(), string(lead.ID), "root", false)
	tok := tokenOf(t, dir, "root")
	home := workspaceOf(t, e, root.Session)

	turn, session := callAskAgent(t, e, tok, askModeCall(1, worker.ID))
	w := workspaceOf(t, e, session)
	if w.ID == home.ID || w.Mode != store.ModeCopy || !w.Asked || w.FolderRef != home.FolderRef || w.FolderRef == "" || w.Machine != home.Machine || w.From != nil {
		t.Fatalf("the asked session's workspace %+v, want a new copy workspace on %s (the asker's is %s)", w, home.FolderRef, home.ID)
	}
	if again := workspaceOf(t, e, root.Session); again.Mode != store.ModeDirect {
		t.Fatalf("the asker's workspace became %q", again.Mode)
	}
	if agent, mode := jobMode(t, e, turn); agent != settings.ModeCopy || mode != queue.ModeCopy {
		t.Fatalf("the asked turn: agent mode %q, turn mode %q, want copy in copy", agent, mode)
	}
	if code, out := as(t, e, tok, "GET", "/api/v0/workspaces/"+w.ID, ""); code != http.StatusOK {
		t.Fatalf("the asker cannot reach the workspace made for it: %d %s", code, out)
	}
	if t2, s2 := callAskAgent(t, e, tok, askModeCall(1, worker.ID)); t2 != turn || s2 != session {
		t.Fatalf("a retry made %s in %s, want %s in %s", t2, s2, turn, session)
	}
	n := 0
	evs, err := e.store.EventsOfKind("workspace.created", 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	for _, ev := range evs {
		if ev.Workspace == w.ID {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("workspace %s was made %d times, want once", w.ID, n)
	}
	// A follow-up turn in the existing Copy session runs in its workspace.
	code, out := as(t, e, tok, "POST", "/api/v0/turns", fmt.Sprintf(`{"session":%q,"prompt":"quick"}`, session))
	if code != http.StatusAccepted {
		t.Fatalf("a follow-up turn in the asked session: %d %s", code, out)
	}
	if again := workspaceOf(t, e, session); again.ID != w.ID {
		t.Fatalf("the follow-up moved the session to %s", again.ID)
	}
}

// An ask whose agent's mode is not narrower than the asker's workspace opens
// in the asker's workspace, as before 0.6.15: a Copy turn asking a Copy
// agent shares its copy, and a Copy turn asking a Direct agent too, where
// the Direct agent runs in Copy mode, never wider. A Copy turn asking a
// Sandbox agent gets a new Sandbox workspace.
func TestAskOpensInTheAskersWorkspaceUnlessTheAgentIsNarrower(t *testing.T) {
	t.Parallel()
	e, dir, lead, worker, careful := askModeEnv(t)
	root := e.firstTurn(t, gitRepo(t), string(worker.ID), "root", true)
	tok := tokenOf(t, dir, "root")
	home := workspaceOf(t, e, root.Session)

	turn, session := callAskAgent(t, e, tok, askModeCall(1, worker.ID))
	if w := workspaceOf(t, e, session); w.ID != home.ID {
		t.Fatalf("copy asks copy: workspace %s, want the asker's %s", w.ID, home.ID)
	}
	if agent, mode := jobMode(t, e, turn); agent != settings.ModeCopy || mode != queue.ModeCopy {
		t.Fatalf("copy asks copy: %q in %q", agent, mode)
	}
	turn, session = callAskAgent(t, e, tok, askModeCall(2, lead.ID))
	if w := workspaceOf(t, e, session); w.ID != home.ID {
		t.Fatalf("copy asks direct: workspace %s, want the asker's %s", w.ID, home.ID)
	}
	// Copy asks direct: no refusal; the direct agent runs in the asker's copy
	// with less room than its mode, never more.
	if agent, mode := jobMode(t, e, turn); agent != settings.ModeDirect || mode != queue.ModeCopy {
		t.Fatalf("copy asks direct: %q in %q, want direct agent in a copy turn", agent, mode)
	}
	if w := workspaceOf(t, e, session); w.Asked {
		t.Fatal("copy asks direct: a workspace was made")
	}
	turn, session = callAskAgent(t, e, tok, askModeCall(3, careful.ID))
	// Made from the asker's copy as it is now, so the agent sees its work.
	if w := workspaceOf(t, e, session); w.ID == home.ID || w.Mode != store.ModeSandbox || !w.Asked || w.FolderRef != home.FolderRef ||
		w.From == nil || w.From.Workspace != home.ID || w.From.Checkpoint == "" {
		t.Fatalf("copy asks sandbox: workspace %+v, want an asked sandbox made from %s", w, home.ID)
	}
	if agent, mode := jobMode(t, e, turn); agent != settings.ModeSandbox || mode != queue.ModeSandbox {
		t.Fatalf("copy asks sandbox: %q in %q", agent, mode)
	}
}

// An agent whose mode AgentBus does not know (a row edited by hand) is refused
// before anything is made: no workspace, no session, no turn.
func TestAskOfAnAgentWithAnUnknownModeMakesNothing(t *testing.T) {
	t.Parallel()
	perm := filepath.Join(t.TempDir(), settings.PolicyFile)
	if err := os.WriteFile(perm, []byte("allow = [\"ask_agent\"]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	e, dir := askEnvWith(t, perm)
	db, err := settings.OpenDB(filepath.Join(t.TempDir(), settings.DBFile), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	odd := `{"id":"a_0123456789abcdef","name":"Odd","harness":"claude","access":"subscription","mode":"wide"}`
	lead := `{"id":"a_1123456789abcdef","name":"Lead","harness":"claude","access":"subscription","mode":"direct"}`
	for _, r := range []settings.AgentRow{{ID: "a_0123456789abcdef", Data: []byte(odd)}, {ID: "a_1123456789abcdef", Data: []byte(lead)}} {
		if err := db.SetAgent(r, []string{r.ID}); err != nil {
			t.Fatal(err)
		}
	}
	if e.api.cfg.Agents, err = agents.Open(db, event.Owner{Kind: event.OwnerPerson, ID: ids.OwnerID(e.store.Owner())}, nil); err != nil {
		t.Fatal(err)
	}
	e.firstTurn(t, t.TempDir(), "a_1123456789abcdef", "root", false)
	tok := tokenOf(t, dir, "root")
	before, _ := e.store.EventsOfKind("workspace.created", 0, 100)
	code, out := as(t, e, tok, "POST", "/api/v0/mcp", askModeCall(1, "a_0123456789abcdef"))
	if code != http.StatusOK || !strings.Contains(out, `"isError":true`) || !strings.Contains(out, "not one AgentBus knows") {
		t.Fatalf("an ask of an agent with an unknown mode: %d %s", code, out)
	}
	after, _ := e.store.EventsOfKind("workspace.created", 0, 100)
	sessions, _ := e.store.EventsOfKind("session.created", 0, 100)
	if len(after) != len(before) || len(sessions) != 1 {
		t.Fatalf("the refused ask made %d workspaces and %d sessions", len(after)-len(before), len(sessions)-1)
	}
}

// One idempotency key, sent first with the asker's workspace named and then
// with it left out, is two requests: only the second may get a narrower
// workspace, so it is refused with 409, never handed the first's session
// (CodeRabbit, 2026-12-09). The asker works in a copy, so the first request
// is a valid one: a Copy agent may be named in a Copy workspace (naming a
// wider one is refused, TestSessionMadeWithAgentHeldToItsMode).
func TestANamedWorkspaceAndANarrowedOneAreTwoRequests(t *testing.T) {
	t.Parallel()
	e, dir, lead, worker, _ := askModeEnv(t)
	root := e.firstTurn(t, t.TempDir(), string(lead.ID), "root", true)
	tok := tokenOf(t, dir, "root")
	home := workspaceOf(t, e, root.Session)
	code, out := as(t, e, tok, "POST", "/api/v0/sessions", fmt.Sprintf(`{"workspace":%q,"agent":%q,"idempotency_key":"k1"}`, home.ID, worker.ID))
	if code != http.StatusCreated {
		t.Fatalf("named: %d %s", code, out)
	}
	if code, out = as(t, e, tok, "POST", "/api/v0/sessions", fmt.Sprintf(`{"agent":%q,"idempotency_key":"k1"}`, worker.ID)); code != http.StatusConflict || !strings.Contains(out, "idempotency_key") {
		t.Fatalf("left out, same key: %d %s, want 409 for the key", code, out)
	}
}
