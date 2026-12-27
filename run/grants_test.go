package run

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/staysup/agentbus/settings"
)

// The record of what home_files the runner copied into a session's home is
// the runner's, and no turn can write it: a Copy turn can make a new name
// in Homes (srt cannot deny Homes and allow the turn's own home in it), so a
// record kept there could be a link a turn planted to the data folder's
// token, which the runner would read and then write through (found in
// review 2026-12-01). A link planted where the record was kept, for the
// turn's own session or another's, is never read or written, with home_files
// set or not, and the token is as it was.
func TestGrantsRecordNotWhereATurnWrites(t *testing.T) {
	data := t.TempDir()
	homes, made := filepath.Join(t.TempDir(), "homes"), filepath.Join(data, "homes-made")
	token := filepath.Join(data, "token")
	if err := os.WriteFile(token, []byte("secret\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	user := t.TempDir()
	t.Setenv("HOME", user)
	if err := os.WriteFile(filepath.Join(user, ".gitconfig"), []byte("[user]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	e := &Engine{cfg: Config{Homes: homes, HomesMade: made, Logf: func(string, ...any) {}}}
	env := []string{"PATH=/bin", "HOME=/home/runner"}
	for _, s := range []string{"s_a", "s_b"} {
		if _, _, err := e.home(s, true, hn("claude"), env); err != nil {
			t.Fatal(err)
		}
	}
	// The turn of s_a plants a link for its own session and for s_b.
	for _, s := range []string{"s_a", "s_b"} {
		if err := os.Symlink(token, filepath.Join(homes, s+".grants")); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []struct {
		session string
		grants  []string
	}{{"s_a", nil}, {"s_b", nil}, {"s_a", []string{"~/.gitconfig"}}, {"s_b", []string{"~/.gitconfig"}}, {"s_a", nil}} {
		if why := e.copyHomeFiles(settings.Policy{HomeFiles: c.grants}, c.session, true, nil); why != "" {
			t.Fatalf("%s %q: %s", c.session, c.grants, why)
		}
		if b, err := os.ReadFile(token); err != nil || string(b) != "secret\n" {
			t.Fatalf("%s %q: the token was written through a planted link: %q %v", c.session, c.grants, b, err)
		}
	}
	// The record works where it is: a grant taken away leaves s_b's home.
	if _, err := os.Lstat(filepath.Join(homes, "s_b", ".gitconfig")); err != nil {
		t.Fatalf("the grant was not copied: %v", err)
	}
	if why := e.copyHomeFiles(settings.Policy{}, "s_b", true, nil); why != "" {
		t.Fatal(why)
	}
	if _, err := os.Lstat(filepath.Join(homes, "s_b", ".gitconfig")); !os.IsNotExist(err) {
		t.Fatalf("a grant taken away stayed in the home: %v", err)
	}
}

// A record that is a link, or anything but a regular file, was not made by
// the runner: its home is refused and removed as one with no record is, and
// nothing is read or written through it.
func TestGrantsRecordALinkRefusesTheHome(t *testing.T) {
	data := t.TempDir()
	homes, made := filepath.Join(t.TempDir(), "homes"), filepath.Join(data, "homes-made")
	token := filepath.Join(data, "token")
	if err := os.WriteFile(token, []byte("secret\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", t.TempDir())
	e := &Engine{cfg: Config{Homes: homes, HomesMade: made, Logf: func(string, ...any) {}}}
	env := []string{"PATH=/bin", "HOME=/home/runner"}
	for _, plant := range []func(p string) error{
		func(p string) error { return os.Symlink(token, p) },
		func(p string) error { return os.Mkdir(p, 0o700) },
	} {
		if _, _, err := e.home("s_a", true, hn("claude"), env); err != nil {
			t.Fatal(err)
		}
		rec := filepath.Join(made, "s_a")
		if err := os.Remove(rec); err != nil {
			t.Fatal(err)
		}
		if err := plant(rec); err != nil {
			t.Fatal(err)
		}
		if why := e.copyHomeFiles(settings.Policy{}, "s_a", true, nil); why != "" {
			t.Fatal(why)
		}
		if _, ok := e.ownHome("s_a"); ok {
			t.Fatal("a home whose record is not a file was used")
		}
		if _, err := os.Lstat(filepath.Join(homes, "s_a")); !os.IsNotExist(err) {
			t.Fatalf("the refused home stayed: %v", err)
		}
		if b, err := os.ReadFile(token); err != nil || string(b) != "secret\n" {
			t.Fatalf("the token: %q %v", b, err)
		}
	}
}
