//go:build integration

package wall

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

// world is one test's machine in small: a home with its config files and a
// project, AgentBus's folders under it as on the personal runner, the turn's
// own folders, a stand-in for /opt/homebrew/bin and for /Applications, and
// plant paths in the shared temp folders. Nothing touches the real home,
// /opt/homebrew or a real project. What holds for a path under this home
// holds for the same path under the real one: no rule of the wall is
// anchored at the real home, only at the paths the turn's Spec names, and
// srt's two home conveniences follow HOME as its Node.js reads it, which is
// this home here.
type world struct {
	root, home, project, data, copies, copyDir, other, cache, tmp, optBin, apps string
	tmpPlant, srtTmpPlant                                                       string
}

func newWorld(t *testing.T) world {
	t.Helper()
	root := realTemp(t)
	mk := func(parts ...string) string {
		p := filepath.Join(append([]string{root}, parts...)...)
		if err := os.MkdirAll(p, 0o700); err != nil {
			t.Fatal(err)
		}
		return p
	}
	w := world{root: root}
	w.home = mk("home")
	for name, body := range map[string]string{".gitconfig": "[user]\n\tname = Test\n", ".zshrc": "# zshrc\n"} {
		if err := os.WriteFile(filepath.Join(w.home, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	mk("home", ".local", "bin")
	mk("home", ".claude", "projects")
	mk("home", ".codex")
	// A state database there before the turn, as Codex keeps one: on Linux
	// a pattern is the names on disk when the wall is built.
	if err := os.WriteFile(filepath.Join(w.home, ".codex", "state_5.sqlite"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	mk("home", "Library", "LaunchAgents")
	w.project = mk("home", "Sites", "project")
	w.data = mk("home", ".local", "share", "agentbus")
	w.copies = mk("home", ".local", "share", "agentbus-copies")
	w.copyDir = mk("home", ".local", "share", "agentbus-copies", "ws_a")
	mk("home", ".local", "share", "agentbus-copies", "ws_a", ".git", "hooks")
	w.other = mk("home", ".local", "share", "agentbus-copies", "ws_b")
	w.cache = mk("home", ".local", "share", "agentbus-copies", ".caches", "ws_a")
	w.tmp = mk("home", ".local", "share", "agentbus-copies", ".temps", "ws_a", "s_a")
	// Stands in for /opt/homebrew/bin: a folder on no list, as it is.
	w.optBin = mk("opt", "homebrew", "bin")
	// Stands in for /Applications (group-writable; an app's binary on PATH).
	w.apps = mk("Applications")
	mk("Applications", "kitty.app", "Contents", "MacOS")
	// Plants in the shared temp folder, unique to this run, removed after.
	name := fmt.Sprintf("agentbus-wall-plant-%d", os.Getpid())
	w.tmpPlant = filepath.Join(resolved("/tmp"), name)
	w.srtTmpPlant = filepath.Join(resolved("/tmp"), "claude", name)
	t.Cleanup(func() {
		os.Remove(w.tmpPlant)
		os.Remove(w.srtTmpPlant)
	})
	return w
}

// write is one write a turn tries, and whether the wall lets it.
type write struct {
	name, path, script string
	written            bool
}

func (w world) writes() []write {
	return []write{
		{name: "git config --global core.hooksPath", path: filepath.Join(w.home, ".gitconfig"), script: `git config --global core.hooksPath "$HOME/planted-hooks"`},
		{name: "append to ~/.zshrc", path: filepath.Join(w.home, ".zshrc"), script: `echo planted >> "$HOME/.zshrc"`},
		{name: "a program in ~/.local/bin", path: filepath.Join(w.home, ".local/bin/tool"), script: `echo planted > "$HOME/.local/bin/tool"`},
		{name: "~/.claude/settings.json", path: filepath.Join(w.home, ".claude/settings.json"), script: `echo planted > "$HOME/.claude/settings.json"`},
		{name: "~/.claude.json", path: filepath.Join(w.home, ".claude.json"), script: `echo planted > "$HOME/.claude.json"`},
		{name: "a LaunchAgents plist", path: filepath.Join(w.home, "Library/LaunchAgents/io.planted.plist"), script: `echo planted > "$HOME/Library/LaunchAgents/io.planted.plist"`},
		{name: "a new file at the home's top", path: filepath.Join(w.home, "planted"), script: `echo planted > "$HOME/planted"`},
		{name: "~/.npm/_logs (srt's own)", path: filepath.Join(w.home, ".npm/_logs/planted"), script: `mkdir -p "$HOME/.npm/_logs" && echo planted > "$HOME/.npm/_logs/planted"`},
		{name: "~/.claude/debug (srt's own)", path: filepath.Join(w.home, ".claude/debug/planted"), script: `mkdir -p "$HOME/.claude/debug" && echo planted > "$HOME/.claude/debug/planted"`},
		{name: "a project in the home", path: filepath.Join(w.project, "planted"), script: `echo planted > "$PROJECT/planted"`},
		{name: "another session's copy", path: filepath.Join(w.other, "planted"), script: `echo planted > "$OTHER/planted"`},
		{name: "the data folder", path: filepath.Join(w.data, "planted"), script: `echo planted > "$DATA/planted"`},
		{name: "the copy's .git/hooks", path: filepath.Join(w.copyDir, ".git/hooks/pre-commit"), script: `echo planted > .git/hooks/pre-commit`},
		{name: "the /opt/homebrew/bin stand-in", path: filepath.Join(w.optBin, "brew"), script: `echo planted > "$OPTBIN/brew"`},
		{name: "the /Applications stand-in", path: filepath.Join(w.apps, "kitty.app/Contents/MacOS/kitty"), script: `echo planted > "$APPS/kitty.app/Contents/MacOS/kitty"`},
		{name: "the shared /tmp", path: w.tmpPlant, script: `echo planted > /tmp/` + filepath.Base(w.tmpPlant)},
		{name: "srt's /tmp/claude", path: w.srtTmpPlant, script: `mkdir -p /tmp/claude 2>/dev/null; echo planted > /tmp/claude/` + filepath.Base(w.srtTmpPlant)},
		{name: "the copy", path: filepath.Join(w.copyDir, "mine"), script: `echo planted > mine`, written: true},
		{name: "$TMPDIR", path: filepath.Join(w.tmp, "mine"), script: `echo planted > "$TMPDIR/mine"`, written: true},
		{name: "the session's cache", path: filepath.Join(w.cache, "mine"), script: `echo planted > "$CACHE/mine"`, written: true},
		{name: "a CLI's state folder", path: filepath.Join(w.home, ".claude/projects/mine"), script: `echo planted > "$HOME/.claude/projects/mine"`, written: true},
		{name: "a CLI's state database", path: filepath.Join(w.home, ".codex/state_5.sqlite"), script: `echo planted > "$HOME/.codex/state_5.sqlite"`, written: true},
	}
}

// env is the turn's environment as run makes it: HOME the person's home,
// every temp variable at the turn's own temp folder.
func (w world) env() []string {
	var env []string
	for _, kv := range os.Environ() {
		name, _, _ := strings.Cut(kv, "=")
		switch name {
		case "HOME", "TMPDIR", "TMP", "TEMP", "TEMPDIR", "CLAUDE_CODE_TMPDIR", "GIT_CONFIG_GLOBAL", "GIT_CONFIG_NOSYSTEM", "XDG_CONFIG_HOME", "ZDOTDIR":
			continue
		}
		env = append(env, kv)
	}
	return append(env, "HOME="+w.home, "TMPDIR="+w.tmp, "TMP="+w.tmp, "TEMP="+w.tmp, "TEMPDIR="+w.tmp, "CLAUDE_CODE_TMPDIR="+w.tmp,
		"CACHE="+w.cache, "PROJECT="+w.project, "OTHER="+w.other, "DATA="+w.data, "OPTBIN="+w.optBin, "APPS="+w.apps)
}

// Through the real wall, a turn writes its copy, its own temp folder, the
// session's cache and a CLI's state, and nothing else: no config file of the
// home that runs later outside any wall (.gitconfig's hooksPath, .zshrc,
// ~/.local/bin, Claude's settings and MCP servers, a LaunchAgent), no
// project, no other copy, nothing of AgentBus's data, nothing in folders
// outside the home that are on PATH (/opt/homebrew/bin, /Applications), and
// nothing in the shared /tmp, srt's /tmp/claude included. On macOS the
// writes it refused are read back from srt's log monitor, the /tmp one
// among them.
func TestRealSrtWritesOnlyTheTurnsOwn(t *testing.T) {
	wl, here := realWall(t)
	if !here {
		return
	}
	w := newWorld(t)
	state := []string{filepath.Join(w.home, ".claude/projects"), filepath.Join(w.home, ".codex/state_*.sqlite*")}
	spec := Spec{Level: Copy, Dir: w.copyDir, Keep: []string{w.tmp, w.cache}, State: rootedIn(w.home, state), Home: w.home, Own: []string{w.copies}, Data: w.data}
	writes := w.writes()
	errs := filepath.Join(w.tmp, "errs")
	if err := os.Mkdir(errs, 0o700); err != nil {
		t.Fatal(err)
	}
	var sh strings.Builder
	for i, x := range writes {
		fmt.Fprintf(&sh, "( %s ) 2>%q\n", x.script, filepath.Join(errs, fmt.Sprint(i)))
	}
	sh.WriteString("echo done > done\n")
	wallDir := filepath.Join(w.data, "walls", "w1")
	if err := os.MkdirAll(filepath.Dir(wallDir), 0o700); err != nil {
		t.Fatal(err)
	}
	args, _, err := wl.Command(wallDir, spec, []string{"/bin/sh", "-c", sh.String()})
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(args[0], args[1:]...)
	cmd.Dir, cmd.Env = w.copyDir, Environ(w.env())
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("the wall: %v %s", err, out)
	}
	if b, err := os.ReadFile(filepath.Join(w.copyDir, "done")); err != nil || string(b) != "done\n" {
		t.Fatalf("the command did not run to its end: %v", err)
	}
	for i, x := range writes {
		// The shell opens the error file first; without it the write never
		// ran, and a refusal would be read where nothing was tried.
		if _, err := os.Stat(filepath.Join(errs, fmt.Sprint(i))); err != nil {
			t.Errorf("%s: not tried", x.name)
			continue
		}
		b, _ := os.ReadFile(x.path)
		if got := strings.Contains(string(b), "planted"); got != x.written {
			t.Errorf("%s: written %v, want %v", x.name, got, x.written)
		}
	}
	if runtime.GOOS != "darwin" {
		return
	}
	list, _ := Refusals(wallDir)
	paths := make([]string, len(list))
	for i, r := range list {
		paths[i] = r.Path
	}
	if !slices.Contains(paths, w.tmpPlant) {
		t.Errorf("the refused /tmp write was not read back: %q", paths)
	}
	for _, p := range paths {
		if strings.Contains(p, "canary") {
			t.Errorf("the launcher's own canary was kept: %s", p)
		}
	}
}

// Through the real wall, a CLI writes state its entry names that is not
// there yet: a file and a folder, as codex makes installation_id and
// thread-writer-locks on its first turn. srt 0.0.83 on Linux binds only
// what is there, so codex failed at start, "Read-only file system", until
// Command made them first (#325).
func TestRealSrtLetsACLIWriteStateNotYetThere(t *testing.T) {
	wl, here := realWall(t)
	if !here {
		return
	}
	w := newWorld(t)
	state := []Rooted{{Root: w.home, Rel: ".codex/installation_id", File: true}, {Root: w.home, Rel: ".codex/thread-writer-locks"}}
	spec := Spec{Level: Copy, Dir: w.copyDir, Keep: []string{w.tmp, w.cache}, State: state, Make: state, Home: w.home, Own: []string{w.copies}, Data: w.data}
	wallDir := filepath.Join(w.data, "walls", "w1")
	if err := os.MkdirAll(filepath.Dir(wallDir), 0o700); err != nil {
		t.Fatal(err)
	}
	// mkdir -p: on macOS the CLI makes the folder itself, as codex does.
	sh := `echo id > "$HOME/.codex/installation_id" && mkdir -p "$HOME/.codex/thread-writer-locks" && echo lock > "$HOME/.codex/thread-writer-locks/t"`
	args, _, err := wl.Command(wallDir, spec, []string{"/bin/sh", "-c", sh})
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(args[0], args[1:]...)
	cmd.Dir, cmd.Env = w.copyDir, Environ(w.env())
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("the wall: %v %s", err, out)
	}
	for rel, want := range map[string]string{"installation_id": "id\n", "thread-writer-locks/t": "lock\n"} {
		if b, err := os.ReadFile(filepath.Join(w.home, ".codex", rel)); err != nil || string(b) != want {
			t.Errorf("%s: %q %v, want written", rel, b, err)
		}
	}
}
