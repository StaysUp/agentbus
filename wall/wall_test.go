package wall

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"testing"
)

// This build builds the Copy and Sandbox walls and no other.
func TestBuildsCopyOnly(t *testing.T) {
	if !Builds(Copy) || !Builds(Sandbox) {
		t.Fatal("Builds(copy) or Builds(sandbox) is false")
	}
	for _, l := range []string{"read_only", ""} {
		if Builds(l) {
			t.Fatalf("Builds(%q)", l)
		}
	}
	if !strings.Contains(NotInstalled, Package+"@"+Version) {
		t.Fatalf("the install hint does not pin the version: %s", NotInstalled)
	}
}

// A Copy wall is a deny-list with no network filter: writes anywhere but the
// denied folders, reads anywhere but the hidden files, no allowedDomains (so
// srt sets no network rule), every Unix socket open.
func TestCopySettings(t *testing.T) {
	dir := t.TempDir()
	if d, err := filepath.EvalSymlinks(dir); err == nil {
		dir = d
	}
	mine, data := filepath.Join(dir, "mine"), filepath.Join(dir, "data")
	set, err := Spec{Level: Copy, Dir: filepath.Join(dir, "copy"), Deny: []string{mine, data},
		Hide: []string{filepath.Join(dir, "login.json")}}.Settings()
	if err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(set)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"allowPty":true,"filesystem":{"allowRead":[],"allowWrite":["/"],"denyRead":["` + dir + `/login.json"],"denyWrite":["` + mine + `","` + data + `"]},` +
		`"network":{"allowAllUnixSockets":true,"allowLocalBinding":true,"allowMachLookup":["com.apple.trustd.agent"],"deniedDomains":[]}}`
	if string(b) != want {
		t.Fatalf("settings:\n%s\nwant\n%s", b, want)
	}
	if strings.Contains(string(b), "allowedDomains") {
		t.Fatal("a Copy wall names allowedDomains, so srt would filter its network")
	}
}

// AgentBus's own folder (its data folder) that holds the copy or a kept
// folder is denied around them: every entry but the way to them, so the turn
// still writes its own folders and nothing else of it (it holds the other
// sessions' copies, the copies' state, the store and the keys). The session's
// cache is beside the copies, so no copy's state is on the way.
func TestDeniedCarvesAroundKept(t *testing.T) {
	data := realTemp(t)
	for _, p := range []string{"sessions/ws_a", "sessions/.caches/ws_a", "sessions/.caches/ws_b", "sessions/.isolation/ws_a/checkpoints", "sessions/ws_b", "homes/s_a", "homes/s_b"} {
		if err := os.MkdirAll(filepath.Join(data, p), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(data, "events.db"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	other := realTemp(t)
	s := Spec{Level: Copy, Dir: filepath.Join(data, "sessions/ws_a"),
		Keep: []string{filepath.Join(data, "sessions/.caches/ws_a"), filepath.Join(data, "homes/s_a")},
		Deny: []string{other, filepath.Join(data, "token")}, Own: []string{data}}
	got, err := s.Denied()
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"events.db", "homes/s_b", "sessions/.caches/ws_b", "sessions/.isolation", "sessions/ws_b", "token"}
	for i, w := range want {
		want[i] = filepath.Join(data, w)
	}
	want = append(want, other)
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Fatalf("denied:\n%q\nwant\n%q", got, want)
	}
	// The copy is the whole folder: nothing of it is left to deny.
	if d, err := (Spec{Dir: data, Own: []string{data}}).Denied(); err != nil || len(d) != 0 {
		t.Fatalf("an own folder that is the copy: %q %v", d, err)
	}
}

// With the copy and its cache beside the data folder (a copy opened from
// 0.6.9 on), the data folder holds no kept folder, so it is denied whole and
// a turn makes no new file in it; the copies folder is carved around the
// turn's own copy and cache, its records denied.
func TestDataFolderDeniedWholeForANewCopy(t *testing.T) {
	root := realTemp(t)
	data, copies := filepath.Join(root, "agentbus"), filepath.Join(root, "agentbus-copies")
	for _, p := range []string{filepath.Join(data, "sessions", "ws_old"), filepath.Join(copies, "ws_a"), filepath.Join(copies, ".caches", "ws_a"), filepath.Join(copies, ".isolation", "ws_a"), filepath.Join(copies, "ws_b")} {
		if err := os.MkdirAll(p, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	got, err := Spec{Dir: filepath.Join(copies, "ws_a"), Keep: []string{filepath.Join(copies, ".caches", "ws_a"), realTemp(t)}, Own: []string{data, copies}}.Denied()
	if err != nil {
		t.Fatal(err)
	}
	want := []string{data, filepath.Join(copies, ".isolation"), filepath.Join(copies, "ws_b")}
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Fatalf("denied:\n%q\nwant\n%q", got, want)
	}
}

// The settings srt gets deny and hide AgentBus's data folder whole: the
// owner's token in it was readable from a Copy turn, whose network is open,
// and a file made there after the wall is built, such as open.html's sign-in
// code, must be covered too (found 2026-11-30, and in review).
func TestCopySettingsHideTheDataFolderWhole(t *testing.T) {
	root := realTemp(t)
	data, copies := filepath.Join(root, "agentbus"), filepath.Join(root, "agentbus-copies")
	for _, d := range []string{data, filepath.Join(copies, ".homes", "s_a")} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	set, err := Spec{Level: Copy, Dir: filepath.Join(copies, "ws_a"), Keep: []string{filepath.Join(copies, ".homes", "s_a")},
		Own: []string{copies}, Data: data, Read: []string{filepath.Join(copies, ".bin")}}.Settings()
	if err != nil {
		t.Fatal(err)
	}
	fs := set["filesystem"].(map[string]any)
	if hidden := fs["denyRead"].([]string); !slices.Contains(hidden, data) {
		t.Fatalf("denyRead %q: the data folder, and its token, can be read", hidden)
	}
	if denied := fs["denyWrite"].([]string); !slices.Contains(denied, data) {
		t.Fatalf("denyWrite %q: the data folder can be written", denied)
	}
}

// The copies folder is hidden from a turn's reads, carved like its writes:
// the other sessions' homes and copies and the copies' records are
// unreadable, while the turn's own copy, cache and home and the API client's
// folder (Read) are not. Read opens reads only: the API client's folder stays
// denied to writes. The data folder is hidden whole.
func TestHiddenCarvesAroundTheTurnsOwn(t *testing.T) {
	root := realTemp(t)
	data, copies := filepath.Join(root, "agentbus"), filepath.Join(root, "agentbus-copies")
	for _, p := range []string{"agentbus/subscriptions", "agentbus-copies/.bin", "agentbus-copies/.homes/s_a", "agentbus-copies/.homes/s_b",
		"agentbus-copies/ws_a", "agentbus-copies/.caches/ws_a", "agentbus-copies/.isolation/ws_a", "agentbus-copies/ws_b"} {
		if err := os.MkdirAll(filepath.Join(root, p), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for _, f := range []string{"agentbus/token", "agentbus/subscriptions/claude.json", "agentbus-copies/.bin/agentbus-api"} {
		if err := os.WriteFile(filepath.Join(root, f), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	login := filepath.Join(realTemp(t), ".credentials.json")
	bin := filepath.Join(copies, ".bin")
	s := Spec{Dir: filepath.Join(copies, "ws_a"), Keep: []string{filepath.Join(copies, ".caches/ws_a"), filepath.Join(copies, ".homes/s_a")},
		Own: []string{copies}, Data: data, Read: []string{bin}, Hide: []string{login}}
	got, err := s.Hidden()
	if err != nil {
		t.Fatal(err)
	}
	want := []string{login, data, filepath.Join(copies, ".homes/s_b"), filepath.Join(copies, ".isolation"), filepath.Join(copies, "ws_b")}
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Fatalf("hidden:\n%q\nwant\n%q", got, want)
	}
	denied, err := s.Denied()
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(denied, bin) || !slices.Contains(denied, data) {
		t.Fatalf("the API client's folder or the data folder is writable: denied %q", denied)
	}
	// With no Own and no Data, only Hide is hidden.
	if got, err := (Spec{Dir: filepath.Join(copies, "ws_a"), Hide: []string{login}}).Hidden(); err != nil || !slices.Equal(got, []string{login}) {
		t.Fatalf("hidden with no own folder: %q %v", got, err)
	}
}

// A folder the turn uses in the data folder refuses the wall, by its path or
// through a link: the data folder is never carved, so a copy made there
// before 0.6.9, a home or the API client left there cannot be opened in it.
func TestATurnFolderInTheDataFolderRefusesTheWall(t *testing.T) {
	root := realTemp(t)
	data, copies := filepath.Join(root, "agentbus"), filepath.Join(root, "agentbus-copies")
	for _, d := range []string{filepath.Join(data, "sessions", "ws_a"), filepath.Join(copies, "ws_a")} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	link := filepath.Join(root, "home-link")
	if err := os.Symlink(data, link); err != nil {
		t.Fatal(err)
	}
	copyDir := filepath.Join(copies, "ws_a")
	for name, s := range map[string]Spec{
		"a copy made before 0.6.9": {Dir: filepath.Join(data, "sessions", "ws_a")},
		"a home":                   {Dir: copyDir, Keep: []string{filepath.Join(data, "homes", "s_a")}},
		"the API client":           {Dir: copyDir, Read: []string{filepath.Join(data, "bin")}},
		"a home through a link":    {Dir: copyDir, Keep: []string{filepath.Join(link, "homes", "s_a")}},
		"the data folder itself":   {Dir: copyDir, Keep: []string{data}},
	} {
		s.Level, s.Own, s.Data = Copy, []string{copies}, data
		if _, err := s.Settings(); !errors.Is(err, ErrInData) {
			t.Errorf("%s: %v, want ErrInData", name, err)
		}
	}
}

// A person's folder is denied whole, whatever it holds: a kept folder inside
// it (the person's home, registered as a folder) stays denied, so the turn's
// writes there are refused rather than the folder opened (found in review
// 2026-11-28).
func TestDenyIsNeverCarved(t *testing.T) {
	home := realTemp(t)
	data := filepath.Join(home, "data")
	if err := os.MkdirAll(filepath.Join(data, "sessions", "ws_a"), 0o700); err != nil {
		t.Fatal(err)
	}
	got, err := Spec{Dir: filepath.Join(data, "sessions", "ws_a"), Keep: []string{home}, Deny: []string{home}, Own: []string{data}}.Denied()
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(got, home) {
		t.Fatalf("a person's folder that holds the turn's home was not denied: %q", got)
	}
}

// A link on the way to a kept folder in AgentBus's own folder refuses the
// wall: followed, it would carry the carve to where it points (the session's
// cache replaced with a link to the store, or to a person's folder), and a
// folder on the way that cannot be listed refuses it too (found in review
// 2026-11-28).
func TestDeniedRefusesALinkOrAnUnreadableWay(t *testing.T) {
	data := realTemp(t)
	for _, p := range []string{"sessions/ws_a", "sessions/.caches", "blobs"} {
		if err := os.MkdirAll(filepath.Join(data, p), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	cache := filepath.Join(data, "sessions/.caches/ws_a")
	if err := os.Symlink(filepath.Join(data, "blobs"), cache); err != nil {
		t.Fatal(err)
	}
	s := Spec{Dir: filepath.Join(data, "sessions/ws_a"), Keep: []string{cache}, Own: []string{data}}
	if d, err := s.Denied(); err == nil {
		t.Fatalf("a linked cache built a wall: %q", d)
	}
	if err := os.Remove(cache); err != nil {
		t.Fatal(err)
	}
	if d, err := s.Denied(); err != nil || !slices.Contains(d, filepath.Join(data, "blobs")) {
		t.Fatalf("a cache not made yet: %q %v", d, err)
	}
	if os.Getuid() == 0 {
		return
	}
	sessions := filepath.Join(data, "sessions")
	if err := os.Chmod(sessions, 0o300); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(sessions, 0o700) })
	if d, err := s.Denied(); err == nil {
		t.Fatalf("an unreadable folder on the way built a wall: %q", d)
	}
}

// realTemp is a new temp folder, its links resolved as srt sees it.
func realTemp(t *testing.T) string {
	t.Helper()
	d, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return d
}

// The test binary is the wall's starter when started as one, as agentbus
// is (cmd/agentbus, main): the launcher's shell starts it inside the wall.
//
// Its walls are stand-ins with no bwrap, so by default they are built as on
// macOS, with no tools of srt's named (linuxTools); a test of the Linux
// shape turns it on (withTools), and a test of real srt sets it to this
// machine's own (platformTools).
func init() {
	if len(os.Args) > 1 && os.Args[1] == StartArg {
		Start(os.Args[2:])
	}
	linuxTools = false
}

// withTools builds walls as on Linux, with srt's own tools named, until the
// test ends.
func withTools(t *testing.T) {
	t.Helper()
	linuxTools = true
	t.Cleanup(func() { linuxTools = false })
}

// platformTools builds walls as this machine's real srt needs, until the
// test ends.
func platformTools(t *testing.T) {
	t.Helper()
	linuxTools = runtime.GOOS == "linux"
	t.Cleanup(func() { linuxTools = false })
}

// Find names srt's tools on Linux by absolute paths only: one that look
// finds by a relative path, or not at all, is the one fixed line, and the
// probe says it (found in review 2026-11-29, t_d30bb016c76d34ec).
func TestFindNamesToolsByAbsolutePaths(t *testing.T) {
	withTools(t)
	dir := realTemp(t)
	srt := filepath.Join(dir, "srt")
	for _, f := range []string{srt, filepath.Join(dir, "index.js")} {
		if err := os.WriteFile(f, nil, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	look := func(odd string, where string) func(string) (string, error) {
		return func(name string) (string, error) {
			switch {
			case name == Engine:
				return srt, nil
			case name == odd && where == "":
				return "", exec.ErrNotFound
			case name == odd:
				return where, nil
			}
			return filepath.Join("/abs/bin", name), nil
		}
	}
	w, err := Find(look("", ""))
	if err != nil || w.Tools == nil || *w.Tools != (Tools{Bwrap: "/abs/bin/bwrap", Socat: "/abs/bin/socat", Rg: "/abs/bin/rg"}) {
		t.Fatalf("Find: %+v %v", w, err)
	}
	for _, tc := range []struct{ name, where string }{
		{"bwrap", "./bwrap"}, {"bwrap", "bwrap"}, {"socat", ""}, {"rg", "bin/rg"},
	} {
		if _, err := Find(look(tc.name, tc.where)); err == nil || err.Error() != noStartLinux {
			t.Errorf("%s found at %q: %v, want %q", tc.name, tc.where, err, noStartLinux)
		}
	}
	// Off Linux no tool is looked for.
	linuxTools = false
	if w, err := Find(look("bwrap", "")); err != nil || w.Tools != nil {
		t.Errorf("Find off Linux: %+v %v", w, err)
	}
}

// The starter becomes the command by execve alone: the command's own path
// and arguments, its variables back as the person set them, and when execve
// refuses, nothing else is tried. It takes the runner's output first, and
// without it starts nothing and says nothing.
func TestStartIsExecveAlone(t *testing.T) {
	var calls [][]string
	var gotEnv []string
	refuse := func(err error) func(string, []string, []string) error {
		return func(path string, argv, env []string) error {
			calls = append(calls, append([]string{path}, argv...))
			gotEnv = env
			return err
		}
	}
	took := 0
	take := func() error { took++; return nil }
	env := []string{"PATH=/usr/bin:/bin", "AGENTBUS_WALL_ENV_A=1", "AGENTBUS_WALL_ENV_NODE_OPTIONS=--require x.cjs"}
	if code := start([]string{"/somewhere/harness", "hi"}, env, take, refuse(syscall.ENOEXEC)); code != 126 {
		t.Errorf("a file execve refuses: exit %d, want 126", code)
	}
	if code := start([]string{"/somewhere/gone"}, env, take, refuse(syscall.ENOENT)); code != 127 {
		t.Errorf("a file that is not there: exit %d, want 127", code)
	}
	want := [][]string{{"/somewhere/harness", "/somewhere/harness", "hi"}, {"/somewhere/gone", "/somewhere/gone"}}
	if len(calls) != 2 || !slices.Equal(calls[0], want[0]) || !slices.Equal(calls[1], want[1]) || took != 2 {
		t.Errorf("execve was called with %q after %d takes, want once each: %q", calls, took, want)
	}
	if !slices.Equal(gotEnv, []string{"PATH=/usr/bin:/bin", "A=1", "NODE_OPTIONS=--require x.cjs"}) {
		t.Errorf("the command's environment %q", gotEnv)
	}
	calls = nil
	if code := start([]string{"no-such-agentbus-test-program"}, env, take, refuse(nil)); code != 127 || len(calls) != 0 {
		t.Errorf("a name not on PATH: exit %d, execve calls %q", code, calls)
	}
	// Not handed the runner's output: nothing runs.
	if code := start([]string{"/bin/sh"}, env, func() error { return syscall.EBADF }, refuse(nil)); code != 126 || len(calls) != 0 {
		t.Errorf("no output to take: exit %d, execve calls %q", code, calls)
	}
}

// The wall's own Node.js starts with a short fixed list of variables and no
// other by its own name, so nothing it reads makes it print; the command
// gets every variable back, beside what the wall set (found in review
// 2026-11-29, t_8e7ced2f1ed6cddd: NODE_DEBUG was left in).
func TestEnvironIsAnAllowList(t *testing.T) {
	env := []string{"PATH=/usr/bin", "HOME=/home/u", "TMPDIR=/t", "GIT_CONFIG_COUNT=1", "GIT_CONFIG_KEY_0=a.b",
		"NODE_OPTIONS=--require x.cjs", "NODE_DEBUG=esm", "BASH_ENV=/home/u/.env", "SRT_DEBUG=1", "A=1=2", "EMPTY=",
		"AGENTBUS_WALL_ENV_PLANTED=x", "novalue"}
	walled := Environ(env)
	for _, kv := range walled {
		name, _, _ := strings.Cut(kv, "=")
		if !nodeEnv[name] && !strings.HasPrefix(name, heldEnv) {
			t.Errorf("the wall's Node.js starts with %q", kv)
		}
		if strings.Contains(name, "SRT_DEBUG") {
			t.Errorf("SRT_DEBUG is kept: %q", kv)
		}
	}
	// Inside the wall srt set a variable of its own, changed one and added a
	// git setting; the shell set PWD.
	inside := append([]string{}, walled...)
	for i, kv := range inside {
		if kv == "TMPDIR=/t" {
			inside[i] = "TMPDIR=/t/srt"
		}
		if kv == "GIT_CONFIG_COUNT=1" {
			inside[i] = "GIT_CONFIG_COUNT=2"
		}
	}
	inside = append(inside, "SANDBOX_RUNTIME=1", "GIT_CONFIG_KEY_1=safe.directory")
	got := CommandEnv(inside)
	want := []string{"PATH=/usr/bin", "HOME=/home/u", "TMPDIR=/t/srt", "GIT_CONFIG_COUNT=2", "SANDBOX_RUNTIME=1", "GIT_CONFIG_KEY_1=safe.directory",
		"GIT_CONFIG_KEY_0=a.b", "NODE_OPTIONS=--require x.cjs", "NODE_DEBUG=esm", "BASH_ENV=/home/u/.env", "A=1=2", "EMPTY=", "AGENTBUS_WALL_ENV_PLANTED=x"}
	if !slices.Equal(got, want) {
		t.Errorf("the command's environment:\n%q\nwant\n%q", got, want)
	}
}
