package settings

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// load reads the policy at path as a turn does: from the file store of its
// folder, then its folders resolved with home.
func load(path, home string) (Policy, error) {
	p, _, err := NewFiles(filepath.Dir(path)).Policy()
	if err != nil {
		return Policy{}, err
	}
	return p.Resolve(home)
}

// samePolicy says p and q have the same limits and history budget.
func samePolicy(p, q Policy) bool {
	l, m := p.Limits, q.Limits
	return *l.MaxCostUSDPerTree == *m.MaxCostUSDPerTree &&
		p.HistoryBudget() == q.HistoryBudget()
}

func writePerm(t *testing.T, path, s string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(s), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestReadPolicy(t *testing.T) {
	dir, home := t.TempDir(), t.TempDir()
	if err := os.MkdirAll(filepath.Join(home, "notes", "a"), 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, PolicyFile)

	// A missing file is empty lists and every default.
	def := DefaultPolicy()
	if p, err := load(path, home); err != nil || !slices.Equal(p.Allow, def.Allow) || !slices.Equal(p.Forbid, def.Forbid) || !samePolicy(p, def) {
		t.Fatalf("missing file: %+v %v", p, err)
	}
	if *def.Limits.MaxCostUSDPerTree != 0 || def.HistoryBudget() != 0.4 {
		t.Fatalf("defaults: %+v", def.Limits)
	}
	if !slices.Equal(def.Allow, []string{"*", "tool:*"}) || def.Forbid == nil || len(def.Forbid) != 0 {
		t.Fatalf("default rules: allow %v forbid %v", def.Allow, def.Forbid)
	}
	// The starter parses and writes out every default.
	writePerm(t, path, PolicyStarter)
	if p, err := load(path, home); err != nil || !slices.Equal(p.Allow, def.Allow) || !slices.Equal(p.Forbid, def.Forbid) || !samePolicy(p, def) {
		t.Fatalf("starter: %+v %v", p, err)
	}
	// An older file, with the lists only, keeps its lists and gets the
	// defaults for the rest; a file may set any one value alone.
	writePerm(t, path, "allow = [\"go test\"]\n")
	if p, err := load(path, home); err != nil || !slices.Equal(p.Allow, []string{"go test"}) || !samePolicy(p, def) {
		t.Fatalf("older file: %+v %v", p, err)
	}
	writePerm(t, path, "[limits]\nmax_cost_usd_per_tree = 0.25\n[agent_api]\napply = true\n")
	if p, err := load(path, home); err != nil || *p.Limits.MaxCostUSDPerTree != 0.25 {
		t.Fatalf("set values: %+v %v", p, err)
	}
	// Commands and comments.
	writePerm(t, path, "allow = [\"go test\", 'make test']\n"+
		"forbid = [\n  \"git push\", # a comment\n]\n")
	p, err := load(path, home)
	if err != nil {
		t.Fatal(err)
	}
	// A colon in an argument is fine: the rule ends at the last ":*".
	writePerm(t, path, "allow = [\"curl http://localhost:3000/health\"]\n")
	if q, err := load(path, home); err != nil || !slices.Equal(q.Allow, []string{"curl http://localhost:3000/health"}) {
		t.Errorf("a colon in an argument: %+v %v", q, err)
	}
	if !slices.Equal(p.Allow, []string{"go test", "make test"}) || !slices.Equal(p.Forbid, []string{"git push"}) {
		t.Errorf("commands %+v", p)
	}

	for _, tc := range []struct{ name, file, want string }{
		{"syntax", "allow = [\"go test\"]\n\nforbid = git push\n", "line 3"},
		{"wrong type", "allow = \"go test\"\n", "a value has the wrong type"},
		{"not strings", "allow = [1]\n", "a value has the wrong type"},
		{"unknown key", "allowed = [\"go test\"]\n", `unknown key "allowed"`},
		{"a table", "[allow]\nx = 1\n", "lists of strings"},
		{"empty command", "allow = [\" \"]\n", `allow entry " " is empty`},
		{"a flag as a command", "forbid = [\"--dangerously-skip-permissions\"]\n", "starts with -"},
		{"comma", "allow = [\"go test,Edit\"]\n", "comma or a parenthesis"},
		{"parenthesis", "forbid = [\"x)\"]\n", "comma or a parenthesis"},
		{"padded", "allow = [\"go test \"]\n", "starts or ends with a space"},
		{"rule syntax in a command", "allow = [\"go test:*\"]\n", "has a star"},
		{"two spaces", "allow = [\"go  test\"]\n", "two spaces in a row"},
		{"tab", "allow = [\"go\\ttest\"]\n", "control character"},
		{"limit infinite", "[limits]\nmax_cost_usd_per_tree = inf\n", "max_cost_usd_per_tree must be 0"},
		{"limit nan", "[limits]\nmax_cost_usd_per_tree = nan\n", "max_cost_usd_per_tree must be 0"},
		{"limit positive infinity", "[limits]\nmax_cost_usd_per_tree = +inf\n", "max_cost_usd_per_tree must be 0"},
		{"limit negative", "[limits]\nmax_cost_usd_per_tree = -1.0\n", "max_cost_usd_per_tree must be 0"},
		{"limit not a number", "[limits]\nmax_cost_usd_per_tree = \"10\"\n", "wrong type"},
		{"history budget out of range", "[context]\nhistory_budget = 2.0\n", "history_budget must be above 0"},
		{"cost negative", "[limits]\nmax_cost_usd_per_tree = -0.5\n", "max_cost_usd_per_tree must be 0"},
		{"unknown limit", "[limits]\nmax_rounds = 2\n", `unknown key "limits.max_rounds"`},
		{"unknown switch", "[agent_api]\nwrite_permissions = true\n", `unknown key "agent_api.write_permissions"`},
	} {
		writePerm(t, path, tc.file)
		p, err := load(path, home)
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
	if _, err := load(path, home); err == nil || !strings.Contains(err.Error(), "link to a file that does not exist") {
		t.Errorf("a dangling link: %v", err)
	}
	// Something there that is not a readable file.
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := load(path, home); err == nil {
		t.Error("a folder in the file's place was read as empty lists")
	}
}

// home_files: empty by default, entries only under ~, written back by
// FormatPolicy.
func TestHomeFilesPolicy(t *testing.T) {
	if p := DefaultPolicy(); p.HomeFiles == nil || len(p.HomeFiles) != 0 {
		t.Fatalf("default home_files: %v", p.HomeFiles)
	}
	p, err := ParsePolicy([]byte("home_files = [\"~/.aws/config\"]\n"))
	if err != nil || len(p.HomeFiles) != 1 {
		t.Fatalf("home_files: %v %v", p.HomeFiles, err)
	}
	if back, err := ParsePolicy(FormatPolicy(p)); err != nil || len(back.HomeFiles) != 1 || back.HomeFiles[0] != "~/.aws/config" {
		t.Errorf("FormatPolicy lost home_files: %v %v", back.HomeFiles, err)
	}
	for _, bad := range []string{`"/etc/passwd"`, `"~/../x"`, `"~/"`, `"~"`} {
		if _, err := ParsePolicy([]byte("home_files = [" + bad + "]\n")); err == nil || !strings.Contains(err.Error(), "home_files") {
			t.Errorf("%s: %v, want a refusal naming home_files", bad, err)
		}
		if _, err := DecodePolicy([]byte(`{"home_files":[` + bad + `]}`)); err == nil || !strings.Contains(err.Error(), "home_files") {
			t.Errorf("JSON %s: %v, want a refusal naming home_files", bad, err)
		}
		// The old [sandbox] read name reads as home_files, and is refused as it.
		if _, err := ParsePolicy([]byte("[sandbox]\nread = [" + bad + "]\n")); err == nil || !strings.Contains(err.Error(), "home_files") {
			t.Errorf("old %s: %v, want a refusal naming home_files", bad, err)
		}
		if _, err := DecodePolicy([]byte(`{"sandbox":{"read":[` + bad + `]}}`)); err == nil || !strings.Contains(err.Error(), "home_files") {
			t.Errorf("old JSON %s: %v, want a refusal naming home_files", bad, err)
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

// TestA16AbsentForbidIsDefault: a forbid left out is the default list, and an
// empty one stays empty, whatever allow holds. fill() no longer puts
// tool:subagent back into a forbid the person sent.
func TestA16AbsentForbidIsDefault(t *testing.T) {
	p, err := DecodePolicy([]byte(`{"allow":["*","tool:*","tool:subagent"]}`))
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(p.Forbid, defaultForbid) {
		t.Errorf("forbid left out = %v, want the default %v", p.Forbid, defaultForbid)
	}
	p, err = DecodePolicy([]byte(`{"forbid":[]}`))
	if err != nil {
		t.Fatal(err)
	}
	if p.Forbid == nil || len(p.Forbid) != 0 {
		t.Errorf("an empty forbid = %v, want it empty", p.Forbid)
	}
	d, err := OpenDB(filepath.Join(t.TempDir(), DBFile), fixedNow)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if _, _, err := d.SetPolicy(p, Any); err != nil {
		t.Fatal(err)
	}
	if got, _, err := d.Policy(); err != nil || len(got.Forbid) != 0 {
		t.Errorf("an empty forbid read back = %v %v, want it empty", got.Forbid, err)
	}
}

// TestIsolationRetired: the isolation setting retired in 0.6.12, with every
// value it had ("none" was retired before it). Wherever an older build's
// value is read (a PUT, a PATCH, the database, a permissions.toml, a server's
// reply, the rules a turn took), the key is left out and every other key
// reads as it was stored.
func TestIsolationRetired(t *testing.T) {
	// A body or a file that still sends a retired key is refused, as any
	// unknown key is: no code reads an older release's shape (his rule,
	// 2026-12-17). commands (0.5), unlisted (0.6.5) and the 0.5 switches
	// among them.
	for _, b := range []string{`{"isolation":"git","forbid":["git push"]}`, `{"commands":false}`, `{"unlisted":"refuse"}`,
		`{"subagents":true}`, `{"agent_api":{"tools":false}}`, `{"edit":"none"}`, `{"sandbox":{"read":["~/.aws/config"]}}`} {
		if _, err := DecodePolicy([]byte(b)); err == nil {
			t.Errorf("PUT %s was taken", b)
		}
		if _, err := DecodePolicyChange([]byte(b)); err == nil {
			t.Errorf("PATCH %s was taken", b)
		}
	}
	for _, f := range []string{"isolation = \"git\"\n", "commands = false\n", "unlisted = \"ask\"\n", "subagents = false\n",
		"[agent_api]\ntools = false\n", "[sandbox]\nread = [\"~/.aws/config\"]\n"} {
		if _, err := ParsePolicy([]byte(f)); err == nil || !strings.Contains(err.Error(), "unknown key") {
			t.Errorf("a file with %q: %v, want unknown key", f, err)
		}
	}
	// A row an older build stored is read with the key left out: the
	// stored policy is read over the defaults, which have no such key.
	dir := t.TempDir()
	d, err := OpenDB(filepath.Join(dir, DBFile), fixedNow)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if _, err := d.db.Exec(`INSERT INTO settings(name, value, updated) VALUES ('permissions', '{"isolation":"git","forbid":["git push"]}', 'x')`); err != nil {
		t.Fatal(err)
	}
	p, _, err := d.Policy()
	if err != nil || !slices.Equal(p.Forbid, []string{"git push"}) {
		t.Fatalf("stored isolation: forbid %v %v, want the stored forbid", p.Forbid, err)
	}
	// A PATCH of another key still works on it.
	if _, _, err := d.ChangePolicy(Policy{Ask: []string{"deploy"}}, Any); err != nil {
		t.Errorf("a PATCH beside a stored isolation: %v", err)
	}
	// A server older than this runner sends the key in its JSON.
	var rs RunnerSettings
	if err := json.Unmarshal([]byte(`{"permissions":{"isolation":"git","forbid":["git push"]}}`), &rs); err != nil {
		t.Fatal(err)
	}
	if snap, err := FromRunner(rs); err != nil || !slices.Equal(snap.Policy.Forbid, []string{"git push"}) {
		t.Errorf("a server's isolation: %v %v, want the forbid it sent", snap.Policy.Forbid, err)
	}
	// The rules a turn took under an older build.
	if _, err := d.db.Exec(`INSERT INTO rules(version, policy, kept) VALUES ('v_old', '{"isolation":"git","forbid":["git push"]}', 'x')`); err != nil {
		t.Fatal(err)
	}
	if kept, found, err := d.Rules("v_old"); err != nil || !found || !slices.Equal(kept.Forbid, []string{"git push"}) {
		t.Errorf("kept rules: %v %v %v, want the kept forbid", kept.Forbid, found, err)
	}
	// Nothing this build writes names it.
	if strings.Contains(string(FormatPolicy(p)), "isolation") {
		t.Error("the starter layout still names isolation")
	}
	if out, _ := json.Marshal(p); strings.Contains(string(out), "isolation") {
		t.Errorf("a policy's JSON still names isolation: %s", out)
	}
}

// TestA17StarterSaysOnlyWhatHolds: the starter text no longer claims the
// gateway decides every turn's commands, nor that "none" is the folder
// itself, and the unknown-key error points at no README.
func TestA17StarterSaysOnlyWhatHolds(t *testing.T) {
	for _, stale := range []string{"none", "for claude\nand codex alike", "decides every shell command", "max_depth", "max_jobs_per", "README"} {
		if strings.Contains(PolicyStarter, stale) {
			t.Errorf("the starter still says %q", stale)
		}
	}
	if _, err := ParsePolicy([]byte("allowed = []\n")); err == nil || strings.Contains(err.Error(), "README") {
		t.Errorf("the unknown-key error: %v", err)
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

// [limits] max_minutes_per_agent_turn: 180 minutes when left out, written
// out in the policy, the person's own value read, 0 off, and a value out of
// range refused with words that name the key (#487).
func TestAgentTurnLimitPolicy(t *testing.T) {
	def := DefaultPolicy()
	if def.Limits.MaxMinutesPerAgentTurn == nil || *def.Limits.MaxMinutesPerAgentTurn != 180 || def.AgentTurnLimit() != 180*60 {
		t.Fatalf("default: %v, limit %d", def.Limits.MaxMinutesPerAgentTurn, def.AgentTurnLimit())
	}
	if !strings.Contains(string(FormatPolicy(def)), "\nmax_minutes_per_agent_turn = 180 ") {
		t.Fatalf("the policy does not show the default:\n%s", FormatPolicy(def))
	}
	dir, home := t.TempDir(), t.TempDir()
	path := filepath.Join(dir, PolicyFile)
	for _, tc := range []struct {
		value string
		want  int64
	}{{"45", 45 * 60}, {"0", 0}} {
		writePerm(t, path, "[limits]\nmax_minutes_per_agent_turn = "+tc.value+"\n")
		if p, err := load(path, home); err != nil || p.AgentTurnLimit() != tc.want {
			t.Fatalf("max_minutes_per_agent_turn = %s: %d %v, want %d", tc.value, p.AgentTurnLimit(), err, tc.want)
		}
	}
	for _, bad := range []int{-1, 7*24*60 + 1} {
		p := DefaultPolicy()
		p.Limits.MaxMinutesPerAgentTurn = &bad
		if err := p.Check(); err == nil || !strings.Contains(err.Error(), "max_minutes_per_agent_turn") {
			t.Fatalf("max_minutes_per_agent_turn = %d: %v, want refused", bad, err)
		}
	}
}
