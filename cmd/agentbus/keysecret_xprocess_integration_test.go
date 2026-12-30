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
	x.sharesAll()
	release := filepath.Join(t.TempDir(), "release")
	x.setAgentEnv("ABTEST_FAKE_WAIT="+release, "ABTEST_FAKE_WAIT_PROMPT=hold", `ABTEST_FAKE_STDOUT={"type":"result","session_id":"rot","result":"done"}`)
	x.addRunner("far", t.TempDir())
	f := x.folders()[0]
	session, _ := sessionIn(t, x, f)
	agent := saveAgentOf(t, x, "Worker", "narrow")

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

	// A turn the parent asked for runs across the replace.
	held := startAs(t, x, parent.Key, session, agent, "hold")
	waitFor(t, "the held turn to run", func() bool { return x.turnState(held.Turn) == queue.TurnWorking })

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

	if err := os.WriteFile(release, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the held turn ended", func() bool { return x.turnState(held.Turn) == queue.TurnCompleted })

	// The first key too: what the test asks with from here on.
	var root struct{ ID, Key string }
	first := x.tok
	if code, raw := doAs(t, x, first, "GET", "/api/v0/keys/me", nil); code != http.StatusOK || json.Unmarshal(raw, &root) != nil {
		t.Fatalf("the first key: %d", code)
	}
	if code, raw := doAs(t, x, first, "POST", "/api/v0/keys/"+root.ID+"/secret", nil); code != http.StatusOK || json.Unmarshal(raw, &root) != nil || root.Key == "" {
		t.Fatalf("replace the first key's secret: %d", code)
	}
	x.tok = root.Key
	if code, _ := doAs(t, x, first, "GET", "/api/v0/keys/me", nil); code != http.StatusUnauthorized {
		t.Fatalf("the first key's old secret: %d, want 401", code)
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
					if bytes.Contains(b, []byte(root.Key)) || bytes.Contains(b, []byte(parent.Key)) || bytes.Contains(b, []byte(rotated.Key)) {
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
	// The same after control's restart.
	for name, c := range map[string]struct {
		tok  string
		want int
	}{"parent's old": {parent.Key, 401}, "parent's new": {rotated.Key, 200}, "the first key's old": {first, 401}, "the first key's new": {root.Key, 200}, "the child's": {child.Key, 200}} {
		if code, _ := doAs(t, x, c.tok, "GET", "/api/v0/keys/me", nil); code != c.want {
			t.Errorf("%s secret after a restart: %d, want %d", name, code, c.want)
		}
	}
	if log := x.logText(); !strings.Contains(log, "no longer works") {
		t.Error("control's start does not say the token file's key no longer works")
	}
}
