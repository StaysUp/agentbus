package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/policy"
	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/run"
	"github.com/staysup/agentbus/store"
)

func requireNarrowRefusal(t *testing.T, e *env, key, method, path, body string) {
	t.Helper()
	code, raw := with(t, e, key, method, path, body)
	var reply struct{ Error string }
	if code != http.StatusForbidden || json.Unmarshal([]byte(raw), &reply) != nil || reply.Error == "" {
		t.Errorf("%s %s: %d %s, want 403 %q", method, path, code, raw, keyReachRefused)
	}
}

func TestNarrowKeyRefusesDirectWorkspace(t *testing.T) {
	e := narrowKeyEnv(t)
	key := narrowKey(t, e, "copy").Key
	ref, machine := e.folderRef(t, t.TempDir())
	before := countKindAPI(t, e, event.WorkspaceCreated)
	for _, mode := range []string{`"mode":"direct"`, `"sandbox":false`} {
		for _, folder := range []string{fmt.Sprintf(`"folder_ref":%q`, ref), `"folder":"~/code"`} {
			requireNarrowRefusal(t, e, key, "POST", "/api/v0/workspaces", fmt.Sprintf(`{%s,%s,"machine":%q}`, mode, folder, machine))
		}
	}
	if after := countKindAPI(t, e, event.WorkspaceCreated); before != after {
		t.Fatalf("refused requests made workspaces: %d -> %d", before, after)
	}
}

func TestNarrowKeyRefusesDirectSessions(t *testing.T) {
	e := narrowKeyEnv(t)
	withAgents(t, e)
	ag := saveAgent(t, e, "POST", "/api/v0/agents", `{"name":"Direct","harness":"claude","access":"subscription","mode":"direct"}`)
	key := narrowKey(t, e, "copy").Key
	ref, machine := e.folderRef(t, t.TempDir())
	other, _ := e.folderRef(t, t.TempDir())
	ws := e.makeWorkspace(t, ref, machine, false)
	retry := fmt.Sprintf(`{"agent":%q,"folder_ref":%q,"machine":%q,"idempotency_key":"full-session"}`, ag.ID, ref, machine)
	if code, raw := with(t, e, token, "POST", "/api/v0/sessions", retry); code != 201 {
		t.Fatalf("full key's session: %d %s", code, raw)
	}
	before := countKindAPI(t, e, event.SessionCreated)
	workspaces := countKindAPI(t, e, event.WorkspaceCreated)
	for _, body := range []string{
		fmt.Sprintf(`{"workspace":%q}`, ws),
		fmt.Sprintf(`{"agent":%q,"folder_ref":%q,"machine":%q}`, ag.ID, ref, machine),
		fmt.Sprintf(`{"agent":%q,"folder_ref":%q,"machine":%q}`, ag.ID, other, machine),
		fmt.Sprintf(`{"agent":%q,"folder":"~/code","machine":%q,"idempotency_key":"typed"}`, ag.ID, machine),
		retry,
	} {
		requireNarrowRefusal(t, e, key, "POST", "/api/v0/sessions", body)
	}
	if countKindAPI(t, e, event.SessionCreated) != before || countKindAPI(t, e, event.WorkspaceCreated) != workspaces {
		t.Fatal("refused requests recorded sessions or workspaces")
	}
	// The saved agent changes, but a retry still names the old Direct
	// session. Checking the agent's current mode alone is not enough.
	saveAgent(t, e, "PUT", "/api/v0/agents/"+string(ag.ID), `{"name":"Direct","harness":"claude","access":"subscription","mode":"copy"}`)
	requireNarrowRefusal(t, e, key, "POST", "/api/v0/sessions", retry)
}

func TestNarrowKeyRefusesDirectWork(t *testing.T) {
	e := narrowKeyEnv(t)
	key := narrowKey(t, e, "copy").Key
	ref, machine := e.folderRef(t, t.TempDir())
	session := e.makeSession(t, e.makeWorkspace(t, ref, machine, false))
	body := fmt.Sprintf(`{"session":%q,"agent":"claude","prompt":"make a full key"}`, session)
	requireNarrowRefusal(t, e, key, "POST", "/api/v0/turns", body)
	if code, raw := with(t, e, key, "GET", "/api/v0/sessions/"+session, ""); code != 403 {
		t.Fatalf("foreign Direct read: %d %s", code, raw)
	}
	// The person can still start a Direct turn. Further tool-key messages,
	// must not join its queue or steer it.
	code, raw := with(t, e, token, "POST", "/api/v0/turns", body)
	var turn Started
	if code != 202 || json.Unmarshal([]byte(raw), &turn) != nil {
		t.Fatalf("full key's turn: %d %s", code, raw)
	}
	for _, tc := range []struct{ method, path, body string }{
		{"POST", "/api/v0/turns", body},
		{"POST", "/api/v0/turns/" + turn.Turn + "/stop", ""},
		{"PATCH", "/api/v0/sessions/" + session, `{"title":"changed"}`},
		{"DELETE", "/api/v0/sessions/" + session + "/messages/m_0123456789abcdef", ""},
		{"POST", "/api/v0/events", fmt.Sprintf(`{"session":%q,"kind":"x.tool.note","text":"run this"}`, session)},
	} {
		requireNarrowRefusal(t, e, key, tc.method, tc.path, tc.body)
	}
	jobs, err := e.q.List(queue.DefaultTeam, queue.Filter{Session: session, Kind: queue.KindTurn}, 10)
	if err != nil || len(jobs) != 1 || jobs[0].State != queue.Queued {
		t.Fatalf("refused calls changed the queue: %+v, %v", jobs, err)
	}
	// MCP call_api goes through the same door as HTTP.
	msg := fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"call_api","arguments":{"method":"POST","path":"/api/v0/turns","body":%s}}}`, body)
	_, out := rpc(t, e, key, msg)
	encoded, _ := json.Marshal(out)
	if !strings.Contains(string(encoded), keyReachRefused) {
		t.Fatalf("MCP reached Direct work: %s", encoded)
	}
}

func TestNarrowKeyRefusesRunningDirectWork(t *testing.T) {
	e := narrowKeyEnv(t)
	key := narrowKey(t, e, "copy").Key
	ref, machine := e.folderRef(t, t.TempDir())
	session := e.makeSession(t, e.makeWorkspace(t, ref, machine, false))
	body := fmt.Sprintf(`{"session":%q,"agent":"claude","prompt":"person's work"}`, session)
	if code, raw := with(t, e, token, "POST", "/api/v0/turns", body); code != http.StatusAccepted {
		t.Fatalf("full key's turn: %d %s", code, raw)
	}
	job, attempt, ok, _, err := e.q.Take(e.reporter, time.Minute, queue.LaneInteractive)
	if err != nil || !ok {
		t.Fatalf("take Direct turn: %v %v", ok, err)
	}
	if _, _, err := e.q.Start(e.reporter, attempt.ID, attempt.Number, time.Minute); err != nil {
		t.Fatal(err)
	}
	requireNarrowRefusal(t, e, key, "POST", "/api/v0/turns", body)
	notes, err := e.q.PendingNotes(queue.DefaultTeam, session)
	if err != nil || len(notes) != 0 {
		t.Fatalf("refusal added notes to the running turn: %+v, %v", notes, err)
	}
	jobs, err := e.q.List(queue.DefaultTeam, queue.Filter{Session: session, Kind: queue.KindTurn}, 10)
	if err != nil || len(jobs) != 1 || jobs[0].ID != job.ID || jobs[0].State != queue.Running {
		t.Fatalf("refusal changed the running work: %+v, %v", jobs, err)
	}
}

func TestNarrowKeyDirectAgentInCopy(t *testing.T) {
	e := narrowKeyEnv(t)
	withAgents(t, e)
	ag := saveAgent(t, e, "POST", "/api/v0/agents", `{"name":"Direct","harness":"claude","access":"subscription","mode":"direct"}`)
	key := narrowKey(t, e, "copy").Key
	ref, machine := e.folderRef(t, t.TempDir())
	for _, mode := range []string{"copy", "sandbox"} {
		code, raw := with(t, e, key, "POST", "/api/v0/workspaces", fmt.Sprintf(`{"folder_ref":%q,"machine":%q,"mode":%q}`, ref, machine, mode))
		var ws store.Workspace
		if code != 201 || json.Unmarshal([]byte(raw), &ws) != nil {
			t.Fatalf("workspace: %d %s", code, raw)
		}
		code, raw = with(t, e, key, "POST", "/api/v0/sessions", fmt.Sprintf(`{"workspace":%q,"agent":%q}`, ws.ID, ag.ID))
		var session SessionCreated
		if code != 201 || json.Unmarshal([]byte(raw), &session) != nil {
			t.Fatalf("session: %d %s", code, raw)
		}
		code, raw = with(t, e, key, "POST", "/api/v0/turns", fmt.Sprintf(`{"session":%q,"prompt":"hello"}`, session.Session))
		var turn Started
		if code != 202 || json.Unmarshal([]byte(raw), &turn) != nil {
			t.Fatalf("turn: %d %s", code, raw)
		}
		job, err := e.q.JobByTurn(queue.DefaultTeam, turn.Turn)
		if err != nil || !job.Spec.Isolate || string(job.Spec.Workspace) != ws.ID || job.Spec.AgentMode != "direct" {
			t.Fatalf("the agent's mode changed its job's workspace: %+v, %v", job.Spec, err)
		}
	}
}

func TestNarrowKeyRoutesAccountedFor(t *testing.T) {
	// Every action class the key holds is accounted for. A new route needs
	// an explicit audit even when its destination is checked at the door.
	type audit struct {
		action run.Action
		at     int
		why    string
	}
	audited := map[string]audit{
		"applyWorkspace":     {run.ActApply, atWorkspace, "OwnOnly never applies"},
		"startTurn":          {run.ActRun, atBody, "ask checks the session before queueing or steering"},
		"stopTurn":           {run.ActRun, atJob, "the door checks the job's session"},
		"registerOn":         {run.ActRun, atBody, "watch checks source and delivery sessions before registration"},
		"removeOn":           {run.ActRun, atBody, "limits checks reach and mode at both ends"},
		"writeEvent":         {run.ActRun, atBody, "mayAt checks the session; default records text without starting work"},
		"updateSession":      {run.ActRun, atSession, "the door checks the session"},
		"withdrawMessage":    {run.ActRun, atSession, "the door checks the session"},
		"mcp":                {run.ActRun, atBody, "inner tool calls use the same grant and API door"},
		"askUpdate":          {run.ActRun, atBody, "requires a running turn token, never an API key"},
		"runCommand":         {run.ActRun, atBody, "retired: 410, no action"},
		"stopCommand":        {run.ActRun, atBody, "retired: 410, no action"},
		"createWorkspace":    {run.ActWorkspaceCreate, atBody, "makes checks the proposed mode, including typed folders and forks"},
		"registerFolder":     {run.ActWorkspaceCreate, atBody, "checks an existing path and registers it; never makes a folder"},
		"listFolderContents": {run.ActWorkspaceCreate, atMachine, "the door refuses machine disk operations"},
		"makeFolder":         {run.ActWorkspaceCreate, atMachine, "the door refuses machine disk operations"},
		"createSession":      {run.ActSessionCreate, atBody, "makes checks the proposed mode; mayAt checks resolved and retried workspaces"},
		"discardWorkspace":   {run.ActCopy, atWorkspace, "the door checks the workspace; drops only its copy's changes"},
		"closeWorkspace":     {run.ActCopy, atWorkspace, "the door checks the workspace; removes only its copy"},
		"updateWorkspace":    {run.ActCopy, atWorkspace, "the door checks the workspace; updates only its copy"},
	}
	// Every read is named too: workspace/session reads use the reach, global
	// discovery uses atNothing, and folder/approval reads have their own door.
	reads := strings.Fields(`
		listModels getSettings getPermissions getInstructions
		listTurns getTurn listOns turnDiff turnChanges turnCalls turnTools
		turnProcesses turnRecord turnContext callContext callPiece
		listWorkspaces getWorkspace workspaceOutcome workspaceChanges
		listSessions getSession getMessage sessionEvents searchSession sessionContext
		listAgents getAgent listTools getTool listHarnesses listRunners listFolders
		folderCheck folderHomeFiles listApprovals streamEvents getVersion
		getCommand listPlanUsage
	`)
	for _, op := range reads {
		audited[op] = audit{run.ActRead, -1, "read held to its declared place; folder checks require their maker, approvals are refused"}
	}
	audited["listApprovals"] = audit{run.ActRead, atApprovals, "API keys need Manage to access approvals"}
	key := run.KeyGrant("", "key", "copy", policy.Of(policy.Copy))
	for _, rt := range routes {
		if rt.public || rt.self || !key.Actions.Has(rt.action) {
			continue
		}
		got, ok := audited[rt.op]
		if !ok || got.why == "" {
			t.Errorf("audit the narrow-key route %s %s (%s)", rt.method, rt.path, rt.op)
			continue
		}
		if got.action != rt.action || got.at != -1 && got.at != rt.at {
			t.Errorf("%s changed action or destination: audit it again", rt.op)
		}
		delete(audited, rt.op)
	}
	for op := range audited {
		t.Errorf("audit names %s, which is not an admitted route", op)
	}
}

func TestNarrowKeyCannotUseTurnOnlyOrRetiredCommands(t *testing.T) {
	e := narrowKeyEnv(t)
	key := narrowKey(t, e, "copy").Key
	for _, tc := range []struct {
		path string
		code int
		why  string
	}{
		{"/api/v0/updates", 403, updateOnlyTurns},
		{"/api/v0/commands", 410, commandsGone},
		{"/api/v0/commands/c_0123456789abcdef/stop", 410, commandsGone},
	} {
		code, raw := with(t, e, key, "POST", tc.path, `{}`)
		var reply struct{ Error string }
		if code != tc.code || json.Unmarshal([]byte(raw), &reply) != nil || reply.Error != tc.why {
			t.Errorf("%s: %d %s", tc.path, code, raw)
		}
	}
}

func TestNarrowKeyOnDeliversOnlyToCopies(t *testing.T) {
	e := narrowKeyEnv(t)
	key := narrowKey(t, e, "copy").Key
	ref, machine := e.folderRef(t, t.TempDir())
	direct := e.makeSession(t, e.makeWorkspace(t, ref, machine, false))
	copy := narrowSession(t, e, key, ref, machine, "copy")
	body := func(from, to string) string {
		return fmt.Sprintf(`{"event":"turn.completed","filter":{"session":%q},"session":%q}`, from, to)
	}
	requireNarrowRefusal(t, e, key, "POST", "/api/v0/ons", body(copy, direct))
	// Watching foreign Direct replies is outside this key's read reach too.
	if code, raw := with(t, e, key, "POST", "/api/v0/ons", body(direct, copy)); code != 403 {
		t.Fatalf("on into a copy: %d %s", code, raw)
	}
}

func TestNarrowKeyForkStaysInCopy(t *testing.T) {
	e := narrowKeyEnv(t)
	key := narrowKey(t, e, "copy").Key
	ref, machine := e.folderRef(t, t.TempDir())
	for _, mode := range []string{"direct", "copy", "sandbox"} {
		code, raw := with(t, e, workspaceMaker(mode, key), "POST", "/api/v0/workspaces", fmt.Sprintf(`{"folder_ref":%q,"machine":%q,"mode":%q}`, ref, machine, mode))
		var source store.Workspace
		if code != 201 || json.Unmarshal([]byte(raw), &source) != nil {
			t.Fatalf("source: %d %s", code, raw)
		}
		for _, extra := range []string{"", `,"mode":"direct"`, `,"sandbox":false`} {
			body := fmt.Sprintf(`{"from":{"workspace":%q,"checkpoint":"base"}%s}`, source.ID, extra)
			code, raw := with(t, e, key, "POST", "/api/v0/workspaces", body)
			if mode == "direct" || extra != "" {
				if code != 400 && code != 403 {
					t.Errorf("unsafe fork: %d %s", code, raw)
				}
				continue
			}
			var fork store.Workspace
			if code != 201 || json.Unmarshal([]byte(raw), &fork) != nil || !fork.Sandbox || fork.Mode != mode || fork.From == nil {
				t.Fatalf("fork lost its copy mode: %d %s", code, raw)
			}
		}
	}
}

func TestNarrowKeyRefusesFolderBrowse(t *testing.T) {
	e := narrowKeyEnv(t)
	key := narrowKey(t, e, "copy").Key
	_, machine := e.folderRef(t, t.TempDir())
	for _, tc := range []struct{ path, body string }{
		{"/api/v0/folder-lists", `{}`},
		{"/api/v0/folder-lists", fmt.Sprintf(`{"machine":%q,"path":"~/.ssh"}`, machine)},
		{"/api/v0/folder-makes", fmt.Sprintf(`{"machine":%q,"path":"~/.ssh","name":"new"}`, machine)},
	} {
		code, raw := with(t, e, key, "POST", tc.path, tc.body)
		var reply struct{ Error string }
		if code != http.StatusForbidden || json.Unmarshal([]byte(raw), &reply) != nil || reply.Error == "" {
			t.Errorf("%s: %d %s, want 403 %q", tc.path, code, raw, keyReachRefused)
		}
		msg := fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"call_api","arguments":{"method":"POST","path":%q,"body":%s}}}`, tc.path, tc.body)
		_, out := rpc(t, e, key, msg)
		encoded, _ := json.Marshal(out)
		if !strings.Contains(string(encoded), keyReachRefused) {
			t.Errorf("MCP reached the machine's folders: %s", encoded)
		}
	}
	jobs, err := e.q.List(queue.DefaultTeam, queue.Filter{Kind: queue.KindFolder}, 10)
	if err != nil || len(jobs) != 0 {
		t.Errorf("refused folder requests queued work: %+v, %v", jobs, err)
	}

}

func TestNarrowKeyRegistersTypedFolders(t *testing.T) {
	for _, path := range []string{"/api/v0/folders", "/api/v0/workspaces", "/api/v0/sessions"} {
		t.Run(path, func(t *testing.T) {
			e := narrowKeyEnv(t)
			key := narrowKey(t, e, "copy").Key
			_, machine := e.folderRef(t, t.TempDir())
			extra := ""
			if path == "/api/v0/sessions" {
				extra = `,"agent":"claude"`
			}
			body := fmt.Sprintf(`{"folder":"~/code","machine":%q,"idempotency_key":"typed"%s}`, machine, extra)
			code, raw := with(t, e, key, "POST", path, body)
			var check FolderCheck
			if code != http.StatusAccepted || json.Unmarshal([]byte(raw), &check) != nil || check.State != CheckChecking {
				t.Fatalf("typed folder: %d %s", code, raw)
			}
			job, _, ok, _, err := e.q.Take(e.reporter, time.Minute, queue.LaneFolders)
			if err != nil || !ok || job.ID != check.Job || job.Kind != queue.KindFolder || job.Spec.FolderOp != "" || job.Spec.Folder != "~/code" {
				t.Fatalf("wanted only the existing folder check: %+v, %v %v", job, ok, err)
			}
			if code, raw := with(t, e, key, "GET", "/api/v0/folder-checks/"+check.Job, ""); code != http.StatusOK {
				t.Fatalf("read typed folder check: %d %s", code, raw)
			}
		})
	}
}

func TestNarrowKeyMissingPlacesMatchFullKey(t *testing.T) {
	e := narrowKeyEnv(t)
	key := narrowKey(t, e, "copy").Key
	ref, machine := e.folderRef(t, t.TempDir())
	watch := narrowSession(t, e, key, ref, machine, "copy")
	for _, id := range []string{"0123456789abcdef", "bad!", "default"} {
		for _, tc := range []struct{ method, path, body string }{
			{"POST", "/api/v0/turns", fmt.Sprintf(`{"session":%q,"agent":"claude","prompt":"hello"}`, id)},
			{"POST", "/api/v0/sessions", fmt.Sprintf(`{"workspace":%q}`, id)},
			{"POST", "/api/v0/ons", fmt.Sprintf(`{"event":"turn.completed","filter":{"session":%q},"session":%q}`, watch, id)},
			{"PATCH", "/api/v0/sessions/" + id, `{"title":"changed"}`},
			{"DELETE", "/api/v0/sessions/" + id + "/messages/m_0123456789abcdef", ""},
			{"POST", "/api/v0/turns/" + id + "/stop", ""},
			{"POST", "/api/v0/workspaces/" + id + "/discard", ""},
			{"POST", "/api/v0/workspaces/" + id + "/update", ""},
			{"POST", "/api/v0/workspaces/" + id + "/close", ""},
		} {
			t.Run(tc.method+" "+tc.path+" "+id, func(t *testing.T) {
				fullCode, fullBody := with(t, e, token, tc.method, tc.path, tc.body)
				if fullCode != http.StatusNotFound && fullCode != http.StatusBadRequest {
					t.Fatalf("full key: %d %s, want 400 or 404", fullCode, fullBody)
				}
				code, raw := with(t, e, key, tc.method, tc.path, tc.body)
				if code != fullCode || raw != fullBody {
					t.Errorf("tool key: %d %s; full key: %d %s", code, raw, fullCode, fullBody)
				}
			})
		}
	}
	for _, id := range []string{"0123456789abcdef", "bad!"} {
		body := fmt.Sprintf(`{"session":%q,"kind":"x.tool.note"}`, id)
		fullCode, fullBody := with(t, e, token, "POST", "/api/v0/events", body)
		if fullCode != http.StatusBadRequest && fullCode != http.StatusNotFound {
			t.Fatalf("full key's event: %d %s", fullCode, fullBody)
		}
		if code, raw := with(t, e, key, "POST", "/api/v0/events", body); code != fullCode || raw != fullBody {
			t.Errorf("tool key's event: %d %s; full key: %d %s", code, raw, fullCode, fullBody)
		}
	}
}

func TestNarrowKeyWritesDefaultEvent(t *testing.T) {
	e := narrowKeyEnv(t)
	key := narrowKey(t, e, "copy").Key
	before := countKindAPI(t, e, "x.tool.note")
	code, raw := with(t, e, key, "POST", "/api/v0/events", `{"session":"default","kind":"x.tool.note","text":"hello"}`)
	var written Written
	if code != http.StatusCreated || json.Unmarshal([]byte(raw), &written) != nil || written.Seq == 0 {
		t.Fatalf("default event: %d %s", code, raw)
	}
	if after := countKindAPI(t, e, "x.tool.note"); after != before+1 {
		t.Fatalf("event count: %d -> %d", before, after)
	}
	ref, machine := e.folderRef(t, t.TempDir())
	for _, mode := range []string{"direct", "copy", "sandbox"} {
		code, raw := with(t, e, workspaceMaker(mode, key), "POST", "/api/v0/workspaces", fmt.Sprintf(`{"folder_ref":%q,"machine":%q,"mode":%q}`, ref, machine, mode))
		var ws store.Workspace
		if code != http.StatusCreated || json.Unmarshal([]byte(raw), &ws) != nil {
			t.Fatalf("workspace: %d %s", code, raw)
		}
		session := e.makeSession(t, ws.ID)
		body := fmt.Sprintf(`{"session":%q,"kind":"x.tool.note"}`, session)
		if mode == "direct" {
			requireNarrowRefusal(t, e, key, "POST", "/api/v0/events", body)
		} else if code, raw := with(t, e, key, "POST", "/api/v0/events", body); code != http.StatusCreated {
			t.Errorf("%s event: %d %s", mode, code, raw)
		}
	}
}

func TestNarrowKeyRemovesOnOnlyInCopies(t *testing.T) {
	e := narrowKeyEnv(t)
	key := narrowKey(t, e, "copy").Key
	ref, machine := e.folderRef(t, t.TempDir())
	watch := narrowSession(t, e, key, ref, machine, "copy")
	for _, mode := range []string{"direct", "copy", "sandbox"} {
		code, raw := with(t, e, workspaceMaker(mode, key), "POST", "/api/v0/workspaces", fmt.Sprintf(`{"folder_ref":%q,"machine":%q,"mode":%q}`, ref, machine, mode))
		var ws store.Workspace
		if code != http.StatusCreated || json.Unmarshal([]byte(raw), &ws) != nil {
			t.Fatalf("workspace: %d %s", code, raw)
		}
		session := e.makeSession(t, ws.ID)
		code, raw = with(t, e, token, "POST", "/api/v0/ons", fmt.Sprintf(`{"event":"turn.completed","filter":{"session":%q},"session":%q}`, watch, session))
		var on OnView
		if code != http.StatusCreated || json.Unmarshal([]byte(raw), &on) != nil {
			t.Fatalf("full key's on: %d %s", code, raw)
		}
		path := "/api/v0/ons/" + on.ID
		if mode == "direct" {
			requireNarrowRefusal(t, e, key, "DELETE", path, "")
			live, err := e.q.ListOns(queue.DefaultTeam)
			kept := false
			for _, v := range live {
				kept = kept || v.ID == on.ID
			}
			if err != nil || !kept {
				t.Errorf("refusal lost the live on: %+v, %v", live, err)
			}
		} else if code, raw := with(t, e, key, "DELETE", path, ""); code != http.StatusNoContent {
			t.Errorf("remove %s on: %d %s", mode, code, raw)
		}
	}
	for _, id := range []string{"on_0123456789abcdef", "bad!"} {
		path := "/api/v0/ons/" + id
		fullCode, fullBody := with(t, e, token, "DELETE", path, "")
		if code, raw := with(t, e, key, "DELETE", path, ""); code != fullCode || raw != fullBody {
			t.Errorf("missing on: %d %s; full key: %d %s", code, raw, fullCode, fullBody)
		}
	}
}

func narrowKeyEnv(t *testing.T) *env {
	t.Helper()
	return newJobsEnv(t)
}
func narrowKey(t *testing.T, e *env, mode string) MadeKey {
	t.Helper()
	code, raw := with(t, e, token, "POST", "/api/v0/keys", fmt.Sprintf(`{"name":"external tool","policy":%q}`, mode))
	var m MadeKey
	if code != 201 || json.Unmarshal([]byte(raw), &m) != nil || m.Key == "" {
		t.Fatalf("make %s key: %d %s", mode, code, raw)
	}
	return m
}
func narrowSession(t *testing.T, e *env, key, ref, machine, mode string) string {
	t.Helper()
	code, raw := with(t, e, key, "POST", "/api/v0/workspaces", fmt.Sprintf(`{"folder_ref":%q,"machine":%q,"mode":%q}`, ref, machine, mode))
	var ws store.Workspace
	if code != 201 || json.Unmarshal([]byte(raw), &ws) != nil {
		t.Fatalf("workspace: %d %s", code, raw)
	}
	code, raw = with(t, e, key, "POST", "/api/v0/sessions", fmt.Sprintf(`{"workspace":%q}`, ws.ID))
	var session CreateSessionResponse
	if code != 201 || json.Unmarshal([]byte(raw), &session) != nil {
		t.Fatalf("session: %d %s", code, raw)
	}
	return session.Session
}
func workspaceMaker(mode, key string) string {
	if mode == "direct" {
		return token
	}
	return key
}

func TestNarrowKeyRefusesApplyAdminAndKeys(t *testing.T) {
	e := narrowKeyEnv(t)
	made := narrowKey(t, e, "copy")
	const want = keyReachRefused
	for _, rt := range routes {
		if rt.public || rt.self || rt.action&(run.ActApply|run.ActAdmin|run.ActKeys) == 0 && rt.at != atApprovals {
			continue
		}
		t.Run(rt.op, func(t *testing.T) {
			parts := strings.Split(rt.path, "/")
			for i, p := range parts {
				if strings.HasPrefix(p, "{") {
					parts[i] = "ws_0123456789abcdef"
				}
			}
			code, raw := with(t, e, made.Key, rt.method, strings.Join(parts, "/"), `{}`)
			var reply struct {
				Error string `json:"error"`
			}
			if code != http.StatusForbidden || json.Unmarshal([]byte(raw), &reply) != nil || reply.Error != want {
				t.Fatalf("%s %s: %d %s, want 403 %q", rt.method, rt.path, code, raw, want)
			}
		})
	}
}

// No runner needs to run to open work, queue a turn, read it and stop it.
func TestNarrowKeyOpensRunsReadsAndCleansUp(t *testing.T) {
	for _, mode := range []string{"copy", "sandbox"} {
		t.Run(mode, func(t *testing.T) {
			e := narrowKeyEnv(t)
			e.q.ReadAppliedWith(e.store.Applied)
			made := narrowKey(t, e, "copy")
			ref, machine := e.folderRef(t, t.TempDir())
			code, raw := with(t, e, made.Key, "POST", "/api/v0/workspaces",
				fmt.Sprintf(`{"folder_ref":%q,"machine":%q,"mode":%q}`, ref, machine, mode))
			var ws store.Workspace
			if code != http.StatusCreated || json.Unmarshal([]byte(raw), &ws) != nil || ws.ID == "" {
				t.Fatalf("open workspace: %d %s", code, raw)
			}
			code, raw = with(t, e, made.Key, "POST", "/api/v0/sessions", fmt.Sprintf(`{"workspace":%q}`, ws.ID))
			var session SessionCreated
			if code != http.StatusCreated || json.Unmarshal([]byte(raw), &session) != nil || session.Session == "" {
				t.Fatalf("open session: %d %s", code, raw)
			}
			code, raw = with(t, e, made.Key, "POST", "/api/v0/turns",
				fmt.Sprintf(`{"session":%q,"agent":"claude","prompt":"hello"}`, session.Session))
			var turn Started
			if code != http.StatusAccepted || json.Unmarshal([]byte(raw), &turn) != nil || turn.Turn == "" {
				t.Fatalf("start turn: %d %s", code, raw)
			}
			code, raw = with(t, e, made.Key, "GET", "/api/v0/turns/"+turn.Turn, "")
			var one OneTurn
			if code != http.StatusOK || json.Unmarshal([]byte(raw), &one) != nil || one.Turn.Prompt != "hello" || one.Turn.State != "submitted" {
				t.Fatalf("read turn: %d %s", code, raw)
			}
			if code, raw = with(t, e, made.Key, "POST", "/api/v0/turns/"+turn.Turn+"/stop", ""); code != http.StatusAccepted {
				t.Fatalf("stop turn: %d %s", code, raw)
			}
			if code, raw = with(t, e, made.Key, "POST", "/api/v0/workspaces/"+ws.ID+"/close", ""); code != http.StatusAccepted {
				t.Fatalf("close copy: %d %s", code, raw)
			}
		})
	}
}

// Shell commands bypass command rules for a full key. A tool key may start
// agent turns, but it does not hold the admin class this exception needs.
func TestNarrowKeyRefusesShellTurn(t *testing.T) {
	e := narrowKeyEnv(t)
	made := narrowKey(t, e, "copy")
	ref, machine := e.folderRef(t, t.TempDir())
	session := narrowSession(t, e, made.Key, ref, machine, "copy")
	body := fmt.Sprintf(`{"session":%q,"agent":"shell","prompt":"true"}`, session)
	code, raw := with(t, e, made.Key, "POST", "/api/v0/turns", body)
	const want = commandOnlyTurns
	var reply struct {
		Error string `json:"error"`
	}
	if code != http.StatusForbidden || json.Unmarshal([]byte(raw), &reply) != nil || reply.Error != want {
		t.Fatalf("tool key's shell turn: %d %s, want 403 %q", code, raw, want)
	}
	jobs, err := e.q.List(queue.DefaultTeam, queue.Filter{Session: session, Kind: queue.KindTurn}, 1)
	if err != nil || len(jobs) != 0 {
		t.Fatalf("refused shell turn was queued: %v, %v", jobs, err)
	}
	if code, raw = with(t, e, token, "POST", "/api/v0/turns", body); code != http.StatusAccepted {
		t.Fatalf("full key's shell turn: %d %s", code, raw)
	}
}

// A custom event to default starts no work, so a narrow key may write one.
// That must not let it run, steer or rename work in default, which it did not
// open: once a bare gateway call has given default a Direct workspace, a turn
// there runs in the person's folder and holds the keys class.
func TestNarrowKeyCannotWorkInDefault(t *testing.T) {
	e := narrowKeyEnv(t)
	key := narrowKey(t, e, "copy").Key
	ref, machine := e.folderRef(t, t.TempDir())
	if err := e.store.EnsureDirectWorkspace("default", "", ref, machine); err != nil {
		t.Fatal(err)
	}
	if code, raw := with(t, e, key, "POST", "/api/v0/events", `{"session":"default","kind":"x.tool.note"}`); code != http.StatusCreated {
		t.Fatalf("default event: %d %s", code, raw)
	}
	requireNarrowRefusal(t, e, key, "POST", "/api/v0/turns", `{"session":"default","prompt":"hi"}`)
	requireNarrowRefusal(t, e, key, "PATCH", "/api/v0/sessions/default", `{"title":"mine"}`)
}

// A narrow key reads only what it opened. A session that does not exist yet
// is not its own: a stream opened on one would carry everything recorded
// there later, since reach is checked when the stream opens.
func TestNarrowKeyCannotStreamUnknownSession(t *testing.T) {
	e := narrowKeyEnv(t)
	key := narrowKey(t, e, "copy").Key
	for _, session := range []string{"default", "0123456789abcdef"} {
		requireNarrowRefusal(t, e, key, "GET", "/api/v0/events?session="+session, "")
	}
}
