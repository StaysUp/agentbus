//go:build integration

package main

import (
	"bytes"
	"encoding/json"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/queue"
)

// Across control and a separate runner process: replacing a parent key's
// secret refuses the old secret at once, lets the new secret work, keeps a
// key below it (and its agent's turn on the separate runner) working, records
// key.secret_replaced with who asked, and never writes either secret to the
// record or any file on either machine.
func TestXProcReplaceKeySecret(t *testing.T) {
	t.Parallel()
	x := startServerEnv(t, nil, "claude")
	x.setAgentEnv(`ABTEST_FAKE_STDOUT={"type":"result","session_id":"rot","result":"done"}`)
	x.addRunner("far", t.TempDir())
	f := x.folders()[0]
	session, _ := sessionIn(t, x, f)
	agent := saveAgentOf(t, x, "Worker", "boxed")

	// Parent key -> child key.
	code, raw := x.post("/api/v0/keys", map[string]any{"name": "parent"})
	var parent struct{ ID, Name, Key string }
	if code != http.StatusCreated || json.Unmarshal(raw, &parent) != nil || parent.Key == "" {
		t.Fatalf("create parent: %d %s", code, raw)
	}
	code, raw = doAs(t, x, parent.Key, "POST", "/api/v0/keys", map[string]any{"name": "child"})
	var child struct{ ID, Key string }
	if code != http.StatusCreated || json.Unmarshal(raw, &child) != nil || child.Key == "" {
		t.Fatalf("create child: %d %s", code, raw)
	}

	// Replace parent's secret.
	code, raw = doAs(t, x, parent.Key, "POST", "/api/v0/keys/"+parent.ID+"/secret", nil)
	var rotated struct {
		ID   string
		Name string
		Key  string
	}
	if code != http.StatusOK || json.Unmarshal(raw, &rotated) != nil || rotated.Key == "" || rotated.Key == parent.Key {
		t.Fatalf("replace parent secret: %d %s", code, raw)
	}
	if rotated.ID != parent.ID || rotated.Name != parent.Name {
		t.Fatalf("parent identity changed: %+v vs %+v", rotated, parent)
	}

	// Old secret is refused; new secret works.
	if code, _ := doAs(t, x, parent.Key, "GET", "/api/v0/keys/me", nil); code != http.StatusUnauthorized {
		t.Fatalf("old parent secret still accepted: %d, want 401", code)
	}
	if code, raw := doAs(t, x, rotated.Key, "GET", "/api/v0/keys/me", nil); code != http.StatusOK {
		t.Fatalf("new parent secret refused: %d %s", code, raw)
	}

	// Child key still starts and completes a turn on the separate runner.
	st := startAs(t, x, child.Key, session, agent, "hello")
	waitFor(t, "the child turn ended", func() bool { return x.turnState(st.Turn) == queue.TurnCompleted })

	// Record holds key.secret_replaced with no secret in any file on either machine.
	var saw bool
	for _, ev := range x.onControl(event.KeySecretReplaced) {
		if ev.KeyID == parent.ID && ev.KeyName == parent.Name && ev.By != nil && ev.By.KeyID == parent.ID {
			saw = true
		}
	}
	if !saw {
		t.Fatal("control record has no key.secret_replaced for parent")
	}
	x.whileStopped(func() {
		for _, home := range []string{x.serverHome, x.runnerHomes["far"]} {
			_ = filepath.WalkDir(home, func(p string, d fs.DirEntry, err error) error {
				if err != nil || d.IsDir() {
					return nil
				}
				if b, err := os.ReadFile(p); err == nil {
					if bytes.Contains(b, []byte(parent.Key)) || bytes.Contains(b, []byte(rotated.Key)) {
						t.Errorf("%s holds a key secret", p)
					}
					if strings.Contains(filepath.Base(p), "events") && bytes.Contains(b, []byte(child.Key)) {
						t.Errorf("%s holds the child key secret", p)
					}
				}
				return nil
			})
		}
	})
}
