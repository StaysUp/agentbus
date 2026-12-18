//go:build integration

package api

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/store"
)

// A turn of a Sandbox workspace is a Sandbox job: control stamps the sandbox
// wall on it from the workspace's record. Its agent makes only Sandbox
// workspaces, so the permission rules follow its work: a workspace it makes
// with no mode is a Sandbox one, a turn it starts there is a Sandbox job too,
// and a Copy or Direct one is refused. A Copy agent may still make either.
func TestSandboxAgentMakesOnlySandbox(t *testing.T) {
	t.Parallel()
	perm := filepath.Join(t.TempDir(), "permissions.toml")
	os.WriteFile(perm, nil, 0o600)
	e, dir := askEnvWith(t, perm)
	defer func() {
		for _, p := range []string{"boxed", "child", "plain"} {
			release(dir, p)
		}
	}()
	f1 := t.TempDir()
	ref, machine := e.folderRef(t, f1)
	wallOf := func(turn string) string {
		t.Helper()
		j, err := e.q.JobByTurn(queue.DefaultTeam, turn)
		if err != nil {
			t.Fatal(err)
		}
		if j.Spec.Wall != queue.WallOf(j.Kind, j.Spec) {
			t.Fatalf("turn %s: wall %q, mode %q", turn, j.Spec.Wall, j.Spec.Mode)
		}
		return j.Spec.Wall
	}
	makeWS := func(tok, body string) (int, store.Workspace, string) {
		t.Helper()
		code, out := as(t, e, tok, "POST", "/api/v0/workspaces", body)
		var w store.Workspace
		_ = json.Unmarshal([]byte(out), &w)
		return code, w, out
	}

	// The person's Sandbox workspace, and a turn in it.
	code, sb, out := makeWS(token, `{"folder_ref":"`+ref+`","machine":"`+machine+`","mode":"sandbox"}`)
	if code != 201 || sb.Mode != store.ModeSandbox {
		t.Fatalf("the Sandbox workspace: %d %s", code, out)
	}
	boxed := startTurn(t, e, `{"session":"`+e.makeSession(t, sb.ID)+`","agent":"claude","prompt":"boxed"}`)
	if w := wallOf(boxed.Turn); w != queue.WallSandbox {
		t.Fatalf("a Sandbox workspace's turn has wall %q, want sandbox", w)
	}
	btok := tokenOf(t, dir, "boxed")

	// What it makes with no mode is a Sandbox workspace, and so is its turn.
	code, made, out := makeWS(btok, `{"folder_ref":"`+ref+`"}`)
	if code != 201 || made.Mode != store.ModeSandbox {
		t.Fatalf("a Sandbox agent's workspace: %d %s, want mode sandbox", code, out)
	}
	code, out = as(t, e, btok, "POST", "/api/v0/sessions", `{"workspace":"`+made.ID+`"}`)
	var sc SessionCreated
	if code != 201 || json.Unmarshal([]byte(out), &sc) != nil {
		t.Fatalf("session: %d %s", code, out)
	}
	code, out = as(t, e, btok, "POST", "/api/v0/turns", `{"session":"`+sc.Session+`","agent":"claude","prompt":"child"}`)
	var child Started
	if code != 202 || json.Unmarshal([]byte(out), &child) != nil {
		t.Fatalf("the Sandbox agent's turn: %d %s", code, out)
	}
	if w := wallOf(child.Turn); w != queue.WallSandbox {
		t.Fatalf("a turn in a workspace a Sandbox agent made has wall %q, want sandbox", w)
	}
	// Named, Sandbox is made; Copy and Direct are refused.
	if code, w, out := makeWS(btok, `{"folder_ref":"`+ref+`","mode":"sandbox"}`); code != 201 || w.Mode != store.ModeSandbox {
		t.Fatalf("a Sandbox agent naming sandbox: %d %s", code, out)
	}
	for body, want := range map[string]string{
		`{"folder_ref":"` + ref + `","mode":"copy"}`:                                            agentCopyRefused,
		`{"folder_ref":"` + ref + `","mode":"direct"}`:                                          agentDirectRefused,
		`{"folder_ref":"` + ref + `","mode":"direct"}`:                                          agentDirectRefused,
		`{"folders":[{"folder_ref":"` + ref + `"},{"folder_ref":"` + ref + `"}],"mode":"copy"}`: agentCopyRefused,
	} {
		if code, _, out := makeWS(btok, body); code != 403 || !strings.Contains(out, want) {
			t.Errorf("a Sandbox agent's %s: %d %s, want 403 %q", body, code, out, want)
		}
	}
	// Made from its own copy, a workspace is a Sandbox one.
	if code, w, out := makeWS(btok, `{"from":{"workspace":"`+sb.ID+`","checkpoint":"base"}}`); code != 201 || w.Mode != store.ModeSandbox {
		t.Errorf("made from the Sandbox agent's own copy: %d %s", code, out)
	}

	// A Copy agent makes a Copy workspace by default, and may make a Sandbox one.
	plain := e.firstTurn(t, f1, "claude", "plain", true)
	if w := wallOf(plain.Turn); w != queue.WallCopy {
		t.Fatalf("a Copy workspace's turn has wall %q, want copy", w)
	}
	ptok := tokenOf(t, dir, "plain")
	if code, w, out := makeWS(ptok, `{"folder_ref":"`+ref+`"}`); code != 201 || w.Mode != store.ModeCopy {
		t.Errorf("a Copy agent's workspace: %d %s, want mode copy", code, out)
	}
	if code, w, out := makeWS(ptok, `{"folder_ref":"`+ref+`","mode":"sandbox"}`); code != 201 || w.Mode != store.ModeSandbox {
		t.Errorf("a Copy agent's Sandbox workspace: %d %s", code, out)
	}
}
