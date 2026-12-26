package settings

import (
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
)

// load reads the policy at path as a turn does: from the file store of its
// folder.
func load(path string) (Policy, error) {
	p, _, err := NewFiles(filepath.Dir(path)).Policy()
	if err != nil {
		return Policy{}, err
	}
	return p, nil
}

// samePolicy says p and q have the same history budget and put-away minutes.
func samePolicy(p, q Policy) bool {
	return p.HistoryBudget() == q.HistoryBudget() &&
		*p.Workspaces.PutAwayAfterMinutes == *q.Workspaces.PutAwayAfterMinutes
}

func writePerm(t *testing.T, path, s string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(s), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestReadPolicy(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, PolicyFile)

	// A missing file is empty lists and every default.
	def := DefaultPolicy()
	if p, err := load(path); err != nil || !samePolicy(p, def) {
		t.Fatalf("missing file: %+v %v", p, err)
	}
	if *def.Workspaces.PutAwayAfterMinutes != 30 || def.HistoryBudget() != 0.4 {
		t.Fatalf("defaults: %+v", def)
	}
	// A file may set any one value alone, with comments.
	writePerm(t, path, "[context]\nhistory_budget = 0.25 # a comment\n")
	if p, err := load(path); err != nil || p.HistoryBudget() != 0.25 || *p.Workspaces.PutAwayAfterMinutes != 30 {
		t.Fatalf("set values: %+v %v", p, err)
	}

	for _, tc := range []struct{ name, file, want string }{
		{"syntax", "home_files = []\n\n[context]\nhistory_budget = half\n", "line 4"},
		{"wrong type", "home_files = \"~/.gitconfig\"\n", "a value has the wrong type"},
		{"not strings", "home_files = [1]\n", "a value has the wrong type"},
		{"unknown key", "allowed = [\"go test\"]\n", `unknown key "allowed"`},
		{"a retired list", "forbid = [\"git push\"]\n", `unknown key "forbid"`},
		{"history budget out of range", "[context]\nhistory_budget = 2.0\n", "history_budget must be above 0"},
		{"a cost cap", "[limits]\nmax_cost_usd_per_tree = 1.0\n", `unknown key "limits`},
		{"idle days", "[workspaces]\narchive_idle_days = 7\n", `unknown key "workspaces.archive_idle_days"`},
		{"a retired switch", "[agent_api]\napply = true\n", `unknown key "agent_api`},
	} {
		writePerm(t, path, tc.file)
		p, err := load(path)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %+v %v, want an error with %q", tc.name, p, err, tc.want)
		}
	}
	// A link to a file that is gone is not a missing file.
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(dir, "gone.toml"), path); err != nil {
		t.Fatal(err)
	}
	if _, err := load(path); err == nil || !strings.Contains(err.Error(), "link to a file that does not exist") {
		t.Errorf("a dangling link: %v", err)
	}
	// Something there that is not a readable file.
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := load(path); err == nil {
		t.Error("a folder in the file's place was read as empty lists")
	}
}

// home_files: empty by default, entries only under ~.
func TestHomeFilesPolicy(t *testing.T) {
	if p := DefaultPolicy(); p.HomeFiles == nil || len(p.HomeFiles) != 0 {
		t.Fatalf("default home_files: %v", p.HomeFiles)
	}
	p, err := ParsePolicy([]byte("home_files = [\"~/.aws/config\"]\n"))
	if err != nil || len(p.HomeFiles) != 1 {
		t.Fatalf("home_files: %v %v", p.HomeFiles, err)
	}
	for _, bad := range []string{`"/etc/passwd"`, `"~/../x"`, `"~/"`, `"~"`} {
		if _, err := ParsePolicy([]byte("home_files = [" + bad + "]\n")); err == nil || !strings.Contains(err.Error(), "home_files") {
			t.Errorf("%s: %v, want a refusal naming home_files", bad, err)
		}
	}
}

// A vendor sign-in file is refused in home_files, in words that say why,
// however it is written; the usual config list holds none.
func TestHomeFilesSignInRefused(t *testing.T) {
	for _, f := range []string{"~/.claude/.credentials.json", "~/.codex/auth.json", "~/.codex//auth.json", "~/.codex/./auth.json",
		"~/.gemini/antigravity-cli/antigravity-oauth-token", "~/.gemini/oauth_creds.json", "~/.claude/.claude.json",
		"~/.local/share/opencode/auth.json", "~/.local/share/opencode/opencode.db", "~/xdg/opencode/auth.json"} {
		_, err := ParsePolicy([]byte("home_files = [" + strconv.Quote(f) + "]\n"))
		if err == nil || !strings.Contains(err.Error(), "sign-ins stay with control") {
			t.Errorf("%s: %v, want a refusal", f, err)
		}
	}
	for _, f := range UsualHomeFiles {
		if SignInFile(f) != "" {
			t.Errorf("the usual list holds the sign-in %s", f)
		}
		if _, err := ParsePolicy([]byte("home_files = [" + strconv.Quote(f) + "]\n")); err != nil {
			t.Errorf("%s: %v", f, err)
		}
	}
}

// TestA12PutAwaySaysCopy: the put-away doc line says "copy", not the old
// "sandbox workspace": it covers Copy sessions too.
func TestA12PutAwaySaysCopy(t *testing.T) {
	f, ok := reflect.TypeOf(Workspaces{}).FieldByName("PutAwayAfterMinutes")
	if !ok {
		t.Fatal("no PutAwayAfterMinutes")
	}
	doc := f.Tag.Get("doc")
	if strings.Contains(doc, "sandbox workspace") || !strings.Contains(doc, "copy") {
		t.Errorf("put_away_after_minutes doc = %q", doc)
	}
}
