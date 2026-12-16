package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"
)

// A keyed workspace request that names an agent is answered from what its
// key made before the agent is read: its mode can change between a request
// and its retry. Each case is one a review found (2026-12-12). The clock
// stands still and nothing takes a folder check, so a check stays running
// until the test says otherwise.
func TestWorkspaceRetryIsAnsweredByItsKey(t *testing.T) {
	t.Parallel()
	at := time.Now()
	e := newJobsEnvAt(t, func() time.Time { return at })
	ref, machine := e.folderRef(t, t.TempDir())
	withAgents(t, e)
	lead := saveAgent(t, e, "POST", "/api/v0/agents", `{"name":"Lead","harness":"claude","access":"subscription","mode":"direct"}`)
	worker := saveAgent(t, e, "POST", "/api/v0/agents", `{"name":"Worker","harness":"claude","access":"subscription","mode":"copy"}`)
	post := func(body string) (int, string) {
		t.Helper()
		resp, raw := do(t, e.req(t, "POST", "/api/v0/workspaces", strings.NewReader(body)))
		return resp.StatusCode, raw
	}

	// A mode sent with one agent, retried naming another: other fields, 409.
	code, raw := post(fmt.Sprintf(`{"folder_ref":%q,"machine":%q,"agent":%q,"mode":"copy","idempotency_key":"k-agent"}`, ref, machine, lead.ID))
	if code != http.StatusCreated {
		t.Fatalf("a copy workspace for a direct agent: %d %s", code, raw)
	}
	code, raw = post(fmt.Sprintf(`{"folder_ref":%q,"machine":%q,"agent":%q,"mode":"copy","idempotency_key":"k-agent"}`, ref, machine, worker.ID))
	if code != http.StatusConflict || !strings.Contains(raw, workspaceConflict) {
		t.Fatalf("the key retried naming another agent: %d %s, want 409", code, raw)
	}

	// A typed folder, one or two, whose check is still running: the agent's
	// mode changes, and the retry gets the same check.
	for _, c := range []struct{ name, folders, mode string }{
		{"one", `"folder":"~/one"`, "sandbox"},
		{"two", `"folders":[{"folder":"~/two-a"},{"folder":"~/two-b"}]`, "direct"},
	} {
		saveAgent(t, e, "PUT", "/api/v0/agents/"+string(worker.ID), `{"name":"Worker","harness":"claude","access":"subscription","mode":"copy"}`)
		body := fmt.Sprintf(`{%s,"agent":%q,"idempotency_key":"k-typed-%s"}`, c.folders, worker.ID, c.name)
		var first, again FolderCheck
		code, raw = post(body)
		if code != http.StatusAccepted || json.Unmarshal([]byte(raw), &first) != nil || first.Job == "" {
			t.Fatalf("%s typed: %d %s, want the check", c.name, code, raw)
		}
		saveAgent(t, e, "PUT", "/api/v0/agents/"+string(worker.ID), `{"name":"Worker","harness":"claude","access":"subscription","mode":"`+c.mode+`"}`)
		code, raw = post(body)
		if code != http.StatusAccepted || json.Unmarshal([]byte(raw), &again) != nil || again.Job != first.Job || again.State != CheckChecking {
			t.Fatalf("%s typed, retried after the agent became %s: %d %s, want check %s", c.name, c.mode, code, raw, first.Job)
		}
	}

	// An agent's mode is named by mode alone: sandbox is refused, and so is
	// from, whose fork keeps its source's mode.
	for _, extra := range []string{`"sandbox":true`, `"sandbox":false`, `"from":{}`} {
		code, raw = post(fmt.Sprintf(`{"agent":%q,%s}`, worker.ID, extra))
		if code != http.StatusBadRequest || !strings.Contains(raw, agentWithSandboxOrFrom) {
			t.Fatalf("agent with %s: %d %s, want 400", extra, code, raw)
		}
	}
}
