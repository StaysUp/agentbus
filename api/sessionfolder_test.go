package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/ids"
	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/store"
)

// folderSession posts a session made from a folder and answers its reply.
func folderSession(t *testing.T, e *env, body string) (int, CreateSessionResponse, string) {
	t.Helper()
	resp, raw := do(t, e.req(t, "POST", "/api/v0/sessions", strings.NewReader(body)))
	var sc CreateSessionResponse
	_ = json.Unmarshal([]byte(raw), &sc)
	return resp.StatusCode, sc, raw
}

// workspaceOf reads a workspace from the record.
func workspaceRecord(t *testing.T, e *env, id string) store.Workspace {
	t.Helper()
	ws, found, err := e.store.Workspace(ids.WorkspaceID(id))
	if err != nil || !found {
		t.Fatalf("workspace %s: found %v, %v", id, found, err)
	}
	return ws
}

// A person who starts a session picks the agent and the folder only:
// AgentBus picks the workspace from the agent's mode.
func TestSessionFromFolderTakesAgentsMode(t *testing.T) {
	t.Parallel()
	e := newJobsEnv(t)
	withAgents(t, e)
	copier := saveAgent(t, e, "POST", "/api/v0/agents", `{"name":"Copier","harness":"claude","access":"subscription","mode":"copy"}`)
	boxed := saveAgent(t, e, "POST", "/api/v0/agents", `{"name":"Boxed","harness":"claude","access":"subscription","mode":"sandbox"}`)
	direct := saveAgent(t, e, "POST", "/api/v0/agents", `{"name":"Direct","harness":"claude","access":"subscription","mode":"direct","box":"none"}`)
	ref, machine := e.folderRef(t, t.TempDir())
	of := func(agent ids.AgentID) string {
		return fmt.Sprintf(`{"agent":%q,"folder_ref":%q,"machine":%q}`, agent, ref, machine)
	}

	t.Run("a copy agent gets a new copy", func(t *testing.T) {
		code, sc, raw := folderSession(t, e, of(copier.ID))
		if code != http.StatusCreated {
			t.Fatalf("%d %s", code, raw)
		}
		ws := workspaceRecord(t, e, sc.Workspace)
		if ws.Mode != store.ModeCopy || !ws.Sandbox || ws.FolderRef != ref || ws.Machine != machine || ws.Asked {
			t.Fatalf("workspace %+v, want a new copy of %s on %s", ws, ref, machine)
		}
	})

	t.Run("a sandbox agent gets a Sandbox copy", func(t *testing.T) {
		code, sc, raw := folderSession(t, e, of(boxed.ID))
		if code != http.StatusCreated {
			t.Fatalf("%d %s", code, raw)
		}
		ws := workspaceRecord(t, e, sc.Workspace)
		if ws.Mode != store.ModeSandbox || !ws.Sandbox || ws.FolderRef != ref {
			t.Fatalf("workspace %+v, want a Sandbox copy of %s", ws, ref)
		}
	})

	t.Run("two copy sessions on one folder get two copies", func(t *testing.T) {
		_, one, raw1 := folderSession(t, e, of(copier.ID))
		_, two, raw2 := folderSession(t, e, of(copier.ID))
		if one.Workspace == "" || two.Workspace == "" || one.Workspace == two.Workspace {
			t.Fatalf("two copy sessions: %s and %s, want two workspaces", raw1, raw2)
		}
		if one.Session == two.Session {
			t.Fatalf("two copy sessions share a session: %s", one.Session)
		}
	})

	t.Run("a direct agent gets the folder's workspace", func(t *testing.T) {
		// None yet: one is made, of the folder as it is.
		code, first, raw := folderSession(t, e, of(direct.ID))
		if code != http.StatusCreated {
			t.Fatalf("%d %s", code, raw)
		}
		ws := workspaceRecord(t, e, first.Workspace)
		if ws.Mode != store.ModeDirect || ws.Sandbox || ws.FolderRef != ref || ws.Machine != machine {
			t.Fatalf("workspace %+v, want the folder itself", ws)
		}
		// The next direct session shares it.
		_, second, raw := folderSession(t, e, of(direct.ID))
		if second.Workspace != first.Workspace || second.Session == first.Session {
			t.Fatalf("a second direct session: %s, want workspace %s", raw, first.Workspace)
		}
	})

	t.Run("a direct agent gets the oldest direct workspace already there", func(t *testing.T) {
		ref2, machine2 := e.folderRef(t, t.TempDir())
		older := e.makeWorkspace(t, ref2, machine2, false)
		e.makeWorkspace(t, ref2, machine2, false)
		_, sc, raw := folderSession(t, e, fmt.Sprintf(`{"agent":%q,"folder_ref":%q}`, direct.ID, ref2))
		if sc.Workspace != older {
			t.Fatalf("a direct session of a folder with direct workspaces: %s, want the oldest %s", raw, older)
		}
	})
}

// A caller that names a workspace keeps today's path: one that gives the
// agent more room than its mode is refused with 409, and nothing is
// recorded, neither a session nor a workspace.
func TestSessionNamingWiderWorkspaceRefused(t *testing.T) {
	t.Parallel()
	e := newJobsEnv(t)
	withAgents(t, e)
	boxed := saveAgent(t, e, "POST", "/api/v0/agents", `{"name":"Boxed","harness":"claude","access":"subscription","mode":"sandbox"}`)
	ref, machine := e.folderRef(t, t.TempDir())
	wider := e.makeWorkspace(t, ref, machine, true) // a Copy workspace
	sessions, workspaces := countKindAPI(t, e, event.SessionCreated), countKindAPI(t, e, event.WorkspaceCreated)
	code, _, raw := folderSession(t, e, fmt.Sprintf(`{"workspace":%q,"agent":%q}`, wider, boxed.ID))
	if code != http.StatusConflict || !strings.Contains(raw, "more room") {
		t.Fatalf("a sandbox agent's session in a copy workspace: %d %s, want 409", code, raw)
	}
	if s, w := countKindAPI(t, e, event.SessionCreated), countKindAPI(t, e, event.WorkspaceCreated); s != sessions || w != workspaces {
		t.Fatalf("a refused session recorded %d sessions and %d workspaces, was %d and %d", s, w, sessions, workspaces)
	}
	// Both a workspace and a folder is no request AgentBus can read.
	if code, _, raw := folderSession(t, e, fmt.Sprintf(`{"workspace":%q,"agent":%q,"folder_ref":%q}`, wider, boxed.ID, ref)); code != http.StatusBadRequest {
		t.Fatalf("workspace and folder_ref: %d %s, want 400", code, raw)
	}
	if code, _, raw := folderSession(t, e, fmt.Sprintf(`{"folder_ref":%q}`, ref)); code != http.StatusBadRequest {
		t.Fatalf("a folder with no agent: %d %s, want 400", code, raw)
	}
	if code, _, raw := folderSession(t, e, fmt.Sprintf(`{"agent":%q,"folder":"/tmp/x"}`, boxed.ID)); code != http.StatusBadRequest || !strings.Contains(raw, "idempotency_key") {
		t.Fatalf("a typed folder with no key: %d %s, want 400", code, raw)
	}
}

// A session keeps the workspace it was made with: later sessions of the
// folder make their own, and its next turn runs in its own.
func TestSessionFromFolderKeepsItsWorkspace(t *testing.T) {
	t.Parallel()
	e := newJobsEnv(t)
	withAgents(t, e)
	copier := saveAgent(t, e, "POST", "/api/v0/agents", `{"name":"Copier","harness":"claude","access":"subscription","mode":"copy"}`)
	ref, machine := e.folderRef(t, t.TempDir())
	body := fmt.Sprintf(`{"agent":%q,"folder_ref":%q,"machine":%q}`, copier.ID, ref, machine)
	_, first, raw := folderSession(t, e, body)
	if first.Workspace == "" {
		t.Fatalf("first session: %s", raw)
	}
	folderSession(t, e, body)
	ws, _, found, err := e.store.SessionWorkspace(first.Session)
	if err != nil || !found || ws != first.Workspace {
		t.Fatalf("the first session's workspace after another: %q %v %v, want %s", ws, found, err, first.Workspace)
	}
	resp, out := do(t, e.req(t, "POST", "/api/v0/turns", strings.NewReader(fmt.Sprintf(`{"session":%q,"prompt":"hi"}`, first.Session))))
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("its turn: %d %s", resp.StatusCode, out)
	}
	var st Started
	if err := json.Unmarshal([]byte(out), &st); err != nil {
		t.Fatal(err)
	}
	j, err := e.q.JobByTurn(queue.DefaultTeam, st.Turn)
	if err != nil {
		t.Fatal(err)
	}
	if string(j.Spec.Workspace) != first.Workspace || !j.Spec.Isolate || j.Spec.AgentID != copier.ID {
		t.Fatalf("its turn's spec %+v, want workspace %s, isolated, on the copy agent", j.Spec, first.Workspace)
	}
}

// An idempotency key sent twice gives the same session and the same
// workspace, and makes one of each.
func TestSessionFromFolderIdempotent(t *testing.T) {
	t.Parallel()
	e := newJobsEnv(t)
	withAgents(t, e)
	copier := saveAgent(t, e, "POST", "/api/v0/agents", `{"name":"Copier","harness":"claude","access":"subscription","mode":"copy"}`)
	ref, machine := e.folderRef(t, t.TempDir())
	body := fmt.Sprintf(`{"agent":%q,"folder_ref":%q,"machine":%q,"idempotency_key":"k-1"}`, copier.ID, ref, machine)
	sessions, workspaces := countKindAPI(t, e, event.SessionCreated), countKindAPI(t, e, event.WorkspaceCreated)
	_, one, raw1 := folderSession(t, e, body)
	_, two, raw2 := folderSession(t, e, body)
	if one.Session == "" || one != two {
		t.Fatalf("the same key twice: %s and %s, want one answer", raw1, raw2)
	}
	if s, w := countKindAPI(t, e, event.SessionCreated), countKindAPI(t, e, event.WorkspaceCreated); s != sessions+1 || w != workspaces+1 {
		t.Fatalf("the same key twice recorded %d sessions and %d workspaces, want one each", s-sessions, w-workspaces)
	}
	// The same key with another agent is another request.
	other := saveAgent(t, e, "POST", "/api/v0/agents", `{"name":"Other","harness":"claude","access":"subscription","mode":"sandbox"}`)
	if code, _, raw := folderSession(t, e, fmt.Sprintf(`{"agent":%q,"folder_ref":%q,"machine":%q,"idempotency_key":"k-1"}`, other.ID, ref, machine)); code != http.StatusConflict {
		t.Fatalf("the key with another agent: %d %s, want 409", code, raw)
	}
}

// A session's body may leave workspace out: sent with agent and folder_ref,
// AgentBus picks the workspace from the agent's mode, as the field's own
// description says. The document required it, so a client generated from the
// document could not start a session that way. The body here is one the
// service answers 201.
func TestOpenAPISessionBodyLeavesWorkspaceOut(t *testing.T) {
	body := loadSpec(t).Components.Schemas["SessionRequest"].Value
	if slices.Contains(body.Required, "workspace") {
		t.Errorf("SessionRequest requires %v; the description of workspace says to leave it out and send agent with folder or folder_ref", body.Required)
	}
	e := newJobsEnv(t)
	ref, machine := e.folderRef(t, t.TempDir())
	sent := fmt.Sprintf(`{"agent":"claude","folder_ref":%q,"machine":%q}`, ref, machine)
	if code, _, raw := folderSession(t, e, sent); code != http.StatusCreated {
		t.Fatalf("the service: %d %s, want 201", code, raw)
	}
	for _, in := range []string{sent, `{"workspace":"ws_0123456789abcdef"}`} {
		var v any
		if err := json.Unmarshal([]byte(in), &v); err != nil {
			t.Fatal(err)
		}
		if err := body.VisitJSON(v, openapi3.EnableJSONSchema2020()); err != nil {
			t.Errorf("the document refuses %s: %v", in, err)
		}
	}
}
