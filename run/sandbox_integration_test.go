//go:build integration && (darwin || linux)

package run

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/staysup/agentbus/settings"
	"github.com/staysup/agentbus/store"
)

// home_files are copied into a session's own home at the start of each turn.
// A file it does not list stays out (TestCopyGrants* cover the rest of the
// copy's rules).
func TestHomeFilesTurn(t *testing.T) {
	user, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", user)
	if err := os.MkdirAll(filepath.Join(user, ".aws"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(user, ".aws", "config"), []byte("[default]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(user, ".aws", "credentials"), []byte("not granted\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	e, _ := sandboxEngine(t, "home_files = [\"~/.aws/config\"]\n", true, `cat "$HOME/.aws/config" > "$HOME/got.txt"; exit 0`)
	turn, err := e.Start(Request{Harness: "claude", Folder: t.TempDir(), Prompt: "hi"})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	<-turn.Done()
	home := filepath.Join(e.cfg.Homes, turn.Session)
	if b, err := os.ReadFile(filepath.Join(home, "got.txt")); err != nil || string(b) != "[default]\n" {
		t.Fatalf("the turn read %q %v from its home", b, err)
	}
	if _, err := os.Stat(filepath.Join(home, ".aws", "credentials")); err == nil {
		t.Error("a file not listed was copied")
	}
}

// A harness's own home files are written after the home_files grants, so
// where a grant names a path the harness also writes, the harness's file is
// the one the turn reads, though the granted original is newer than it (a
// copy made after it would replace it).
func TestHomeFilesHarnessFileWins(t *testing.T) {
	user, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", user)
	const rel = ".agentbus-shared/config.json"
	src := filepath.Join(user, rel)
	if err := os.MkdirAll(filepath.Dir(src), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(src, []byte("grant\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	later := time.Now().Add(time.Hour)
	if err := os.Chtimes(src, later, later); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), settings.PolicyFile)
	writePerm(t, path, "home_files = [\"~/"+rel+"\"]\n")
	st, err := store.Open(filepath.Join(t.TempDir(), "events.db"))
	if err != nil {
		t.Fatal(err)
	}
	script := `cat "$HOME/` + rel + `" > "$HOME/got.txt"; exit 0`
	e, err := New(Config{Store: st, BaseURL: "http://127.0.0.1:1", Settings: settings.NewFiles(filepath.Dir(path)),
		Homes: filepath.Join(t.TempDir(), "homes"),
		Wire: func(agent, baseURL string, _ Access) (Launch, error) {
			return Launch{Path: "/bin/sh", Args: []string{"-c", script}, HomeFiles: map[string][]byte{rel: []byte("harness\n")}}, nil
		}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { e.StopAll(); st.Close() })
	turn, err := e.Start(Request{Harness: "claude", Folder: t.TempDir(), Prompt: "hi"})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	<-turn.Done()
	home := filepath.Join(e.cfg.Homes, turn.Session)
	if b, err := os.ReadFile(filepath.Join(home, "got.txt")); err != nil || string(b) != "harness\n" {
		t.Fatalf("the turn read %q %v, want the harness's file", b, err)
	}
	if b, err := os.ReadFile(filepath.Join(home, rel)); err != nil || string(b) != "harness\n" {
		t.Fatalf("the home holds %q %v after the turn, want the harness's file", b, err)
	}
}
