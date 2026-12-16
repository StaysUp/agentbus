package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/staysup/agentbus/store"
)

// POST /api/v0/workspaces takes mode: direct, copy (the default) or sandbox.
// The older sandbox switch is still read and must agree with it. The
// workspace reads back with its mode, a session in it lists with it, and a
// workspace made from a Sandbox one is a Sandbox one.
func TestWorkspaceMode(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	make := func(body string) (int, store.Workspace, string) {
		t.Helper()
		resp, raw := do(t, e.req(t, "POST", "/api/v0/workspaces", strings.NewReader(body)))
		var ws store.Workspace
		_ = json.Unmarshal([]byte(raw), &ws)
		return resp.StatusCode, ws, raw
	}
	for _, c := range []struct {
		body    string
		mode    string
		sandbox bool
	}{
		{`{"folder_ref":"fld_0000000000000001"}`, store.ModeCopy, true},
		{`{"folder_ref":"fld_0000000000000002","sandbox":true}`, store.ModeCopy, true},
		{`{"folder_ref":"fld_0000000000000003","mode":"copy"}`, store.ModeCopy, true},
		{`{"folder_ref":"fld_0000000000000004","sandbox":false}`, store.ModeDirect, false},
		{`{"folder_ref":"fld_0000000000000005","mode":"direct"}`, store.ModeDirect, false},
		{`{"folder_ref":"fld_0000000000000006","mode":"direct","sandbox":false}`, store.ModeDirect, false},
		{`{"folder_ref":"fld_0000000000000007","mode":"sandbox"}`, store.ModeSandbox, true},
		{`{"folder_ref":"fld_0000000000000008","mode":"sandbox","sandbox":true}`, store.ModeSandbox, true},
	} {
		code, ws, raw := make(c.body)
		if code != http.StatusCreated || ws.Mode != c.mode || ws.Sandbox != c.sandbox {
			t.Errorf("%s: %d %s, want mode %s sandbox %v", c.body, code, raw, c.mode, c.sandbox)
		}
		// The record says the mode itself, whichever mode: a reader of
		// workspace.created needs nothing else to know it.
		if made, found, err := e.store.EventByID("", "", "wc_"+ws.ID); err != nil || !found || made.Mode != c.mode {
			t.Errorf("%s: workspace.created mode %q (%v %v), want %s", c.body, made.Mode, found, err, c.mode)
		}
		resp, raw := do(t, e.req(t, "GET", "/api/v0/workspaces/"+ws.ID, nil))
		var back store.Workspace
		if resp.StatusCode != 200 || json.Unmarshal([]byte(raw), &back) != nil || back.Mode != c.mode || back.Sandbox != c.sandbox {
			t.Errorf("GET of %s: %d %s", c.body, resp.StatusCode, raw)
		}
	}
	for _, body := range []string{
		`{"folder_ref":"fld_0000000000000009","mode":"locked"}`,
		`{"folder_ref":"fld_0000000000000009","mode":"sandbox","sandbox":false}`,
		`{"folder_ref":"fld_0000000000000009","mode":"copy","sandbox":false}`,
		`{"folder_ref":"fld_0000000000000009","mode":"direct","sandbox":true}`,
	} {
		if code, _, raw := make(body); code != http.StatusBadRequest || !strings.Contains(raw, "mode must be direct, copy or sandbox") {
			t.Errorf("%s: %d %s, want 400", body, code, raw)
		}
	}

	// The same key with another mode is another request.
	if code, _, raw := make(`{"folder_ref":"fld_000000000000000a","idempotency_key":"m1"}`); code != http.StatusCreated {
		t.Fatalf("keyed: %d %s", code, raw)
	}
	if code, _, raw := make(`{"folder_ref":"fld_000000000000000a","idempotency_key":"m1","mode":"sandbox"}`); code != http.StatusConflict {
		t.Errorf("the key with another mode: %d %s, want 409", code, raw)
	}
	if code, ws, raw := make(`{"folder_ref":"fld_000000000000000a","idempotency_key":"m1","mode":"copy"}`); code/100 != 2 || ws.Mode != store.ModeCopy {
		t.Errorf("the key with the default mode spelled out: %d %s", code, raw)
	}

	// A session in a Sandbox workspace lists with its mode.
	_, sb, _ := make(`{"folder_ref":"fld_000000000000000b","mode":"sandbox"}`)
	resp, raw := do(t, e.req(t, "POST", "/api/v0/sessions", strings.NewReader(`{"workspace":"`+sb.ID+`"}`)))
	var sc SessionCreated
	if resp.StatusCode != http.StatusCreated || json.Unmarshal([]byte(raw), &sc) != nil {
		t.Fatalf("session: %d %s", resp.StatusCode, raw)
	}
	_, raw = do(t, e.req(t, "GET", "/api/v0/sessions", nil))
	var snap store.Snapshot
	if json.Unmarshal([]byte(raw), &snap) != nil {
		t.Fatalf("sessions: %s", raw)
	}
	found := false
	for _, s := range snap.Sessions {
		if s.ID == sc.Session {
			found = s.Mode == store.ModeSandbox && s.Sandbox && s.Workspace == sb.ID
		}
	}
	if !found {
		t.Errorf("the Sandbox session does not list with mode sandbox: %s", raw)
	}

	// A workspace made from a Sandbox one's copy is a Sandbox one, and one
	// made from a Copy one is a Copy one; naming another mode is refused.
	_, cp, _ := make(`{"folder_ref":"fld_000000000000000c"}`)
	for _, c := range []struct{ from, mode, other string }{{sb.ID, store.ModeSandbox, store.ModeCopy}, {cp.ID, store.ModeCopy, store.ModeSandbox}} {
		code, ws, raw := make(`{"from":{"workspace":"` + c.from + `","checkpoint":"base"}}`)
		if code != http.StatusCreated || ws.Mode != c.mode || ws.From == nil {
			t.Errorf("a workspace made from a %s one: %d %s", c.mode, code, raw)
		}
		if made, _, _ := e.store.EventByID("", "", "wc_"+ws.ID); made.Mode != c.mode {
			t.Errorf("a workspace made from a %s one records mode %q", c.mode, made.Mode)
		}
		if code, ws, raw := make(`{"from":{"workspace":"` + c.from + `","checkpoint":"base"},"mode":"` + c.mode + `"}`); code != http.StatusCreated || ws.Mode != c.mode {
			t.Errorf("made from a %s one, naming its mode: %d %s", c.mode, code, raw)
		}
		if code, _, raw := make(`{"from":{"workspace":"` + c.from + `","checkpoint":"base"},"mode":"` + c.other + `"}`); code != http.StatusBadRequest || !strings.Contains(raw, "has that workspace's mode") {
			t.Errorf("made from a %s one, naming %s: %d %s, want 400", c.mode, c.other, code, raw)
		}
	}

	// A fork retried under the same key with another mode is another
	// request: 409, never the earlier workspace handed back past the mode
	// check (review 2026-11-30, P2). The same request again gets the first.
	keyed := `{"from":{"workspace":"` + cp.ID + `","checkpoint":"base"},"idempotency_key":"f1"`
	code, first, raw := make(keyed + `}`)
	if code != http.StatusCreated || first.Mode != store.ModeCopy {
		t.Fatalf("the keyed fork: %d %s", code, raw)
	}
	if code, _, raw := make(keyed + `,"mode":"sandbox"}`); code != http.StatusConflict {
		t.Errorf("the keyed fork retried with mode sandbox: %d %s, want 409", code, raw)
	}
	if code, again, raw := make(keyed + `}`); code/100 != 2 || again.ID != first.ID {
		t.Errorf("the keyed fork retried as it was: %d %s, want %s", code, raw, first.ID)
	}
}

// ModeOf is the only way a job learns its workspace is a Sandbox one.
func TestModeOf(t *testing.T) {
	t.Parallel()
	for mode, want := range map[string]string{store.ModeSandbox: "sandbox", store.ModeCopy: "", store.ModeDirect: "", "": ""} {
		if got := ModeOf(store.Workspace{Mode: mode}); got != want {
			t.Errorf("ModeOf(%q) = %q, want %q", mode, got, want)
		}
	}
}
